package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

type fakeReleaseServer struct {
	server        *httptest.Server
	latestTag     string
	version       string
	arch          string
	binaryBytes   []byte
	manifestBytes []byte
	sumsBytes     []byte
	assets        map[string][]byte // path -> bytes
}

func newFakeGitHub(t *testing.T, ver, kKey, bKey, hKey string) *fakeReleaseServer {
	t.Helper()
	arch := runtime.GOARCH
	bin := []byte("#!/bin/sh\necho 'agenthold " + ver + " (abcdef123456)'\n")
	rtManifest, _ := json.Marshal(map[string]any{
		"format":    2,
		"version":   ver,
		"arch":      arch,
		"files":     map[string]any{},
		"kernel":    map[string]string{"key": kKey},
		"base":      map[string]string{"key": bKey},
		"harnesses": map[string]string{"key": hKey},
	})
	binName := "agenthold-linux-" + arch
	rtName := "runtime-linux-" + arch + ".manifest.json"
	sums := fmt.Sprintf("%s  %s\n%s  %s\n", sha256Hex(bin), binName, sha256Hex(rtManifest), rtName)

	assets := map[string][]byte{}
	addAsset := func(kind, key string, raw []byte) {
		enc, err := zstd.NewWriter(nil)
		if err != nil {
			t.Fatal(err)
		}
		zst := enc.EncodeAll(raw, nil)
		_ = enc.Close()
		meta, _ := json.Marshal(map[string]any{
			"format": 1,
			"kind":   kind,
			"arch":   arch,
			"key":    key,
			"sha256": sha256Hex(raw),
			"size":   int64(len(raw)),
			"compressed": map[string]any{
				"sha256": sha256Hex(zst),
				"size":   int64(len(zst)),
			},
		})
		prefix := "/gempir/agenthold/releases/download/asset-" + kind + "-" + key + "/" + kind + "-" + arch + "-" + key
		assets[prefix+".json"] = meta
		assets[prefix+".zst"] = zst
	}
	addAsset("kernel", kKey, []byte("kernel-"+ver))
	addAsset("base", bKey, []byte("base-"+ver))
	addAsset("harnesses", hKey, []byte("harnesses-"+ver))

	fs := &fakeReleaseServer{
		latestTag:     ver,
		version:       ver,
		arch:          arch,
		binaryBytes:   bin,
		manifestBytes: rtManifest,
		sumsBytes:     []byte(sums),
		assets:        assets,
	}
	fs.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/gempir/agenthold/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{TagName: fs.latestTag})
		case "/repos/gempir/agenthold/releases":
			_ = json.NewEncoder(w).Encode([]githubRelease{
				{TagName: "asset-base-" + bKey},
				{TagName: fs.latestTag, Prerelease: strings.Contains(fs.latestTag, "-")},
			})
		case "/gempir/agenthold/releases/download/" + ver + "/SHA256SUMS":
			_, _ = w.Write(fs.sumsBytes)
		case "/gempir/agenthold/releases/download/" + ver + "/" + binName:
			_, _ = w.Write(fs.binaryBytes)
		case "/gempir/agenthold/releases/download/" + ver + "/" + rtName:
			_, _ = w.Write(fs.manifestBytes)
		default:
			if data, ok := fs.assets[r.URL.Path]; ok {
				_, _ = w.Write(data)
				return
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fs.server.Close)
	return fs
}

func makePrivateDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestUpgradeBootstrapThenUpgradeAndRollback(t *testing.T) {
	k1, b1, h1 := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	k2, b2, h2 := strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("3", 32)
	gh1 := newFakeGitHub(t, "v0.7.0", k1, b1, h1)
	gh2 := newFakeGitHub(t, "v0.8.0", k2, b2, h2)

	root := t.TempDir()
	dataDir := makePrivateDir(t)

	// 1. Bootstrap v0.7.0.
	res, err := Run(t.Context(), Options{
		GitHubAPIBase:      gh1.server.URL,
		GitHubReleasesBase: gh1.server.URL,
		Root:               root,
		DataDir:            dataDir,
		Bootstrap:          true,
		HTTPClient:         gh1.server.Client(),
		Log:                slog.New(slog.DiscardHandler),
		binaryVersion:      func(_ context.Context, _ string) (string, error) { return "v0.7.0", nil },
	})
	if err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if res.Action != "bootstrapped" || res.TargetVersion != "v0.7.0" {
		t.Fatalf("unexpected bootstrap result: %+v", res)
	}

	// 2. Simulate running controller serving healthz + version.
	var liveVersion atomic.Value
	liveVersion.Store("v0.7.0")
	var healthy atomic.Bool
	healthy.Store(true)
	ctrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy.Load() {
			http.Error(w, "unhealthy", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/healthz":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/api/v1/version":
			_ = json.NewEncoder(w).Encode(map[string]string{"version": liveVersion.Load().(string)})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ctrl.Close()

	// 3. Successful unattended upgrade v0.7.0 -> v0.8.0.
	res, err = Run(t.Context(), Options{
		GitHubAPIBase:      gh2.server.URL,
		GitHubReleasesBase: gh2.server.URL,
		Root:               root,
		DataDir:            dataDir,
		HealthURL:          ctrl.URL,
		HealthTimeout:      2 * time.Second,
		Prune:              true,
		HTTPClient:         gh2.server.Client(),
		Log:                slog.New(slog.DiscardHandler),
		pollInterval:       10 * time.Millisecond,
		serviceActive:      func(context.Context, string) bool { return true },
		restartService: func(context.Context, string) error {
			target, _ := os.Readlink(filepath.Join(root, "current"))
			liveVersion.Store(filepath.Base(target))
			return nil
		},
		binaryVersion: func(_ context.Context, p string) (string, error) {
			if strings.Contains(p, "v0.7.0") {
				return "v0.7.0", nil
			}
			return "v0.8.0", nil
		},
	})
	if err != nil {
		t.Fatalf("upgrade to v0.8.0: %v", err)
	}
	if res.Action != "upgraded" || res.TargetVersion != "v0.8.0" {
		t.Fatalf("unexpected upgrade result: %+v", res)
	}
	link, _ := os.Readlink(filepath.Join(root, "current"))
	if filepath.Base(link) != "v0.8.0" {
		t.Fatalf("current symlink = %q, want v0.8.0", link)
	}

	// 4. Failed healthcheck on v0.9.0 triggers automatic rollback to v0.8.0.
	gh3 := newFakeGitHub(t, "v0.9.0", k2, b2, h2)
	_, err = Run(t.Context(), Options{
		GitHubAPIBase:      gh3.server.URL,
		GitHubReleasesBase: gh3.server.URL,
		Root:               root,
		DataDir:            dataDir,
		HealthURL:          ctrl.URL,
		HealthTimeout:      60 * time.Millisecond,
		HTTPClient:         gh3.server.Client(),
		Log:                slog.New(slog.DiscardHandler),
		pollInterval:       10 * time.Millisecond,
		serviceActive:      func(context.Context, string) bool { return true },
		restartService: func(context.Context, string) error {
			target, _ := os.Readlink(filepath.Join(root, "current"))
			v := filepath.Base(target)
			if v == "v0.9.0" {
				healthy.Store(false)
			} else {
				healthy.Store(true)
				liveVersion.Store(v)
			}
			return nil
		},
		binaryVersion: func(_ context.Context, p string) (string, error) {
			if strings.Contains(p, "v0.8.0") {
				return "v0.8.0", nil
			}
			return "v0.9.0", nil
		},
	})
	if err == nil {
		t.Fatal("expected unhealthy v0.9.0 upgrade to fail")
	}
	link, _ = os.Readlink(filepath.Join(root, "current"))
	if filepath.Base(link) != "v0.8.0" {
		t.Fatalf("rollback failed: current symlink = %q, want v0.8.0", link)
	}
}

func TestUpgradeDefersWhenBusyAndCompletesWhenIdle(t *testing.T) {
	k1, b1, h1 := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	gh := newFakeGitHub(t, "v0.8.0", k1, b1, h1)

	root := t.TempDir()
	dataDir := makePrivateDir(t)
	// Seed existing v0.7.0 release directory + current symlink.
	prevDir := filepath.Join(root, "releases", "v0.7.0")
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, "agenthold"), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := flipCurrent(root, prevDir); err != nil {
		t.Fatal(err)
	}

	var busy atomic.Bool
	busy.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := ServeStatus(ctx, dataDir, func() RuntimeStatus {
		turns := 0
		if busy.Load() {
			turns = 1
		}
		return RuntimeStatus{Version: "v0.7.0", ActiveTurns: turns}
	}); err != nil {
		t.Fatalf("ServeStatus: %v", err)
	}

	var restarts atomic.Int32
	res, err := Run(t.Context(), Options{
		GitHubAPIBase:      gh.server.URL,
		GitHubReleasesBase: gh.server.URL,
		Root:               root,
		DataDir:            dataDir,
		WaitIdle:           50 * time.Millisecond,
		DeferIfBusy:        true,
		HTTPClient:         gh.server.Client(),
		Log:                slog.New(slog.DiscardHandler),
		pollInterval:       10 * time.Millisecond,
		serviceActive:      func(context.Context, string) bool { return true },
		restartService: func(context.Context, string) error {
			restarts.Add(1)
			return errors.New("should not restart while busy")
		},
		binaryVersion: func(_ context.Context, p string) (string, error) {
			if strings.Contains(p, "v0.7.0") {
				return "v0.7.0", nil
			}
			return "v0.8.0", nil
		},
	})
	if err != nil {
		t.Fatalf("busy defer run: %v", err)
	}
	if res.Action != "deferred_busy" || restarts.Load() != 0 {
		t.Fatalf("expected deferred_busy with 0 restarts, got %+v restarts=%d", res, restarts.Load())
	}
	// Release must already be staged on disk so the next idle run is instant.
	if _, err := os.Stat(filepath.Join(root, "releases", "v0.8.0", "agenthold")); err != nil {
		t.Fatalf("release was not staged while deferred: %v", err)
	}

	// Verify ReadStatus reflects idle once work stops.
	busy.Store(false)
	st, err := ReadStatus(t.Context(), dataDir)
	if err != nil || st.Busy || st.ActiveTurns != 0 {
		t.Fatalf("ReadStatus = %+v, err=%v", st, err)
	}
}

func TestUpgradeFollowsControllerAndPrunesSafely(t *testing.T) {
	k1, b1, h1 := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)
	k2, b2, h2 := strings.Repeat("1", 32), strings.Repeat("2", 32), strings.Repeat("3", 32)
	gh := newFakeGitHub(t, "v0.8.0", k2, b2, h2)

	root := t.TempDir()
	dataDir := makePrivateDir(t)

	// Seed v0.7.0 release + an older unreferenced base AND an agent-referenced base.
	oldSHA := strings.Repeat("0", 64)
	usedSHA := strings.Repeat("9", 64)
	prevDir := filepath.Join(root, "releases", "v0.7.0")
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, "agenthold"), []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prevDir, "base.json"), []byte(`{"sha256":"`+usedSHA+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := flipCurrent(root, prevDir); err != nil {
		t.Fatal(err)
	}
	baseDir := filepath.Join(dataDir, "base")
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, sha := range []string{oldSHA, usedSHA} {
		if err := os.WriteFile(filepath.Join(baseDir, sha+".ext4"), []byte("img"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Agent references usedSHA, while oldSHA is unreferenced and must be pruned.
	agentDir := filepath.Join(dataDir, "agents", "ag_keep")
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, "state.json"), []byte(`{"baseImagePath":"`+filepath.Join(baseDir, usedSHA+".ext4")+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Controller serves v0.8.0.
	ctrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/api/v1/version":
			_, _ = w.Write([]byte(`{"version":"v0.8.0"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ctrl.Close()

	// Unused keys silence linter; k1/b1/h1 reserved for clarity.
	_ = k1 + b1 + h1

	res, err := Run(t.Context(), Options{
		GitHubAPIBase:      gh.server.URL,
		GitHubReleasesBase: gh.server.URL,
		FollowController:   ctrl.URL,
		Mode:               ModeNode,
		Root:               root,
		DataDir:            dataDir,
		Prune:              true,
		HTTPClient:         gh.server.Client(),
		Log:                slog.New(slog.DiscardHandler),
		pollInterval:       10 * time.Millisecond,
		serviceActive:      func(context.Context, string) bool { return true },
		restartService:     func(context.Context, string) error { return nil },
		nodeHealthy:        func(_ context.Context, _, want string) bool { return want == "v0.8.0" },
		binaryVersion: func(_ context.Context, p string) (string, error) {
			if strings.Contains(p, "v0.7.0") {
				return "v0.7.0", nil
			}
			return "v0.8.0", nil
		},
	})
	if err != nil {
		t.Fatalf("node follow upgrade: %v", err)
	}
	if res.Action != "upgraded" || res.TargetVersion != "v0.8.0" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(baseDir, usedSHA+".ext4")); err != nil {
		t.Fatalf("referenced base image was pruned: %v", err)
	}
	if _, err := os.Stat(filepath.Join(baseDir, oldSHA+".ext4")); !os.IsNotExist(err) {
		t.Fatalf("unreferenced old base image was not pruned (err=%v)", err)
	}
}
