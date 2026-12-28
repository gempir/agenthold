package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/egress"
	fakeharness "github.com/gempir/agenthold/internal/harness/fake"
	"github.com/gempir/agenthold/internal/images"
	"github.com/gempir/agenthold/internal/node"
	"github.com/gempir/agenthold/internal/nodecache"
	"github.com/gempir/agenthold/internal/runtimeassets"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/sandbox/fake"
	"github.com/gempir/agenthold/internal/sandbox/firecracker"
	"github.com/gempir/agenthold/internal/tunnel"
)

// localHost is the part of agenthold that runs VMs on this machine: driver,
// guest firewall, tunnel endpoint and egress proxy. The all-in-one server and
// `agenthold node` both run one.
type localHost struct {
	node       *node.Local
	driver     string
	fc         *firecracker.Driver
	cfg        *config.Config
	log        *slog.Logger
	images     *runtimeassets.ImageCheck
	updater    *runtimeassets.AssetUpdater
	cacheStore *nodecache.Store

	mu sync.Mutex
	ca *egress.CA
}

// baseImagePath returns the current default base image path (reflecting any live background update).
func (h *localHost) baseImagePath() string {
	if h != nil && h.fc != nil {
		return h.fc.BaseImagePath()
	}
	if h != nil && h.cfg != nil {
		return h.cfg.Sandbox.Firecracker.BaseImage
	}
	return ""
}

// runBackground starts background asset verification and deferred asset downloads, hot-swapping
// newly verified assets into the live Firecracker driver without restarting the service.
func (h *localHost) runBackground(ctx context.Context) {
	if h == nil {
		return
	}
	go h.images.Run(ctx)
	if h.updater == nil || h.fc == nil {
		return
	}
	go h.updater.Run(ctx, func(u runtimeassets.AssetUpdate) {
		var upd firecracker.AssetUpdate
		switch u.Kind {
		case runtimeassets.KindKernel:
			upd.KernelPath = u.Path
		case runtimeassets.KindBase:
			upd.BaseImagePath = u.Path
		case runtimeassets.KindHarnesses:
			upd.DefaultLayers = []firecracker.LayerFile{{Path: u.Path}}
			upd.HasDefaultLayers = true
		default:
			return
		}
		if err := h.fc.UpdateAssets(upd); err != nil {
			h.log.Error("activate background guest asset update", "kind", u.Kind, "key", u.Key, "path", u.Path, "err", err)
			return
		}
		h.log.Info("activated updated guest asset without restart", "kind", u.Kind, "key", u.Key, "path", u.Path)
	})
}

// startLocalHost prepares this host to run sandboxes with driverName
// ("firecracker" or "fake"). controller is the controller an edge node joined (zero for the
// all-in-one server): a missing base image is fetched from it. Listeners stop when ctx ends.
func startLocalHost(ctx context.Context, cfg *config.Config, driverName string, controller runtimeassets.Controller, logger *slog.Logger) (*localHost, error) {
	var imageCheck *runtimeassets.ImageCheck
	var assetUpdater *runtimeassets.AssetUpdater
	if driverName == "firecracker" {
		if err := firecracker.CheckHost(ctx); err != nil {
			return nil, err
		}
		assetsURL := cfg.Sandbox.Firecracker.AssetsURL
		if assetsURL == "" {
			assetsURL = cfg.Sandbox.Firecracker.BaseURL
		}
		paths, err := runtimeassets.Prepare(ctx, cfg.DataDir, runtimeassets.Options{
			AssetsURL:         assetsURL,
			Controller:        controller,
			GitHubReleasesURL: cfg.Sandbox.Firecracker.GitHubReleasesURL,
			AllowDeferred:     true,
			Log:               logger,
		})
		if err != nil {
			return nil, fmt.Errorf("runtime artifacts: %w", err)
		}
		imageCheck = paths.Check
		assetUpdater = paths.Updater
		if paths.Bundled {
			cfg.Sandbox.Firecracker.Binary = paths.Firecracker
			cfg.Sandbox.Firecracker.Jailer = paths.Jailer
			cfg.Sandbox.Firecracker.Kernel = paths.Kernel
			cfg.Sandbox.Firecracker.BaseImage = paths.BaseImage
			cfg.Sandbox.Firecracker.HarnessesImage = paths.HarnessesImage
			cfg.Sandbox.SandboxdPath = paths.Sandboxd
			logger.Info("machines boot this binary as their sandboxd", "path", paths.Sandboxd)
			logger.Info("release runtime ready", "version", paths.Version, "kernel", paths.Kernel, "base", paths.BaseImage, "harnesses", paths.HarnessesImage)
		} else {
			base, err := runtimeassets.PinBase(ctx, cfg.DataDir, cfg.Sandbox.Firecracker.BaseImage)
			if err != nil {
				return nil, fmt.Errorf("pin development base image: %w", err)
			}
			cfg.Sandbox.Firecracker.BaseImage = base
			if cfg.Sandbox.Firecracker.HarnessesImage != "" {
				harnesses, err := runtimeassets.PinHarnesses(ctx, cfg.DataDir, cfg.Sandbox.Firecracker.HarnessesImage)
				if err != nil {
					return nil, fmt.Errorf("pin development harnesses image: %w", err)
				}
				cfg.Sandbox.Firecracker.HarnessesImage = harnesses
			}
		}
	}
	tunnelPort, err := portOf(cfg.Sandbox.TunnelListen)
	if err != nil {
		return nil, fmt.Errorf("sandbox.tunnel_listen: %w", err)
	}
	cacheStore, err := nodecache.NewStore(cfg.Sandbox.Cache.Dir, cfg.Sandbox.Cache.BudgetBytes(), logger.With("component", "nodecache"))
	if err != nil {
		return nil, fmt.Errorf("shared cache: %w", err)
	}
	openPorts := []int{tunnelPort, cfg.Egress.ExplicitPort}
	if cacheStore.Enabled() {
		openPorts = append(openPorts, cfg.Sandbox.Cache.Port)
	}
	fw := &egress.Firewall{
		Pool:      netip.MustParsePrefix(cfg.Sandbox.NetworkPool),
		ProxyPort: cfg.Egress.ProxyPort, DNSPort: cfg.Egress.DNSPort,
		OpenPorts: openPorts,
	}
	h := &localHost{driver: driverName, cfg: cfg, log: logger, images: imageCheck, updater: assetUpdater, cacheStore: cacheStore}
	driver, err := newDriver(ctx, cfg, driverName, fw, driverCallbacks{
		checkImage: imageCheck.Err,
		shutdown:   func(ctx context.Context, id sandbox.ID) error { return node.Client(h.node, string(id)).Shutdown(ctx) },
		suspend:    func(ctx context.Context, id sandbox.ID) error { return node.Client(h.node, string(id)).Suspend(ctx) },
		connected: func(ctx context.Context, id sandbox.ID) error {
			return h.node.WaitConnected(ctx, string(id))
		},
		exited: func(id sandbox.ID) { _ = h.node.Disconnect(context.Background(), string(id)) },
	}, logger)
	if err != nil {
		return nil, err
	}
	hub := tunnel.NewHub(func(ctx context.Context, agentID, token string) error {
		return h.node.AuthenticateTunnel(ctx, agentID, token)
	}, logger)
	h.node = node.NewLocal(driver, hub)
	h.node.SetDataDir(cfg.DataDir)
	h.node.SetTunnelPort(tunnelPort)
	goCacheProg := ""
	if driverName == "firecracker" {
		goCacheProg = sandbox.SandboxdDir + "/sandboxd gocacheprog"
	}
	h.node.SetCache(cacheStore, cfg.Sandbox.Cache.Port, goCacheProg)
	if cacheStore.Enabled() {
		agents := h.node.ProxyAgents()
		cacheSrv := &nodecache.Server{
			Store: cacheStore,
			AllowSource: func(ctx context.Context, ip netip.Addr) bool {
				if driverName == "fake" && ip.IsLoopback() {
					return true
				}
				a, err := agents.AgentForSource(ctx, ip)
				return err == nil && a != nil
			},
			Logger: logger.With("component", "nodecache"),
		}
		cacheHTTP := &http.Server{Handler: cacheSrv.Handler(), ReadHeaderTimeout: 30 * time.Second}
		cacheLn, err := (&net.ListenConfig{}).Listen(ctx, "tcp", ":"+strconv.Itoa(cfg.Sandbox.Cache.Port))
		if err != nil {
			return nil, fmt.Errorf("shared cache listener: %w", err)
		}
		go func() {
			if err := cacheHTTP.Serve(cacheLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("shared cache listener", "err", err)
			}
		}()
		go func() { <-ctx.Done(); _ = cacheHTTP.Close() }()
		logger.Info("shared node cache enabled", "dir", cacheStore.Dir(), "budget_gb", cfg.Sandbox.Cache.BudgetBytes()>>30, "port", cfg.Sandbox.Cache.Port)
	}
	switch d := driver.(type) {
	case *firecracker.Driver:
		h.fc = d
		h.node.SetLayerBuilder(h.firecrackerLayerBuilder(d, hub, tunnelPort))
	default:
		if driverName == "fake" {
			h.node.SetLayerBuilder(images.FakeLayerBuilder(cfg.DataDir))
		}
	}
	if driverName == "firecracker" {
		if err := fw.Install(); err != nil {
			return nil, fmt.Errorf("guest firewall: %w", err)
		}
	}
	tunnelSrv := &http.Server{Handler: tunnelMux(hub), ReadHeaderTimeout: 10 * time.Second}
	tunnelLn, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Sandbox.TunnelListen)
	if err != nil {
		return nil, fmt.Errorf("tunnel listener: %w", err)
	}
	go func() {
		if err := tunnelSrv.Serve(tunnelLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("tunnel listener", "err", err)
		}
	}()
	go func() { <-ctx.Done(); _ = tunnelSrv.Close() }()
	return h, nil
}

// useCA installs the egress CA and starts the proxy the first time. An edge
// node receives the controller's CA after every reconnect; it cannot change
// while the proxy runs.
func (h *localHost) useCA(ctx context.Context, ca *egress.CA) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ca != nil {
		if !bytes.Equal(h.ca.CertPEM(), ca.CertPEM()) {
			return errors.New("the controller's egress CA changed; restart this node")
		}
		return nil
	}
	h.node.SetCA(ca)
	if !h.cfg.Egress.Disabled {
		if err := startEgress(ctx, h.cfg, ca, h.node.ProxyAgents(), h.cacheStore, h.log); err != nil {
			return fmt.Errorf("egress proxy: %w", err)
		}
	}
	h.ca = ca
	return nil
}

// driverCallbacks reach a machine's sandboxd through this node's tunnel hub.
type driverCallbacks struct {
	shutdown, suspend, connected func(context.Context, sandbox.ID) error
	exited                       func(sandbox.ID)
	checkImage                   func(path string) error
}

func newDriver(ctx context.Context, cfg *config.Config, name string, fw *egress.Firewall, cb driverCallbacks, logger *slog.Logger) (sandbox.Driver, error) {
	switch name {
	case "fake":
		logger.Warn("using the fake sandbox driver: terminals run on this machine as the server's user")
		fakeharness.SetCommand(filepath.Join(filepath.Dir(cfg.Sandbox.SandboxdPath), "fakeagent"))
		d := fake.New(cfg.Sandbox.FakeDir)
		d.RunSandboxd("127.0.0.1", logger)
		return d, nil
	case "firecracker":
		fc := cfg.Sandbox.Firecracker
		for _, p := range []*string{&fc.Binary, &fc.Jailer, &fc.Kernel, &fc.BaseImage} {
			abs, err := filepath.Abs(*p)
			if err != nil {
				return nil, err
			}
			*p = abs
		}
		dataDir, err := filepath.Abs(cfg.DataDir)
		if err != nil {
			return nil, err
		}
		nested := firecracker.NestedVirtualization()
		// Aggressive THP=always + MADV_COLLAPSE is only needed under nested
		// virtualization (where 4 KiB EPT/stage-2 faults cost tens of
		// microseconds). On bare metal, leaving host THP untouched saves RAM
		// and avoids fighting virtio-balloon / free-page-reporting reclamation.
		wantHugePages := fc.TransparentHugepages == "always" || (fc.TransparentHugepages == "" && nested != "")
		if wantHugePages {
			if prev, err := firecracker.EnableHugePages(); err != nil {
				logger.Warn("guest memory is faulted in 4 KiB pages: VMs boot and run slower", "err", err)
			} else if prev != "always" {
				logger.Info("switched transparent huge pages to always for guest memory", "was", prev)
			}
		}
		snapshots := fc.SnapshotsEnabled(nested)
		if nested != "" && fc.Snapshots == nil {
			logger.Info("memory snapshots are off: this host is a virtual machine, where resumed guests run far slower than cold-booted ones; set sandbox.firecracker.snapshots to override", "hypervisor", nested)
		}
		var defaultLayers []firecracker.LayerFile
		if fc.HarnessesImage != "" {
			abs, err := filepath.Abs(fc.HarnessesImage)
			if err != nil {
				return nil, err
			}
			defaultLayers = append(defaultLayers, firecracker.LayerFile{Path: abs})
		}
		layers := node.NewLayerStore(dataDir)
		return firecracker.New(ctx, firecracker.Config{
			DataDir: dataDir, BaseImagePath: fc.BaseImage, KernelPath: fc.Kernel,
			FirecrackerPath: fc.Binary, JailerPath: fc.Jailer, SandboxdPath: cfg.Sandbox.SandboxdPath,
			DefaultLayers: defaultLayers, CheckImage: cb.checkImage,
			ExtraDefaultLayers: func() []firecracker.LayerFile {
				if p, sub, ok := layers.ResolveLatestRef("image:" + images.ManagedHarnessImageID + ":"); ok {
					return []firecracker.LayerFile{{Path: p, Subdir: sub}}
				}
				return nil
			},
			ResolveLayer: func(_ context.Context, ref string) (firecracker.LayerFile, error) {
				p, sub, err := layers.ResolveRef(ref)
				if err != nil {
					return firecracker.LayerFile{}, err
				}
				return firecracker.LayerFile{Path: p, Subdir: sub}, nil
			},
			NetworkPool:      netip.MustParsePrefix(cfg.Sandbox.NetworkPool),
			OverlaySizeBytes: fc.OverlayGB << 30, HomeSizeBytes: fc.HomeGB << 30,
			Shutdown: cb.shutdown, RegisterNetwork: fw.Register, UnregisterNetwork: fw.Unregister,
			Snapshots: snapshots, Suspend: cb.suspend, WaitConnected: cb.connected, Exited: cb.exited,
			SnapshotMaxBytes: fc.SnapshotMaxGB << 30, SnapshotReserveBytes: fc.SnapshotReserveGB << 30,
			Balloon: fc.BalloonEnabled(), KeepHugePages: !wantHugePages, Log: logger,
		})
	default:
		return nil, fmt.Errorf("unknown sandbox driver %q", name)
	}
}

type cleanupReadCloser struct {
	io.ReadCloser
	cleanup func()
	once    sync.Once
}

func (c *cleanupReadCloser) Close() error {
	err := c.ReadCloser.Close()
	c.once.Do(c.cleanup)
	return err
}

func (h *localHost) firecrackerLayerBuilder(d *firecracker.Driver, hub *tunnel.Hub, tunnelPort int) node.LayerBuilder {
	return func(ctx context.Context, req node.LayerBuildRequest, onLog func(line string)) (node.LayerBuildResult, io.ReadCloser, error) {
		runSh, setupSh, envDropIn := node.BuildScripts(req.AptPackages, req.SetupScript, req.Env)
		bootFiles := map[string][]byte{
			"/etc/agenthold/build-run.sh": []byte(runSh),
		}
		if setupSh != "" {
			bootFiles["/etc/agenthold/build-setup.sh"] = []byte(setupSh)
		}
		if envDropIn != "" {
			bootFiles["/etc/agenthold/image.env.d/10-custom.env"] = []byte(envDropIn)
		}
		h.mu.Lock()
		ca := h.ca
		h.mu.Unlock()
		if ca != nil {
			for p, data := range ca.BootFiles() {
				bootFiles[p] = append([]byte(nil), data...)
			}
		}

		opts := firecracker.BuildLayerOptions{
			BuildID:        req.BuildID,
			BootFiles:      bootFiles,
			Env:            req.BuildEnv,
			CPUs:           req.CPUs,
			MemoryMB:       req.MemoryMB,
			DiskGB:         req.DiskGB,
			TunnelPort:     tunnelPort,
			SetToken:       h.node.SetTunnelToken,
			RegisterEgress: h.node.RegisterBuilderEgress,
			WaitSession: func(ctx context.Context, agentID string) (*tunnel.Session, error) {
				if err := hub.WaitConnected(ctx, agentID); err != nil {
					return nil, err
				}
				sess, ok := hub.Session(agentID)
				if !ok {
					return nil, tunnel.ErrNotConnected
				}
				return sess, nil
			},
			OnLog: onLog,
		}

		out, err := d.BuildLayer(ctx, opts)
		if err != nil {
			return node.LayerBuildResult{}, nil, err
		}

		// Cache the sealed raw ext4 on this node immediately so local agents
		// don't have to download it back from the controller.
		ref := images.LayerRef(req.ImageID, req.Revision)
		ls := node.NewLayerStore(h.cfg.DataDir)
		if err := os.MkdirAll(ls.Dir, 0o755); err == nil {
			if _, statErr := os.Stat(ls.RawPath(out.RawSHA256)); errors.Is(statErr, os.ErrNotExist) {
				_ = os.Chmod(out.RawPath, 0o644)
				_ = os.Rename(out.RawPath, ls.RawPath(out.RawSHA256))
			}
			_ = ls.WriteRef(ref, out.RawSHA256, "upper")
		}

		f, err := os.Open(out.ZstdPath)
		if err != nil {
			out.Cleanup()
			return node.LayerBuildResult{}, nil, err
		}
		return node.LayerBuildResult{
			Arch:    out.Arch,
			BaseKey: out.BaseKey,
			Artifact: node.LayerArtifact{
				Ref:        ref,
				SHA256:     out.RawSHA256,
				Size:       out.RawSize,
				ZstdSHA256: out.ZstdSHA256,
				ZstdSize:   out.ZstdSize,
				Subdir:     "upper",
			},
		}, &cleanupReadCloser{ReadCloser: f, cleanup: out.Cleanup}, nil
	}
}
