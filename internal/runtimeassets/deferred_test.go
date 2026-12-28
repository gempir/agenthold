package runtimeassets

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/klauspost/compress/zstd"
)

func compressBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	out := enc.EncodeAll(raw, nil)
	_ = enc.Close()
	return out
}

func makeAssetFixture(t *testing.T, kind, arch, key string, raw []byte) (Asset, []byte, []byte) {
	t.Helper()
	zst := compressBytes(t, raw)
	a := Asset{
		Format:     1,
		Kind:       kind,
		Arch:       arch,
		Key:        key,
		SHA256:     digest(raw).SHA256,
		Size:       int64(len(raw)),
		Compressed: digest(zst),
	}
	manifestBytes, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return a, manifestBytes, zst
}

func TestPrepareFetchesFromGitHubReleases(t *testing.T) {
	arch := runtime.GOARCH
	kKey := strings.Repeat("1", 32)
	bKey := strings.Repeat("2", 32)
	hKey := strings.Repeat("3", 32)

	kRaw := []byte("github-kernel-bytes")
	bRaw := bytes.Repeat([]byte("github-base-bytes\n"), 64)
	hRaw := bytes.Repeat([]byte("github-harnesses-bytes\n"), 32)

	kAsset, kJSON, kZst := makeAssetFixture(t, KindKernel, arch, kKey, kRaw)
	bAsset, bJSON, bZst := makeAssetFixture(t, KindBase, arch, bKey, bRaw)
	hAsset, hJSON, hZst := makeAssetFixture(t, KindHarnesses, arch, hKey, hRaw)

	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/download/asset-kernel-" + kKey + "/kernel-" + arch + "-" + kKey + ".json":
			_, _ = w.Write(kJSON)
		case "/releases/download/asset-kernel-" + kKey + "/kernel-" + arch + "-" + kKey + ".zst":
			_, _ = w.Write(kZst)
		case "/releases/download/asset-base-" + bKey + "/base-" + arch + "-" + bKey + ".json":
			_, _ = w.Write(bJSON)
		case "/releases/download/asset-base-" + bKey + "/base-" + arch + "-" + bKey + ".zst":
			_, _ = w.Write(bZst)
		case "/releases/download/asset-harnesses-" + hKey + "/harnesses-" + arch + "-" + hKey + ".json":
			_, _ = w.Write(hJSON)
		case "/releases/download/asset-harnesses-" + hKey + "/harnesses-" + arch + "-" + hKey + ".zst":
			_, _ = w.Write(hZst)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()

	fc, jl := []byte("fc-bin"), []byte("jl-bin")
	files := fstest.MapFS{
		"firecracker": {Data: fc},
		"jailer":      {Data: jl},
	}
	m := manifest{
		Format:    2,
		Version:   "v2.0.0",
		Arch:      arch,
		Files:     map[string]artifact{"firecracker": digest(fc), "jailer": digest(jl)},
		Kernel:    assetRef{Key: kKey},
		Base:      assetRef{Key: bKey},
		Harnesses: &assetRef{Key: hKey},
	}
	mBytes, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	files["manifest.json"] = &fstest.MapFile{Data: mBytes}

	dir := privateDir(t)
	paths, err := prepare(t.Context(), dir, files, gh.Client(), Options{
		GitHubReleasesURL: gh.URL + "/releases/download",
		Log:               slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("prepare from GitHub Releases: %v", err)
	}
	if paths.Updater != nil {
		t.Fatalf("expected no pending background updates, got %v", paths.Updater.Pending())
	}
	for kind, pair := range map[string]struct {
		gotPath string
		want    []byte
		asset   Asset
	}{
		KindKernel:    {paths.Kernel, kRaw, kAsset},
		KindBase:      {paths.BaseImage, bRaw, bAsset},
		KindHarnesses: {paths.HarnessesImage, hRaw, hAsset},
	} {
		got, err := os.ReadFile(pair.gotPath)
		if err != nil || !bytes.Equal(got, pair.want) {
			t.Fatalf("%s mismatch: err=%v len=%d want=%d", kind, err, len(got), len(pair.want))
		}
		if _, _, err := ReadAsset(dir, arch, kind, pair.asset.Key); err != nil {
			t.Fatalf("%s manifest not saved: %v", kind, err)
		}
	}

	// Disabling GitHub fallback ("off") with no other sources must fail.
	if _, err := prepare(t.Context(), privateDir(t), files, gh.Client(), Options{
		GitHubReleasesURL: "off",
		Log:               slog.New(slog.DiscardHandler),
	}); err == nil {
		t.Fatal("expected error when GitHubReleasesURL is off and no AssetsURL is set")
	}
}

func TestAllowDeferredStartsWithLocalAndUpdatesInBackground(t *testing.T) {
	arch := runtime.GOARCH
	oldKKey, newKKey := strings.Repeat("a", 32), strings.Repeat("1", 32)
	oldBKey, newBKey := strings.Repeat("b", 32), strings.Repeat("2", 32)
	oldHKey, newHKey := strings.Repeat("c", 32), strings.Repeat("3", 32)

	oldKRaw, newKRaw := []byte("old-kernel"), []byte("new-kernel")
	oldBRaw, newBRaw := []byte("old-base-image"), []byte("new-base-image")
	oldHRaw, newHRaw := []byte("old-harnesses"), []byte("new-harnesses")

	oldK, oldKJSON, _ := makeAssetFixture(t, KindKernel, arch, oldKKey, oldKRaw)
	oldB, oldBJSON, _ := makeAssetFixture(t, KindBase, arch, oldBKey, oldBRaw)
	oldH, oldHJSON, _ := makeAssetFixture(t, KindHarnesses, arch, oldHKey, oldHRaw)

	newK, newKJSON, newKZst := makeAssetFixture(t, KindKernel, arch, newKKey, newKRaw)
	newB, newBJSON, newBZst := makeAssetFixture(t, KindBase, arch, newBKey, newBRaw)
	newH, newHJSON, newHZst := makeAssetFixture(t, KindHarnesses, arch, newHKey, newHRaw)

	dir := privateDir(t)
	canonicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Seed old verified local assets (as left by a previous release).
	for _, seed := range []struct {
		a    Asset
		json []byte
		raw  []byte
	}{
		{oldK, oldKJSON, oldKRaw},
		{oldB, oldBJSON, oldBRaw},
		{oldH, oldHJSON, oldHRaw},
	} {
		mp := ManifestPath(canonicalDir, arch, seed.a.Kind, seed.a.Key)
		if err := os.MkdirAll(filepath.Dir(mp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mp, seed.json, 0o644); err != nil {
			t.Fatal(err)
		}
		wp := seed.a.WorkPath(canonicalDir)
		if err := os.MkdirAll(filepath.Dir(wp), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wp, seed.raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var hits atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/releases/download/asset-kernel-" + newKKey + "/kernel-" + arch + "-" + newKKey + ".json":
			_, _ = w.Write(newKJSON)
		case "/releases/download/asset-kernel-" + newKKey + "/kernel-" + arch + "-" + newKKey + ".zst":
			_, _ = w.Write(newKZst)
		case "/releases/download/asset-base-" + newBKey + "/base-" + arch + "-" + newBKey + ".json":
			_, _ = w.Write(newBJSON)
		case "/releases/download/asset-base-" + newBKey + "/base-" + arch + "-" + newBKey + ".zst":
			_, _ = w.Write(newBZst)
		case "/releases/download/asset-harnesses-" + newHKey + "/harnesses-" + arch + "-" + newHKey + ".json":
			_, _ = w.Write(newHJSON)
		case "/releases/download/asset-harnesses-" + newHKey + "/harnesses-" + arch + "-" + newHKey + ".zst":
			_, _ = w.Write(newHZst)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()

	fc, jl := []byte("fc"), []byte("jl")
	files := fstest.MapFS{"firecracker": {Data: fc}, "jailer": {Data: jl}}
	m := manifest{
		Format:    2,
		Version:   "v2.1.0",
		Arch:      arch,
		Files:     map[string]artifact{"firecracker": digest(fc), "jailer": digest(jl)},
		Kernel:    assetRef{Key: newKKey},
		Base:      assetRef{Key: newBKey},
		Harnesses: &assetRef{Key: newHKey},
	}
	mBytes, _ := json.Marshal(m)
	files["manifest.json"] = &fstest.MapFile{Data: mBytes}

	paths, err := prepare(t.Context(), canonicalDir, files, gh.Client(), Options{
		GitHubReleasesURL: gh.URL + "/releases/download",
		AllowDeferred:     true,
		Log:               slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("deferred prepare failed: %v", err)
	}
	// Startup must NOT have touched the network when verified local assets exist.
	if hits.Load() != 0 {
		t.Fatalf("expected 0 network hits during deferred startup, got %d", hits.Load())
	}
	if paths.Kernel != oldK.WorkPath(canonicalDir) || paths.BaseImage != oldB.WorkPath(canonicalDir) || paths.HarnessesImage != oldH.WorkPath(canonicalDir) {
		t.Fatalf("startup did not reuse old local assets: %+v", paths)
	}
	if paths.Updater == nil || len(paths.Updater.Pending()) != 3 {
		t.Fatalf("expected 3 pending background updates, got %v", paths.Updater.Pending())
	}

	// Run background updater and verify all three callbacks fire with new paths.
	var mu sync.Mutex
	gotUpdates := map[string]AssetUpdate{}
	paths.Updater.retryMin = 5 * time.Millisecond
	paths.Updater.Run(t.Context(), func(u AssetUpdate) {
		mu.Lock()
		gotUpdates[u.Kind] = u
		mu.Unlock()
	})
	if len(gotUpdates) != 3 {
		t.Fatalf("expected 3 updates, got %+v", gotUpdates)
	}
	if gotUpdates[KindKernel].Path != newK.WorkPath(canonicalDir) ||
		gotUpdates[KindBase].Path != newB.WorkPath(canonicalDir) ||
		gotUpdates[KindHarnesses].Path != newH.WorkPath(canonicalDir) {
		t.Fatalf("unexpected updated paths: %+v", gotUpdates)
	}

	// Subsequent startup must use the newly fetched assets directly with no pending updates.
	hitsBefore := hits.Load()
	paths2, err := prepare(t.Context(), canonicalDir, files, gh.Client(), Options{
		GitHubReleasesURL: gh.URL + "/releases/download",
		AllowDeferred:     true,
		Log:               slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("second prepare failed: %v", err)
	}
	if paths2.Updater != nil || hits.Load() != hitsBefore {
		t.Fatalf("expected no pending updates or network calls on second start")
	}
	if paths2.Kernel != newK.WorkPath(canonicalDir) || paths2.BaseImage != newB.WorkPath(canonicalDir) || paths2.HarnessesImage != newH.WorkPath(canonicalDir) {
		t.Fatalf("second start paths mismatch: %+v", paths2)
	}
}

func TestStageAndParseRuntimeManifest(t *testing.T) {
	oldBoot := bootID
	bootID = func() (string, error) { return "boot-stage-1", nil }
	t.Cleanup(func() { bootID = oldBoot })
	oldSettle := recordSettle
	recordSettle = 10 * time.Millisecond
	t.Cleanup(func() { recordSettle = oldSettle })

	arch := runtime.GOARCH
	kKey := strings.Repeat("4", 32)
	bKey := strings.Repeat("5", 32)
	hKey := strings.Repeat("6", 32)

	_, kJSON, kZst := makeAssetFixture(t, KindKernel, arch, kKey, []byte("staged-kernel"))
	bAsset, bJSON, bZst := makeAssetFixture(t, KindBase, arch, bKey, []byte("staged-base"))
	hAsset, hJSON, hZst := makeAssetFixture(t, KindHarnesses, arch, hKey, []byte("staged-harnesses"))

	var hits atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/dl/asset-kernel-" + kKey + "/kernel-" + arch + "-" + kKey + ".json":
			_, _ = w.Write(kJSON)
		case "/dl/asset-kernel-" + kKey + "/kernel-" + arch + "-" + kKey + ".zst":
			_, _ = w.Write(kZst)
		case "/dl/asset-base-" + bKey + "/base-" + arch + "-" + bKey + ".json":
			_, _ = w.Write(bJSON)
		case "/dl/asset-base-" + bKey + "/base-" + arch + "-" + bKey + ".zst":
			_, _ = w.Write(bZst)
		case "/dl/asset-harnesses-" + hKey + "/harnesses-" + arch + "-" + hKey + ".json":
			_, _ = w.Write(hJSON)
		case "/dl/asset-harnesses-" + hKey + "/harnesses-" + arch + "-" + hKey + ".zst":
			_, _ = w.Write(hZst)
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()

	rtManifest, _ := json.Marshal(manifest{
		Format:    2,
		Version:   "v3.0.0",
		Arch:      arch,
		Kernel:    assetRef{Key: kKey},
		Base:      assetRef{Key: bKey},
		Harnesses: &assetRef{Key: hKey},
	})
	keys, err := ParseRuntimeManifest(rtManifest, "v3.0.0", arch)
	if err != nil {
		t.Fatalf("ParseRuntimeManifest: %v", err)
	}
	if keys.Kernel != kKey || keys.Base != bKey || keys.Harnesses != hKey {
		t.Fatalf("unexpected keys: %+v", keys)
	}

	dir := privateDir(t)
	staged, err := Stage(context.Background(), dir, arch, keys, Options{
		GitHubReleasesURL: gh.URL + "/dl",
		HTTPClient:        gh.Client(),
		Log:               slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if !recorded(staged.BasePath, bAsset.file().artifact) {
		t.Fatal("staged base image did not leave a .verified record")
	}
	if !recorded(staged.HarnessesPath, hAsset.file().artifact) {
		t.Fatal("staged harnesses image did not leave a .verified record")
	}

	// Second Stage call must reuse verified records with zero network requests.
	hitsAfterFirst := hits.Load()
	if _, err := Stage(context.Background(), dir, arch, keys, Options{
		GitHubReleasesURL: gh.URL + "/dl",
		HTTPClient:        gh.Client(),
		Log:               slog.New(slog.DiscardHandler),
	}); err != nil {
		t.Fatalf("second Stage: %v", err)
	}
	if hits.Load() != hitsAfterFirst {
		t.Fatalf("expected 0 extra network requests on cached Stage, got %d", hits.Load()-hitsAfterFirst)
	}
}
