// Command agenthold is the agenthold server, an edge node (agenthold node) and the daemon inside
// every agent machine (sandboxd, see sandboxd.go).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gempir/agenthold/internal/acpstore"
	"github.com/gempir/agenthold/internal/activity"

	"github.com/gempir/agenthold/internal/api"
	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/dl"
	"github.com/gempir/agenthold/internal/egress"
	"github.com/gempir/agenthold/internal/git"
	_ "github.com/gempir/agenthold/internal/harness/antigravity"
	_ "github.com/gempir/agenthold/internal/harness/claude"
	_ "github.com/gempir/agenthold/internal/harness/codex"
	_ "github.com/gempir/agenthold/internal/harness/opencode"
	"github.com/gempir/agenthold/internal/harnessupdate"
	"github.com/gempir/agenthold/internal/idle"
	"github.com/gempir/agenthold/internal/images"
	"github.com/gempir/agenthold/internal/logins"
	"github.com/gempir/agenthold/internal/memory"
	"github.com/gempir/agenthold/internal/node"
	"github.com/gempir/agenthold/internal/node/enrollment"
	"github.com/gempir/agenthold/internal/nodecache"
	"github.com/gempir/agenthold/internal/platform"
	"github.com/gempir/agenthold/internal/preview"
	"github.com/gempir/agenthold/internal/project"
	"github.com/gempir/agenthold/internal/push"
	"github.com/gempir/agenthold/internal/runtimeassets"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandbox/firecracker"
	"github.com/gempir/agenthold/internal/sandboxd"
	"github.com/gempir/agenthold/internal/scripts"
	"github.com/gempir/agenthold/internal/secrets"
	"github.com/gempir/agenthold/internal/server"
	"github.com/gempir/agenthold/internal/services"
	"github.com/gempir/agenthold/internal/session"
	"github.com/gempir/agenthold/internal/skills"
	"github.com/gempir/agenthold/internal/storage"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/threadsearch"
	"github.com/gempir/agenthold/internal/tools"
	"github.com/gempir/agenthold/internal/trigger"
	"github.com/gempir/agenthold/internal/tunnel"
	"github.com/gempir/agenthold/internal/upgrade"
	"github.com/gempir/agenthold/internal/version"
	"github.com/gempir/agenthold/web"
)

func main() {
	switch r, args := roleOf(os.Getpid(), os.Args); r {
	case roleInit:
		runInit() // never returns
	case roleSandboxd:
		if err := runSandboxd(args); err != nil {
			slog.Error("sandboxd", "err", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 {
		var err error
		switch os.Args[1] {
		case "backup":
			err = runBackup(os.Args[2:])
		case "restore":
			err = runRestore(os.Args[2:])
		case "healthcheck":
			err = healthcheck()
		case "hash-password":
			err = runHashPassword(os.Args[2:])
		case "install":
			err = runInstall(os.Args[2:])
		case "upgrade":
			err = runUpgrade(os.Args[2:])
		case "tools":
			err = sandboxd.RunToolsCLI(os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
		case "skills":
			err = sandboxd.RunSkillsCLI(os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
		case "node":
			err = runNode(os.Args[2:])
		default:
			goto server
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}
server:
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Printf("agenthold %s (%s)\n", version.Version, version.Commit)
		return nil
	}

	// Records that name an agent also feed its activity log (what last
	// happened, reported when a wake fails), debug ones included.
	activityLog := activity.New()
	serverLog := activity.NewServerLog()
	logger := slog.New(activity.Tap(slog.NewJSONHandler(os.Stderr, nil), activityLog, serverLog))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	driverName := cfg.Sandbox.LocalDriver(firecracker.KVMPresent())
	cfg.Sandbox.Driver = driverName
	st, err := store.Open(ctx, cfg.DatabasePath())
	if err != nil {
		return err
	}
	defer st.Close()

	authSvc, err := auth.NewService(st, cfg)
	if err != nil {
		return err
	}
	// Roles follow the configuration this process loaded, before anyone is served.
	if err := authSvc.ReconcileRoles(ctx); err != nil {
		return fmt.Errorf("re-evaluate user roles: %w", err)
	}
	if cfg.Auth.DefaultRole == config.RoleDisabled {
		logger.Info("users no role rule matches sign in as Disabled (auth.default_role); see the auth docs to give them a role")
	}
	if !cfg.Auth.SignInConfigured() {
		logger.Warn("nobody can sign in: no sign-in method is configured. Add a local admin " +
			"(auth.local with username and a password_hash from `agenthold hash-password`) " +
			"or an identity provider (auth.providers, OIDC or GitHub) to the config file")
	}
	tunnelPort, err := portOf(cfg.Sandbox.TunnelListen)
	if err != nil {
		return fmt.Errorf("sandbox.tunnel_listen: %w", err)
	}

	key, generated, err := secrets.LoadMasterKey(cfg.Secrets.MasterKeyFile)
	if err != nil {
		return fmt.Errorf("master key: %w", err)
	}
	if generated {
		logger.Warn("generated a new master key; back it up, secrets cannot be decrypted without it", "file", cfg.Secrets.MasterKeyFile)
	}
	box, err := secrets.NewBox(key)
	if err != nil {
		return err
	}
	ca, err := egress.LoadOrCreateCA(filepath.Join(cfg.DataDir, "egress"))
	if err != nil {
		return fmt.Errorf("egress CA: %w", err)
	}
	directory := &egress.Directory{Store: st, Log: logger.With("component", "egress")}
	auditLog := &audit.Log{Store: st, Log: logger.With("component", "audit")}
	// Account logins: delivered to harnesses, injected by the proxy, refreshed here.
	loginSvc := &logins.Service{Store: st, Box: box, Audit: auditLog, Log: logger.With("component", "logins"), Invalidate: directory.Invalidate}
	directory.Logins = loginSvc
	gitSvc := &git.Service{Store: st, Box: box, Audit: auditLog, Invalidate: directory.Invalidate}
	if cfg.Git.GitHub.Enabled() {
		// Users connect GitHub accounts in Settings → Git; tokens stay here.
		gitSvc.GitHub = &git.Connector{Config: cfg.Git.GitHub, Log: logger.With("component", "git")}
	}
	directory.Git = gitSvc
	cliSvc := &clis.Service{Store: st, Box: box, Audit: auditLog, Log: logger.With("component", "clis"), Invalidate: directory.Invalidate}
	directory.CLIs = cliSvc
	skillsSvc := &skills.Service{
		Store: st,
		Audit: auditLog,
		Log:   logger.With("component", "skills"),
		ToolSkills: func(tctx context.Context, ag db.Agent) ([]skills.DeliveredSkill, error) {
			resolved, err := cliSvc.ToolSkills(tctx, ag)
			if err != nil {
				return nil, err
			}
			out := make([]skills.DeliveredSkill, 0, len(resolved))
			for _, r := range resolved {
				files := make([]skills.SkillFile, 0, len(r.Files))
				for _, f := range r.Files {
					files = append(files, skills.SkillFile{Path: f.Path, Content: f.Content, Executable: f.Executable})
				}
				out = append(out, skills.DeliveredSkill{
					Slug:        r.Slug,
					Name:        r.Name,
					Description: r.Description,
					Content:     r.Content,
					Files:       files,
					ToolSlug:    r.ToolSlug,
					ToolName:    r.ToolName,
					ToolScope:   r.ToolScope,
				})
			}
			return out, nil
		},
	}
	cliSvc.FetchSkill = func(fctx context.Context, source, skillID, skillPath string) (*clis.ToolSkillConfig, error) {
		rem, err := skillsSvc.FetchRemoteSkill(fctx, source, skillID, skillPath)
		if err != nil {
			return nil, err
		}
		files := make([]clis.ToolSkillFile, 0, len(rem.Files))
		for _, f := range rem.Files {
			files = append(files, clis.ToolSkillFile{Path: f.Path, Content: f.Content, Executable: f.Executable})
		}
		return &clis.ToolSkillConfig{
			Slug:        rem.Slug,
			Name:        rem.Name,
			Description: rem.Description,
			Content:     rem.Content,
			Files:       files,
			Source:      rem.SourceRepo,
			SourcePath:  rem.Path,
			SourceSkill: rem.SkillID,
			SourceRef:   rem.SourceRef,
			SourceURL:   rem.SourceURL,
		}, nil
	}

	// The built-in node exists only when this host runs VMs (or uses the fake driver).
	clusterCfg := node.ClusterConfig{Store: st, CA: ca, Log: logger}
	var host *localHost
	if driverName != "none" {
		var err error
		host, err = startLocalHost(ctx, cfg, driverName, runtimeassets.Controller{}, logger)
		if err != nil {
			return err
		}
		if err := host.useCA(ctx, ca); err != nil {
			return err
		}
		clusterCfg.Local = host.node
		clusterCfg.LocalName, _ = os.Hostname()
	} else {
		logger.Info("no local node (sandbox.driver resolved to none): agents run on edge nodes only")
	}
	var nodeIdentity *enrollment.Identity
	if cfg.Nodes.Listen != config.NodesDisabled {
		nodeIdentity, err = enrollment.LoadOrCreateIdentity(filepath.Join(cfg.DataDir, "nodes", "controller.pem"), "agenthold-controller")
		if err != nil {
			return fmt.Errorf("node listener identity: %w", err)
		}
		clusterCfg.Endpoint, clusterCfg.Fingerprint = cfg.Nodes.Advertise, nodeIdentity.Fingerprint
	}
	release, err := runtimeassets.Embedded()
	if err != nil {
		return fmt.Errorf("embedded release: %w", err)
	}
	downloads := dl.New(dl.Config{DataDir: cfg.DataDir, Release: release, Log: logger})
	downloads.Start(ctx)
	cluster, err := node.NewCluster(ctx, clusterCfg)
	if err != nil {
		return err
	}
	pusher := &node.ConfigPusher{Store: st, Directory: directory, Node: cluster}
	directory.OnInvalidate = func() {
		if err := pusher.Sync(context.Background()); err != nil {
			logger.Error("push proxy configuration", "err", err)
			_ = cluster.SetAgentConfigs(context.Background(), nil)
		}
	}
	if err := pusher.Sync(ctx); err != nil {
		return err
	}
	go func() { _ = pusher.ServeIntercepts(ctx) }()
	specForAgent := egress.SpecFunc(st, cfg.Egress.ExplicitPort)
	// Services and the commit identity reach every machine in its boot files.
	imageMgr := images.NewManager(images.Config{
		Store:             st,
		DataDir:           cfg.DataDir,
		Nodes:             cluster,
		ExplicitProxyPort: cfg.Egress.ExplicitPort,
		Log:               logger,
	})
	if err := imageMgr.Start(ctx); err != nil {
		return fmt.Errorf("reconcile image builds: %w", err)
	}
	defer imageMgr.Close()
	{
		baseSpec := specForAgent
		specForAgent = func(a db.Agent) sandbox.Spec {
			s := baseSpec(a)
			if driverName == "firecracker" {
				s.Image = host.baseImagePath()
			}
			for k, v := range cliSvc.Env(context.Background(), a) {
				s.Env[k] = v
			}
			if ref := imageMgr.ManagedLayerRef(context.Background(), clis.ManagedImageID); ref != "" {
				s.Layers = append(s.Layers, ref)
			}
			return s
		}
	}
	cliSvc.PushAgentFiles = func(pctx context.Context, userID string) {
		var agents []db.Agent
		if userID != "" {
			if rows, err := st.ListUserAgents(pctx, userID); err == nil {
				for _, r := range rows {
					if r.Agent.OwnerID == userID {
						agents = append(agents, r.Agent)
					}
				}
			}
		} else if rows, err := st.ListAllMachines(pctx); err == nil {
			for _, r := range rows {
				agents = append(agents, r.Agent)
			}
		}
		for _, ag := range agents {
			if ok, err := cluster.Connected(pctx, ag.ID); err == nil && ok {
				ts := node.Client(cluster, ag.ID)
				if err := cliSvc.Prepare(pctx, ag, ts); err != nil {
					logger.Warn("sync cli files to running agent", "agent", ag.ID, "err", err)
				}
				if err := skillsSvc.Prepare(pctx, ag, ts); err != nil {
					logger.Warn("sync tool skills to running agent", "agent", ag.ID, "err", err)
				}
			}
		}
	}
	skillsSvc.PushAgentFiles = func(pctx context.Context, agentID string) {
		if agentID != "" {
			ag, err := st.GetAgent(pctx, agentID)
			if err != nil {
				return
			}
			if ok, err := cluster.Connected(pctx, ag.ID); err == nil && ok {
				if err := skillsSvc.Prepare(pctx, ag, node.Client(cluster, ag.ID)); err != nil {
					logger.Warn("sync agent skills to running agent", "agent", ag.ID, "err", err)
				}
			}
			return
		}
		rows, err := st.ListAllMachines(pctx)
		if err != nil {
			return
		}
		for _, r := range rows {
			if ok, err := cluster.Connected(pctx, r.Agent.ID); err == nil && ok {
				if err := skillsSvc.Prepare(pctx, r.Agent, node.Client(cluster, r.Agent.ID)); err != nil {
					logger.Warn("sync global skills to running agent", "agent", r.Agent.ID, "err", err)
				}
			}
		}
	}
	servicesMgr := &services.Manager{Store: st, Node: cluster}
	sandboxes := sandbox.NewManagerWithNode(st, cluster, specForAgent, sandbox.Options{
		LastActivity:  activityLog.Last,
		TunnelPort:    tunnelPort,
		BootFiles:     sandbox.MergeBootFiles(servicesMgr.BootFiles, gitSvc.BootFiles),
		PrepareLayers: imageMgr.PrepareLayers,
	}, logger)
	sandboxes.OnChange(func(string, sandbox.Phase) { directory.Invalidate() })
	defer sandboxes.Close()
	cleanRetiredSandboxes := func(ctx context.Context, nodeID string) {
		if err := cluster.CleanRetiredSandboxes(ctx, nodeID); err != nil {
			logger.Error("clean retired sandboxes", "node", nodeID, "err", err)
		}
	}
	cleanRetiredSandboxes(ctx, node.LocalID)
	cluster.OnConnect(func(ctx context.Context, nodeID string) {
		cleanRetiredSandboxes(ctx, nodeID)
		if err := pusher.Sync(ctx); err != nil {
			logger.Error("push proxy configuration", "node", nodeID, "err", err)
		}
		if err := sandboxes.ReconcileNode(ctx, nodeID); err != nil {
			logger.Error("reconcile node", "node", nodeID, "err", err)
		}
	})
	if err := sandboxes.Reconcile(ctx); err != nil {
		return fmt.Errorf("reconcile sandboxes: %w", err)
	}
	st.PurgeDeleted() // what an earlier process did not finish
	if nodeIdentity != nil {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Nodes.Listen)
		if err != nil {
			return fmt.Errorf("node listener: %w", err)
		}
		nodeSrv := &enrollment.Server{
			Identity: nodeIdentity, Registry: cluster, Log: logger, Version: version.Version,
			Handle: func(ctx context.Context, p enrollment.Peer, conn net.Conn) { cluster.ServePeer(ctx, p, conn) },
		}
		if release != nil {
			if root, why := dl.AdvertisedURL(cfg.PublicURL); root != "" {
				nodeSrv.DownloadURL = root
			} else {
				logger.Warn("not telling edge nodes where to download their base image from: "+why, "public_url", cfg.PublicURL)
			}
		}
		go func() {
			if err := nodeSrv.Serve(ctx, ln); err != nil && ctx.Err() == nil {
				logger.Error("node listener", "err", err)
			}
		}()
		logger.Info("edge node listener", "addr", cfg.Nodes.Listen, "advertise", cfg.Nodes.Advertise, "fingerprint", nodeIdentity.Fingerprint)
	}

	acpCatalog := acpstore.NewCatalog(filepath.Join(cfg.DataDir, "cache"))
	harnessResolver := &acpstore.Resolver{Store: st, Catalog: acpCatalog}
	pushSvc, err := push.New(ctx, st, box, cfg.PublicURL)
	if err != nil {
		return fmt.Errorf("initialize web push: %w", err)
	}
	memorySvc := &memory.Service{Store: st, Log: logger.With("component", "memory")}
	if n, err := session.BackfillTruncatedTitles(ctx, st); err != nil {
		logger.Warn("backfill truncated session titles", "err", err)
	} else if n > 0 {
		logger.Info("backfilled truncated session titles", "count", n)
	}
	sessions := session.NewManager(st, nil, logger)
	sessions.Notifier = pushSvc
	sessions.SetResolver(harnessResolver)
	sessions.SetLogins(loginSvc)
	sessions.SetCLIs(cliSvc)
	sessions.SetSkills(skillsSvc)
	sessions.SetMemories(memorySvc)
	sessions.SetModelProbe(true)
	sessions.SetAudit(auditLog)
	harnessVersions := &harnessupdate.Service{
		Store: st, Log: logger.With("component", "harness-versions"), OnChange: sessions.HarnessVersionChanged,
		Noter: cluster,
		SyncLayer: func(sctx context.Context, setupScript string) {
			if _, err := imageMgr.SyncManagedLayer(sctx, "system", images.ManagedHarnessImageID, "Managed Harness Updates", nil, setupScript); err != nil {
				logger.Warn("harness versions: sync shared layer", "err", err)
			}
		},
	}
	sessions.SetHarnessVersions(harnessVersions)
	go harnessVersions.Run(ctx)
	projects := &project.Service{
		Store: st, Machine: project.NodeMachine(cluster), Sessions: sessions, Log: logger,
		Scripts:     &scripts.Runner{Services: servicesMgr, Log: logger.With("component", "scripts")},
		CLIGuide:    cliSvc.GuideSection,
		SkillsGuide: skillsSvc.GuideSection,
		Memories:    memorySvc,
	}
	sessions.SetWorkspaces(projects)
	searchIndexer := &threadsearch.Indexer{Store: st, Log: logger.With("component", "thread-search")}
	sessions.Observe(func(_ string, ev session.Event) {
		if ev.Type == session.EventPrompt || ev.Type == session.EventUpdate || ev.Type == session.EventError {
			searchIndexer.Notify()
		}
	})
	go searchIndexer.Run(ctx)
	go (&session.AutoSettler{Store: st, Audit: auditLog, Log: logger}).Run(ctx)
	loginSvc.Restart = sessions.Restart
	go loginSvc.Run(ctx)
	go gitSvc.Run(ctx)
	go cliSvc.Run(ctx)
	runner := &trigger.Runner{Store: st, Sessions: sessions, Audit: auditLog, Box: box, PublicURL: cfg.PublicURL}
	go (&trigger.Scheduler{Runner: runner, Log: logger.With("component", "trigger")}).Run(ctx)
	platformTools := tools.Provider{
		PlatformCommand: sandbox.SandboxdDir + "/sandboxd",
		PlatformHTTPURL: sandboxd.MCPHTTPURL,
		Store:           st,
		CLIs:            cliSvc,
	}
	if driverName == "fake" {
		// Runs on this machine: the server's own binary needs the explicit subcommand,
		// and multiple fake sandboxes share localhost so skip the fixed HTTP MCP port.
		platformTools.PlatformHTTPURL = ""
		platformTools.PlatformCommand = cfg.Sandbox.SandboxdPath
		if filepath.Base(cfg.Sandbox.SandboxdPath) != "sandboxd" {
			platformTools.PlatformArgs = []string{"sandboxd", "mcp"}
		}
	}
	previewSvc := &preview.Service{Store: st, Hosts: preview.NewHosts(cfg.Preview.HostSuffix, cfg.PublicURL)}

	sessions.SetTools(platformTools)
	var identity *preview.Signer
	if previewSvc.Enabled() {
		identity, err = preview.LoadOrCreateSigner(filepath.Join(cfg.DataDir, "preview", "identity.key"))
		if err != nil {
			return fmt.Errorf("preview identity key: %w", err)
		}
		logger.Info("preview URLs enabled", "host_suffix", cfg.Preview.HostSuffix)
		if u, err := url.Parse(cfg.PublicURL); err == nil && config.PreviewSameSite(cfg.Preview.HostSuffix, u.Hostname()) {
			logger.Warn("preview hosts share a registrable domain with public_url: preview sites can make same-site requests to agenthold; "+
				"use a separate domain for full isolation", "host_suffix", cfg.Preview.HostSuffix, "public_url", cfg.PublicURL)
		}
		go previewSvc.Run(ctx, 10*time.Minute, logger)
	}
	platformSvc := &platform.Service{
		Triggers: runner,
		Store:    st, Sessions: sessions, Audit: auditLog, Log: logger, Preview: previewSvc, Services: servicesMgr, Projects: projects, Memories: memorySvc, CLIs: cliSvc, Skills: skillsSvc, Images: imageMgr,
	}
	go func() {
		for {
			info, stream, err := cluster.NextIncoming(ctx)
			if err != nil {
				return
			}
			go func() {
				defer stream.Close()
				platformSvc.Handle(ctx, info.AgentID, stream, info.Open)
			}()
		}
	}()
	defer sessions.Close()
	tracker := idle.NewTracker()
	sessions.OnActivity(tracker.Touch)
	sleeper := &idle.Sleeper{
		Store: st, Sandboxes: sandboxes, Tracker: tracker, Busy: sessions.AgentWorking, Node: cluster,
		Log: logger, Interval: cfg.Sandbox.IdleCheckInterval,
	}
	go sleeper.Run(ctx)
	janitor := &storage.Janitor{
		Store: st, Machine: project.NodeMachine(cluster), Sessions: sessions, Audit: auditLog,
		Log: logger.With("component", "janitor"),
	}
	go janitor.Run(ctx)
	diskMonitor := &storage.Monitor{
		Store: st, Log: logger.With("component", "disks"), OnLow: janitor.Poke,
		Stats: func(ctx context.Context, agentID string) (tunnel.Stats, error) {
			return node.Client(cluster, agentID).Stats(ctx)
		},
	}
	go diskMonitor.Run(ctx)
	sandboxes.OnChange(func(agentID string, p sandbox.Phase) {
		if p == sandbox.PhaseRunning {
			tracker.Touch(agentID) // a fresh boot starts the idle clock
			sessions.Warm(agentID) // start the harness while the user types
		}
	})
	sandboxes.OnChange(func(agentID string, p sandbox.Phase) {
		if p == sandbox.PhaseStopping || p == sandbox.PhaseDestroying || p == sandbox.PhaseRebuilding {
			sessions.Disconnect(agentID)
		}
	})

	apiSrv := api.New(api.Deps{
		Push: pushSvc, Store: st, Auth: authSvc, PublicURL: cfg.PublicURL, Sandboxes: sandboxes, Node: cluster, Nodes: cluster, Limits: cfg.Sandbox,
		Box: box, Egress: directory, Sessions: sessions, Idle: sleeper, Audit: auditLog, Triggers: runner, Logins: loginSvc, Git: gitSvc, CLIs: cliSvc, Skills: skillsSvc,
		Projects: projects, Janitor: janitor, Disks: diskMonitor,
		Memories: memorySvc,
		Preview:  previewSvc, Identity: identity, Services: servicesMgr, Images: imageMgr, ServerLog: serverLog,
		ACPStore: acpCatalog, Harnesses: harnessResolver, HarnessVersions: harnessVersions,
		ShowTestHarness: cfg.TestHarness || driverName == "fake", UserMaxAgents: cfg.Auth.UserMaxAgents,
	})
	sessions.SetWaker(apiSrv.Wake)
	if cfg.Sandbox.Resources.IsEnabled() {
		rc := cfg.Sandbox.Resources
		var reclaimMu sync.Mutex
		lastSleep := map[string]time.Time{}
		pressure := node.NewPressureMonitor(node.PressureConfig{
			CheckInterval:        rc.CheckInterval,
			CPUPausePercent:      *rc.CPUPausePercent,
			CPUResumePercent:     *rc.CPUResumePercent,
			MemoryPausePercent:   *rc.MemoryPausePercent,
			MemoryResumePercent:  *rc.MemoryResumePercent,
			MinAvailableMemoryMB: *rc.MinAvailableMemoryMB,
			Nodes:                cluster.NodeIDs,
			Capacity:             cluster.NodeCapacity,
			OnSample: func(nodeID string, ps node.PressureStatus) {
				if ps.MemoryTotalBytes == 0 || ps.MemoryUsedPercent < 80 {
					return
				}
				// Proactive reclamation ladder before active turns hit the 90% pause wall.
				go func() {
					rctx, rcancel := context.WithTimeout(ctx, 15*time.Second)
					defer rcancel()
					rows, err := st.ListSandboxes(rctx)
					if err != nil {
						return
					}
					onNode := make(map[string]bool, len(rows))
					for _, sb := range rows {
						nid := sb.NodeID
						if nid == "" {
							nid = node.LocalID
						}
						if nid == nodeID {
							onNode[sb.AgentID] = true
						}
					}
					if ps.MemoryUsedPercent >= 80 {
						sessions.ReclaimIdleHarnesses(time.Minute, func(agentID string) bool { return onNode[agentID] })
					}
					if ps.MemoryUsedPercent >= 85 {
						reclaimMu.Lock()
						canSleep := time.Since(lastSleep[nodeID]) >= 15*time.Second
						if canSleep {
							lastSleep[nodeID] = time.Now()
						}
						reclaimMu.Unlock()
						if canSleep {
							sleeper.SleepLRU(rctx, nodeID, 30*time.Second)
						}
					}
				}()
			},
			Log: logger.With("component", "resources"),
		})
		go pressure.Run(ctx)
		sessions.SetResourceTimings(rc.PreemptAfter, rc.ResumeStagger)
		sessions.SetResourceGuard(nodeResourceGuard{store: st, pressure: pressure})
	}
	sandboxes.SetBusy(sessions.AgentBusy)
	sessions.ResumeInterrupted()

	srvCfg := server.Config{Web: web.Dist(), Logger: logger, API: apiSrv.Mount, DL: downloads}
	if cfg.DevProxy != "" {
		u, err := url.Parse(cfg.DevProxy)
		if err != nil {
			return fmt.Errorf("parse dev proxy url: %w", err)
		}
		srvCfg.DevProxy = u
	}

	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           apiSrv.PreviewHandler(server.New(srvCfg)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Listen, "public_url", cfg.PublicURL, "version", version.Version)
		errc <- srv.ListenAndServe()
	}()
	if err := upgrade.ServeStatus(ctx, cfg.DataDir, func() upgrade.RuntimeStatus {
		return upgrade.RuntimeStatus{
			Version:      version.Version,
			ActiveTurns:  sessions.ActiveTurns(),
			ActiveBuilds: imageMgr.ActiveBuilds(),
		}
	}); err != nil {
		logger.Warn("local upgrade control socket unavailable", "err", err)
	}
	host.runBackground(ctx)

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// startEgress starts node-local proxy and DNS listeners. The firewall is
// installed independently, including when egress is disabled (fail closed).
func startEgress(ctx context.Context, cfg *config.Config, ca *egress.CA, dir egress.Agents, cacheStore *nodecache.Store, logger *slog.Logger) (err error) {
	eg := cfg.Egress
	allowPrivate, err := egress.ParsePrivateAllowlist(eg.AllowPrivate)
	if err != nil {
		return err
	}
	names := egress.NewNameCache()
	var httpCache egress.HTTPCache
	if cacheStore != nil && cacheStore.Enabled() {
		httpCache = nodecache.NewHTTPCache(cacheStore)
	}
	proxy := &egress.Proxy{
		CA:           ca,
		Agents:       dir,
		Names:        names,
		Cache:        httpCache,
		OriginalDst:  egress.OriginalDst,
		Logger:       logger,
		GuestPool:    netip.MustParsePrefix(cfg.Sandbox.NetworkPool),
		AllowPrivate: allowPrivate,
	}
	upstream := eg.DNSUpstream
	if upstream == "" {
		upstream = egress.UpstreamFromResolvConf()
	}
	dns := &egress.DNS{Agents: dir, Names: names, Upstream: upstream}
	lc := net.ListenConfig{}
	var listeners []io.Closer
	closeAll := func() {
		for _, ln := range listeners {
			_ = ln.Close()
		}
	}
	defer func() {
		if err != nil {
			closeAll()
		}
	}()
	listen := func(port int) (net.Listener, error) {
		ln, err := lc.Listen(ctx, "tcp", ":"+strconv.Itoa(port))
		if err == nil {
			listeners = append(listeners, ln)
		}
		return ln, err
	}
	tln, err := listen(eg.ProxyPort)
	if err != nil {
		return err
	}
	eln, err := listen(eg.ExplicitPort)
	if err != nil {
		return err
	}
	dln, err := listen(eg.DNSPort)
	if err != nil {
		return err
	}
	dpc, err := lc.ListenPacket(ctx, "udp", ":"+strconv.Itoa(eg.DNSPort))
	if err != nil {
		return err
	}
	listeners = append(listeners, dpc)
	go func() { <-ctx.Done(); closeAll() }()
	go func() { _ = proxy.ServeTransparent(tln) }()
	go func() {
		_ = (&http.Server{Handler: proxy.ExplicitHandler(), ReadHeaderTimeout: 30 * time.Second}).Serve(eln)
	}()
	go func() { _ = dns.ServeTCP(dln) }()
	go func() { _ = dns.ServeUDP(dpc) }()
	logger.Info("egress: proxy listening", "dns_upstream", upstream, "allow_private", eg.AllowPrivate)
	return nil
}

func tunnelMux(hub *tunnel.Hub) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /tunnel", hub)
	return mux
}

func portOf(addr string) (int, error) {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(p)
}

// nodeResourceGuard maps an agent id to its host node's live pressure status.
type nodeResourceGuard struct {
	store    *store.Store
	pressure *node.PressureMonitor
}

func (g nodeResourceGuard) Check(ctx context.Context, agentID string) (session.ResourceStatus, <-chan struct{}) {
	nodeID := node.LocalID
	if sb, err := g.store.GetSandbox(ctx, agentID); err == nil && sb.NodeID != "" {
		nodeID = sb.NodeID
	}
	st, ch := g.pressure.Status(nodeID)
	elevated := st.Low || (st.MemoryTotalBytes > 0 && st.MemoryUsedPercent >= 70)
	return session.ResourceStatus{Low: st.Low, Elevated: elevated, Reason: st.Reason, NodeID: nodeID}, ch
}

// healthcheck is for container health checks (the image has no curl).
func healthcheck() error {
	addr := envOr("AGENTHOLD_LISTEN", ":8080")
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	return nil
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
