// Package upgrade implements unattended, pre-staged, idle-aware upgrades of
// agenthold controllers and edge nodes from GitHub Releases.
//
// Binaries are fetched from semver GitHub Releases (v*), and content-addressed
// guest assets (kernel, base, harnesses) are pre-staged from configured asset
// mirrors or GitHub Releases (asset-<kind>-<key>) while the running service
// stays online. Already-verified images are reused without re-hashing or
// downloading. Switching atomically replaces <root>/current, restarts systemd,
// verifies health, and automatically rolls back on failure.
package upgrade

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/runtimeassets"
)

const (
	// DefaultRepo is the default GitHub repository hosting releases and guest assets.
	DefaultRepo = "gempir/agenthold"
	// DefaultGitHubAPIBase is the default GitHub REST API origin.
	DefaultGitHubAPIBase = "https://api.github.com"
	// DefaultGitHubReleasesBase is the default GitHub web origin for release downloads.
	DefaultGitHubReleasesBase = "https://github.com"
	// DefaultRoot is the default deployment directory holding releases/ and current.
	DefaultRoot = "/opt/agenthold"
	// DefaultDataDir is the default agenthold data directory.
	DefaultDataDir = "/var/lib/agenthold"
	// DefaultHealthURL is the default local controller health endpoint.
	DefaultHealthURL = "http://127.0.0.1:8080"
)

// Mode identifies whether this host runs a controller or an edge node.
type Mode string

const (
	ModeController Mode = "controller"
	ModeNode       Mode = "node"
)

// Channel selects which GitHub Releases are eligible for unattended upgrades.
type Channel string

const (
	ChannelStable     Channel = "stable"
	ChannelPrerelease Channel = "prerelease"
)

var (
	semverRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	repoRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// IsSemver reports whether v is a valid semver release tag (for example v0.7.0 or v0.8.0-rc.1).
func IsSemver(v string) bool { return semverRe.MatchString(v) }

// Options configures a single upgrade run.
type Options struct {
	Repo               string
	GitHubAPIBase      string
	GitHubReleasesBase string
	Channel            Channel
	TargetVersion      string
	FollowController   string
	Mode               Mode
	Root               string
	DataDir            string
	Service            string
	HealthURL          string
	AssetsURL          string
	Arch               string

	// Bootstrap installs the first release under Root (creating releases/ and current) without
	// requiring an existing running service or restarting systemd.
	Bootstrap bool
	// CheckOnly resolves the target version and reports whether an upgrade is available.
	CheckOnly bool
	// StageOnly downloads and verifies the release binary and guest assets without switching.
	StageOnly bool
	// SkipAssets skips pre-staging guest assets (Phase 2 deferred startup fetches them later).
	SkipAssets bool
	// WaitIdle waits up to this duration for the controller's control.sock to report idle.
	WaitIdle time.Duration
	// DeferIfBusy returns Action="deferred_busy" (leaving the release staged) when WaitIdle expires
	// while work is still active. When false, restarts once WaitIdle elapses.
	DeferIfBusy bool
	// HealthTimeout bounds how long to wait for the restarted service to become healthy.
	HealthTimeout time.Duration
	// Prune removes old releases and unreferenced guest assets after a verified healthy switch.
	Prune bool

	HTTPClient *http.Client
	Log        *slog.Logger

	// Internal test seams; nil uses production systemd/exec behavior.
	restartService func(ctx context.Context, service string) error
	serviceActive  func(ctx context.Context, service string) bool
	nodeHealthy    func(ctx context.Context, service, version string) bool
	binaryVersion  func(ctx context.Context, path string) (string, error)
	pollInterval   time.Duration
}

// Result summarizes what Run did.
type Result struct {
	CurrentVersion string `json:"current_version"`
	TargetVersion  string `json:"target_version"`
	Action         string `json:"action"`
	ReleaseDir     string `json:"release_dir,omitempty"`
	PrunedBytes    int64  `json:"pruned_bytes,omitempty"`
}

func (o *Options) normalize() error {
	if o.Repo == "" {
		o.Repo = DefaultRepo
	}
	if !repoRe.MatchString(o.Repo) {
		return fmt.Errorf("invalid repository %q (want owner/repo)", o.Repo)
	}
	if o.GitHubAPIBase == "" {
		o.GitHubAPIBase = DefaultGitHubAPIBase
	}
	o.GitHubAPIBase = strings.TrimRight(o.GitHubAPIBase, "/")
	if o.GitHubReleasesBase == "" {
		o.GitHubReleasesBase = DefaultGitHubReleasesBase
	}
	o.GitHubReleasesBase = strings.TrimRight(o.GitHubReleasesBase, "/")
	if o.Channel == "" {
		o.Channel = ChannelStable
	}
	if o.Channel != ChannelStable && o.Channel != ChannelPrerelease {
		return fmt.Errorf("invalid channel %q (want stable or prerelease)", o.Channel)
	}
	if o.Mode == "" {
		o.Mode = ModeController
	}
	if o.Mode != ModeController && o.Mode != ModeNode {
		return fmt.Errorf("invalid mode %q (want controller or node)", o.Mode)
	}
	if o.Root == "" {
		o.Root = DefaultRoot
	}
	if o.DataDir == "" {
		o.DataDir = DefaultDataDir
	}
	if !filepath.IsAbs(o.Root) || !filepath.IsAbs(o.DataDir) {
		return errors.New("root and data_dir must be absolute paths")
	}
	if o.Service == "" {
		if o.Mode == ModeNode {
			o.Service = "agenthold-node.service"
		} else {
			o.Service = "agenthold.service"
		}
	}
	if o.HealthURL == "" {
		o.HealthURL = DefaultHealthURL
	}
	o.HealthURL = strings.TrimRight(o.HealthURL, "/")
	if o.Arch == "" {
		o.Arch = runtime.GOARCH
	}
	if o.Arch != "amd64" && o.Arch != "arm64" {
		return fmt.Errorf("unsupported architecture %q (want amd64 or arm64)", o.Arch)
	}
	if o.TargetVersion != "" && !IsSemver(o.TargetVersion) {
		return fmt.Errorf("target version %q is not a semver release tag (for example v0.7.0)", o.TargetVersion)
	}
	if o.HealthTimeout <= 0 {
		o.HealthTimeout = 5 * time.Minute
	}
	if o.HTTPClient == nil {
		o.HTTPClient = &http.Client{Timeout: 0}
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.pollInterval <= 0 {
		o.pollInterval = 2 * time.Second
	}
	if o.restartService == nil {
		o.restartService = defaultRestartService
	}
	if o.serviceActive == nil {
		o.serviceActive = defaultServiceActive
	}
	if o.nodeHealthy == nil {
		o.nodeHealthy = defaultNodeHealthy
	}
	if o.binaryVersion == nil {
		o.binaryVersion = defaultBinaryVersion
	}
	return nil
}

// Run executes a single upgrade pass according to opts.
func Run(ctx context.Context, opts Options) (Result, error) {
	if err := opts.normalize(); err != nil {
		return Result{}, err
	}
	logger := opts.Log.With("component", "upgrade")

	if !opts.CheckOnly {
		if err := os.MkdirAll(opts.Root, 0o755); err != nil {
			return Result{}, fmt.Errorf("prepare root %s: %w", opts.Root, err)
		}
		unlock, ok, err := tryLock(filepath.Join(opts.Root, ".upgrade.lock"))
		if err != nil {
			return Result{}, fmt.Errorf("upgrade lock: %w", err)
		}
		if !ok {
			logger.Info("another upgrade is already running")
			return Result{Action: "locked"}, nil
		}
		defer unlock()
	}

	currentDir, currentVer := detectCurrent(ctx, opts)
	target, skipped, err := resolveTarget(ctx, opts)
	if err != nil {
		return Result{CurrentVersion: currentVer}, err
	}
	if skipped {
		return Result{CurrentVersion: currentVer, TargetVersion: target, Action: "skipped_non_semver"}, nil
	}

	res := Result{CurrentVersion: currentVer, TargetVersion: target}
	if currentVer != "" && currentVer == target && !opts.Bootstrap {
		res.Action = "up_to_date"
		res.ReleaseDir = currentDir
		return res, nil
	}
	if opts.CheckOnly {
		res.Action = "update_available"
		return res, nil
	}

	if opts.Bootstrap {
		if _, err := os.Lstat(filepath.Join(opts.Root, "current")); err == nil {
			return res, fmt.Errorf("%s/current already exists; omit --bootstrap to upgrade", opts.Root)
		}
	} else if !opts.StageOnly {
		if currentDir == "" {
			return res, fmt.Errorf("%s/current is not initialized; run with --bootstrap or set up /opt/agenthold/current first", opts.Root)
		}
		if !opts.serviceActive(ctx, opts.Service) {
			return res, fmt.Errorf("baseline service %s is not active; refusing unattended upgrade", opts.Service)
		}
	}

	// Stage release binary + guest assets while the current service continues serving.
	releaseDir, err := stageRelease(ctx, opts, target, logger)
	if err != nil {
		return res, err
	}
	res.ReleaseDir = releaseDir

	if opts.StageOnly {
		res.Action = "staged"
		return res, nil
	}

	if opts.Bootstrap {
		if err := flipCurrent(opts.Root, releaseDir); err != nil {
			return res, err
		}
		res.Action = "bootstrapped"
		return res, nil
	}

	// Wait for an idle window before restarting the controller, if requested.
	if opts.Mode == ModeController && opts.WaitIdle > 0 {
		idle, err := waitUntilIdle(ctx, opts, logger)
		if err != nil {
			return res, err
		}
		if !idle && opts.DeferIfBusy {
			logger.Info("controller remained busy through wait window; leaving release staged for next run", "target", target)
			res.Action = "deferred_busy"
			return res, nil
		}
	}

	// In follow mode, confirm the controller did not move to another release while we staged.
	if opts.FollowController != "" {
		live, _, ferr := controllerSemver(ctx, opts)
		if ferr != nil || live != target {
			logger.Info("controller version changed during staging; leaving current node release running", "staged", target, "controller", live)
			res.Action = "staged"
			return res, nil
		}
	}

	logger.Info("switching to staged release", "from", currentVer, "to", target, "service", opts.Service)
	if err := flipCurrent(opts.Root, releaseDir); err != nil {
		return res, err
	}
	if err := switchAndVerify(ctx, opts, target, currentDir, currentVer, logger); err != nil {
		return res, err
	}
	res.Action = "upgraded"

	if opts.Prune && currentDir != "" {
		freed, perr := pruneAfterUpgrade(opts.Root, opts.DataDir, opts.Arch, releaseDir, currentDir, logger)
		if perr != nil {
			logger.Warn("post-upgrade prune encountered an error; keeping files", "err", perr)
		} else {
			res.PrunedBytes = freed
		}
	}
	return res, nil
}

func detectCurrent(ctx context.Context, opts Options) (dir, ver string) {
	link := filepath.Join(opts.Root, "current")
	resolved, err := filepath.EvalSymlinks(link)
	if err == nil && resolved != "" {
		dir = resolved
		bin := filepath.Join(resolved, "agenthold")
		if v, verr := opts.binaryVersion(ctx, bin); verr == nil && v != "" {
			ver = v
		} else {
			base := filepath.Base(resolved)
			if IsSemver(base) {
				ver = base
			}
		}
	}
	if ver == "" && opts.Mode == ModeController {
		if v, err := queryVersionEndpoint(ctx, opts.HTTPClient, opts.HealthURL); err == nil {
			ver = v
		}
	}
	return dir, ver
}

func resolveTarget(ctx context.Context, opts Options) (version string, skipped bool, err error) {
	if opts.TargetVersion != "" {
		return opts.TargetVersion, false, nil
	}
	if opts.FollowController != "" {
		v, ok, err := controllerSemver(ctx, opts)
		if err != nil {
			return "", false, err
		}
		if !ok {
			return v, true, nil
		}
		return v, false, nil
	}
	return latestGitHubRelease(ctx, opts)
}

func controllerSemver(ctx context.Context, opts Options) (string, bool, error) {
	base := strings.TrimRight(opts.FollowController, "/")
	if err := checkHealthz(ctx, opts.HTTPClient, base); err != nil {
		return "", false, fmt.Errorf("controller %s is not healthy: %w", base, err)
	}
	v, err := queryVersionEndpoint(ctx, opts.HTTPClient, base)
	if err != nil {
		return "", false, fmt.Errorf("controller %s version: %w", base, err)
	}
	if !IsSemver(v) {
		return v, false, nil
	}
	return v, true, nil
}

type githubRelease struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

func latestGitHubRelease(ctx context.Context, opts Options) (string, bool, error) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if opts.Channel == ChannelStable {
		u := fmt.Sprintf("%s/repos/%s/releases/latest", opts.GitHubAPIBase, opts.Repo)
		body, err := getJSON(rctx, opts.HTTPClient, u)
		if err != nil {
			return "", false, fmt.Errorf("fetch latest release from %s: %w", u, err)
		}
		var rel githubRelease
		if err := json.Unmarshal(body, &rel); err != nil {
			return "", false, fmt.Errorf("decode latest release: %w", err)
		}
		if rel.Draft || !IsSemver(rel.TagName) {
			return "", false, fmt.Errorf("latest release tag %q is not a valid semver release", rel.TagName)
		}
		return rel.TagName, false, nil
	}

	u := fmt.Sprintf("%s/repos/%s/releases?per_page=30", opts.GitHubAPIBase, opts.Repo)
	body, err := getJSON(rctx, opts.HTTPClient, u)
	if err != nil {
		return "", false, fmt.Errorf("list releases from %s: %w", u, err)
	}
	var rels []githubRelease
	if err := json.Unmarshal(body, &rels); err != nil {
		return "", false, fmt.Errorf("decode releases list: %w", err)
	}
	for _, rel := range rels {
		if rel.Draft {
			continue
		}
		if IsSemver(rel.TagName) {
			return rel.TagName, false, nil
		}
	}
	return "", false, errors.New("no semver release found on GitHub Releases")
}

func stageRelease(ctx context.Context, opts Options, target string, logger *slog.Logger) (string, error) {
	releasesDir := filepath.Join(opts.Root, "releases")
	if err := os.MkdirAll(releasesDir, 0o755); err != nil {
		return "", err
	}
	releaseDir := filepath.Join(releasesDir, target)
	downloadBase := fmt.Sprintf("%s/%s/releases/download", opts.GitHubReleasesBase, opts.Repo)
	verBase := fmt.Sprintf("%s/%s", downloadBase, target)
	binName := "agenthold-linux-" + opts.Arch
	manifestName := "runtime-linux-" + opts.Arch + ".manifest.json"

	sumsData, err := fetchSmall(ctx, opts.HTTPClient, verBase+"/SHA256SUMS", 64<<10)
	if err != nil {
		return "", fmt.Errorf("download SHA256SUMS for %s: %w", target, err)
	}
	sums, err := parseSHA256SUMS(sumsData)
	if err != nil {
		return "", fmt.Errorf("parse SHA256SUMS for %s: %w", target, err)
	}
	wantBinSHA, ok1 := sums[binName]
	wantManifestSHA, ok2 := sums[manifestName]
	if !ok1 || !ok2 {
		return "", fmt.Errorf("SHA256SUMS for %s does not list both %s and %s", target, binName, manifestName)
	}

	manifestData, err := fetchSmall(ctx, opts.HTTPClient, verBase+"/"+manifestName, 64<<10)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", manifestName, err)
	}
	if sha256Hex(manifestData) != wantManifestSHA {
		return "", fmt.Errorf("%s checksum mismatch", manifestName)
	}
	keys, err := runtimeassets.ParseRuntimeManifest(manifestData, target, opts.Arch)
	if err != nil {
		return "", err
	}

	// Reuse an already-staged release directory if its binary matches SHA256SUMS.
	alreadyStagedBin := false
	existingBin := filepath.Join(releaseDir, "agenthold")
	if ok, verr := fileMatchesSHA256(existingBin, wantBinSHA); verr == nil && ok {
		alreadyStagedBin = true
		logger.Info("release binary already staged", "version", target, "path", existingBin)
	}

	// Pre-stage guest assets into DataDir while the existing service continues running.
	var staged runtimeassets.StagedAssets
	if !opts.SkipAssets {
		logger.Info("staging guest assets", "version", target, "kernel", keys.Kernel, "base", keys.Base, "harnesses", keys.Harnesses)
		staged, err = runtimeassets.Stage(ctx, opts.DataDir, opts.Arch, keys, runtimeassets.Options{
			AssetsURL:         opts.AssetsURL,
			GitHubReleasesURL: downloadBase,
			HTTPClient:        opts.HTTPClient,
			Log:               logger,
		})
		if err != nil {
			return "", fmt.Errorf("stage guest assets for %s: %w", target, err)
		}
	}

	if alreadyStagedBin {
		// Ensure asset manifests are recorded in the release directory for safe pruning.
		if !opts.SkipAssets {
			if err := writeReleaseAssetManifests(releaseDir, staged); err != nil {
				return "", err
			}
		}
		return releaseDir, nil
	}

	tmpDir, err := os.MkdirTemp(opts.Root, ".stage-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	if err := os.Chmod(tmpDir, 0o755); err != nil {
		return "", err
	}

	tmpBin := filepath.Join(tmpDir, "agenthold")
	logger.Info("downloading release binary", "version", target, "arch", opts.Arch)
	if err := downloadVerified(ctx, opts.HTTPClient, verBase+"/"+binName, tmpBin, wantBinSHA, 500<<20); err != nil {
		return "", fmt.Errorf("download %s: %w", binName, err)
	}
	if err := os.Chmod(tmpBin, 0o755); err != nil {
		return "", err
	}
	gotVer, err := opts.binaryVersion(ctx, tmpBin)
	if err != nil || gotVer != target {
		return "", fmt.Errorf("staged binary reports version %q, want %q (err: %v)", gotVer, target, err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "runtime.manifest.json"), manifestData, 0o644); err != nil {
		return "", err
	}
	if !opts.SkipAssets {
		if err := writeReleaseAssetManifests(tmpDir, staged); err != nil {
			return "", err
		}
	}
	if err := os.RemoveAll(releaseDir); err != nil {
		return "", err
	}
	if err := os.Rename(tmpDir, releaseDir); err != nil {
		return "", err
	}
	return releaseDir, nil
}

func writeReleaseAssetManifests(dir string, staged runtimeassets.StagedAssets) error {
	writeOne := func(name string, a runtimeassets.Asset) error {
		b, err := json.Marshal(a)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, name), b, 0o644)
	}
	if err := writeOne("kernel.json", staged.Kernel); err != nil {
		return err
	}
	if err := writeOne("base.json", staged.Base); err != nil {
		return err
	}
	if staged.Harnesses != nil {
		if err := writeOne("harnesses.json", *staged.Harnesses); err != nil {
			return err
		}
	}
	return nil
}

func flipCurrent(root, releaseDir string) error {
	tmpLink := filepath.Join(root, fmt.Sprintf(".current.next.%d", os.Getpid()))
	_ = os.Remove(tmpLink)
	if err := os.Symlink(releaseDir, tmpLink); err != nil {
		return err
	}
	if err := os.Rename(tmpLink, filepath.Join(root, "current")); err != nil {
		_ = os.Remove(tmpLink)
		return err
	}
	return nil
}

func waitUntilIdle(ctx context.Context, opts Options, logger *slog.Logger) (bool, error) {
	deadline := time.Now().Add(opts.WaitIdle)
	logged := false
	for {
		st, err := ReadStatus(ctx, opts.DataDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Older server without control.sock: cannot inspect busyness, proceed immediately.
				return true, nil
			}
			logger.Warn("could not read controller control socket; proceeding with restart", "err", err)
			return true, nil
		}
		if !st.Busy {
			return true, nil
		}
		if !logged {
			logger.Info("waiting for active work to finish before restarting", "active_turns", st.ActiveTurns, "active_builds", st.ActiveBuilds, "wait_idle", opts.WaitIdle.String())
			logged = true
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(opts.pollInterval):
		}
	}
}

func switchAndVerify(ctx context.Context, opts Options, target, previousDir, previousVer string, logger *slog.Logger) error {
	rollback := func(cause error) error {
		logger.Error("upgrade failed health checks; rolling back", "target", target, "previous", previousVer, "err", cause)
		if err := flipCurrent(opts.Root, previousDir); err != nil {
			return fmt.Errorf("%w (rollback symlink failed: %v)", cause, err)
		}
		if err := opts.restartService(ctx, opts.Service); err != nil {
			return fmt.Errorf("%w (rollback restart failed: %v)", cause, err)
		}
		if waitHealthy(ctx, opts, previousVer, min(opts.HealthTimeout, 3*time.Minute)) {
			logger.Info("rollback restored previous release", "version", previousVer)
		} else {
			logger.Error("rollback did not become healthy", "version", previousVer)
		}
		return cause
	}

	if err := opts.restartService(ctx, opts.Service); err != nil {
		return rollback(fmt.Errorf("restart %s: %w", opts.Service, err))
	}
	if !waitHealthy(ctx, opts, target, opts.HealthTimeout) {
		return rollback(fmt.Errorf("%s did not become healthy on %s within %s", opts.Service, target, opts.HealthTimeout))
	}
	logger.Info("upgrade complete and healthy", "version", target, "service", opts.Service)
	return nil
}

func waitHealthy(ctx context.Context, opts Options, wantVersion string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if opts.Mode == ModeNode {
			if opts.nodeHealthy(ctx, opts.Service, wantVersion) {
				return true
			}
		} else {
			if checkHealthz(ctx, opts.HTTPClient, opts.HealthURL) == nil {
				if v, err := queryVersionEndpoint(ctx, opts.HTTPClient, opts.HealthURL); err == nil && (wantVersion == "" || v == wantVersion) {
					return true
				}
			}
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(opts.pollInterval):
		}
	}
}

func checkHealthz(ctx context.Context, client *http.Client, baseURL string) error {
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, baseURL+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func queryVersionEndpoint(ctx context.Context, client *http.Client, baseURL string) (string, error) {
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body, err := getJSON(rctx, client, baseURL+"/api/v1/version")
	if err != nil {
		return "", err
	}
	var reply struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return "", err
	}
	if reply.Version == "" {
		return "", errors.New("empty version")
	}
	return reply.Version, nil
}

func getJSON(ctx context.Context, client *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "agenthold-upgrader")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

func fetchSmall(ctx context.Context, client *http.Client, u string, maxBytes int64) ([]byte, error) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agenthold-upgrader")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file larger than %d bytes", maxBytes)
	}
	return data, nil
}

func downloadVerified(ctx context.Context, client *http.Client, u, dest, wantSHA string, maxBytes int64) error {
	rctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "agenthold-upgrader")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return err
	}
	if n > maxBytes {
		return fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSHA {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", got, wantSHA)
	}
	return f.Sync()
}

func parseSHA256SUMS(data []byte) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		if len(sum) != 64 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("duplicate SHA256SUMS entry for %s", name)
		}
		out[name] = sum
	}
	return out, sc.Err()
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func fileMatchesSHA256(path, want string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return hex.EncodeToString(h.Sum(nil)) == want, nil
}

func defaultRestartService(ctx context.Context, service string) error {
	out, err := exec.CommandContext(ctx, "systemctl", "restart", service).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func defaultServiceActive(ctx context.Context, service string) bool {
	return exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", service).Run() == nil
}

func defaultNodeHealthy(ctx context.Context, service, wantVersion string) bool {
	if !defaultServiceActive(ctx, service) {
		return false
	}
	invOut, err := exec.CommandContext(ctx, "systemctl", "show", "-P", "InvocationID", service).Output()
	if err != nil {
		return false
	}
	inv := strings.TrimSpace(string(invOut))
	if inv == "" {
		return false
	}
	logOut, err := exec.CommandContext(ctx, "journalctl", "--no-pager", "-o", "cat", "_SYSTEMD_INVOCATION_ID="+inv).Output()
	if err != nil {
		return false
	}
	text := string(logOut)
	hasStart := false
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, `"msg":"edge node starting"`) && (wantVersion == "" || strings.Contains(line, `"version":"`+wantVersion+`"`)) {
			hasStart = true
			break
		}
	}
	return hasStart && strings.Contains(text, `"msg":"connected to controller"`)
}

func defaultBinaryVersion(ctx context.Context, path string) (string, error) {
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return "", err
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) < 2 || fields[0] != "agenthold" {
		return "", fmt.Errorf("unexpected --version output %q", strings.TrimSpace(string(out)))
	}
	return fields[1], nil
}
