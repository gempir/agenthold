package runtimeassets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The guest kernel, base image and harnesses layer are content-addressed assets: built natively
// per architecture (in CI via assets.yml or locally via scripts/release/build-assets.sh), named
// by their key (the hash of their build inputs, which a release binary embeds) and described by
// an asset manifest:
//
//	{"format":1,"kind":"base","arch":"arm64","key":"<32 hex>",
//	 "sha256":"<uncompressed>","size":N,"compressed":{"sha256":"<.zst>","size":N}}
//
// A /dl/ asset source serves:
//
//	assets/<arch>/<kind>-<key>.json   the manifest
//	assets/<arch>/<kind>-<key>.zst    the zstd-compressed file
//
// A GitHub Releases asset source serves the same files under release tag `asset-<kind>-<key>`:
//
//	<base>/asset-<kind>-<key>/<kind>-<arch>-<key>.json
//	<base>/asset-<kind>-<key>/<kind>-<arch>-<key>.zst
//
// In a data directory the manifest is kept as assets/<arch>/<kind>-<key>.json, the working copy
// as kernel/<sha256>, base/<sha256>.ext4 or harnesses/<sha256>.ext4 (agents' state names the
// base by this path) and the compressed file next to it with ".zst" appended, which /dl/ serves.
const (
	KindKernel    = "kernel"
	KindBase      = "base"
	KindHarnesses = "harnesses"
)

// Asset is one asset manifest.
type Asset struct {
	Format     int      `json:"format"`
	Kind       string   `json:"kind"`
	Arch       string   `json:"arch"`
	Key        string   `json:"key"`
	SHA256     string   `json:"sha256"`
	Size       int64    `json:"size"`
	Compressed artifact `json:"compressed"`
}

// CompressedSHA256 pins the compressed file.
func (a Asset) CompressedSHA256() string { return a.Compressed.SHA256 }

// CompressedSize is the size of the compressed file.
func (a Asset) CompressedSize() int64 { return a.Compressed.Size }

func (a Asset) file() baseArtifact {
	return baseArtifact{artifact: artifact{SHA256: a.SHA256, Size: a.Size}, Compressed: a.Compressed}
}

// AssetName is the file name of an asset below assets/<arch>/ without extension.
func AssetName(kind, key string) string { return kind + "-" + key }

// ManifestPath is where a data directory keeps an asset's manifest.
func ManifestPath(dataDir, arch, kind, key string) string {
	return filepath.Join(dataDir, "assets", arch, AssetName(kind, key)+".json")
}

// WorkPath is the verified uncompressed file of an asset in a data directory.
func (a Asset) WorkPath(dataDir string) string {
	switch a.Kind {
	case KindKernel:
		return filepath.Join(dataDir, "kernel", a.SHA256)
	case KindHarnesses:
		return filepath.Join(dataDir, "harnesses", a.SHA256+".ext4")
	default:
		return filepath.Join(dataDir, "base", a.SHA256+".ext4")
	}
}

// CompressedPath is the kept compressed file of an asset, served under /dl/assets/.
func (a Asset) CompressedPath(dataDir string) string { return a.WorkPath(dataDir) + ".zst" }

// ParseAsset decodes and checks an asset manifest. Empty wantKind, wantArch or wantKey accept any.
func ParseAsset(data []byte, wantKind, wantArch, wantKey string) (Asset, error) {
	var a Asset
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&a); err != nil {
		return a, fmt.Errorf("asset manifest: %w", err)
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return a, errors.New("asset manifest has trailing data")
	}
	maxSize := int64(32 << 30)
	switch a.Kind {
	case KindKernel:
		maxSize = 512 << 20
	case KindHarnesses:
		maxSize = 8 << 30
	}
	switch {
	case a.Format != 1:
		return a, fmt.Errorf("asset manifest format %d, want 1", a.Format)
	case (a.Kind != KindKernel && a.Kind != KindBase && a.Kind != KindHarnesses) || wantKind != "" && a.Kind != wantKind:
		return a, fmt.Errorf("asset manifest is a %q, want %q", a.Kind, wantKind)
	case a.Arch != "amd64" && a.Arch != "arm64" || wantArch != "" && a.Arch != wantArch:
		return a, fmt.Errorf("asset manifest is for %q, want %q", a.Arch, wantArch)
	case !validKey(a.Key) || wantKey != "" && a.Key != wantKey:
		return a, fmt.Errorf("asset manifest has key %q, want %q", a.Key, wantKey)
	}
	if err := validateArtifact(artifact{SHA256: a.SHA256, Size: a.Size}, maxSize); err != nil {
		return a, fmt.Errorf("asset manifest file: %w", err)
	}
	if err := validateArtifact(a.Compressed, 2_000_000_000); err != nil {
		return a, fmt.Errorf("asset manifest compressed file: %w", err)
	}
	return a, nil
}

// ReadAsset reads the manifest of an asset kept in dataDir.
func ReadAsset(dataDir, arch, kind, key string) (Asset, []byte, error) {
	p := ManifestPath(dataDir, arch, kind, key)
	fi, err := os.Lstat(p)
	if err != nil {
		return Asset{}, nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > 64<<10 {
		return Asset{}, nil, fmt.Errorf("%s is not a small regular file", p)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Asset{}, nil, err
	}
	a, err := ParseAsset(data, kind, arch, key)
	if err != nil {
		return a, nil, fmt.Errorf("%s: %w", p, err)
	}
	return a, data, nil
}

// AssetUpdate reports a background asset download that finished verifying and is ready for use.
type AssetUpdate struct {
	Kind  string
	Key   string
	Path  string
	Asset Asset
}

type pendingAsset struct {
	arch string
	kind string
	key  string
}

// AssetUpdater downloads, decompresses, and verifies newer target assets asynchronously after
// startup proceeded with already-verified local assets.
type AssetUpdater struct {
	dataDir string
	src     *sources
	d       *downloader
	check   *ImageCheck
	log     *slog.Logger
	pending []pendingAsset
	// retryMin and retryMax bound retry backoff when an upstream source is temporarily unavailable.
	retryMin time.Duration
	retryMax time.Duration
}

// Pending returns the pending "<kind>-<key>" asset identifiers queued for background update.
func (u *AssetUpdater) Pending() []string {
	if u == nil || len(u.pending) == 0 {
		return nil
	}
	out := make([]string, len(u.pending))
	for i, p := range u.pending {
		out[i] = AssetName(p.kind, p.key)
	}
	return out
}

// Run fetches and verifies all pending target assets in the background, calling onReady for each
// asset as soon as it is verified on disk. Transient errors are retried with exponential backoff
// until ctx ends; the live service is never disrupted.
func (u *AssetUpdater) Run(ctx context.Context, onReady func(AssetUpdate)) {
	if u == nil || len(u.pending) == 0 {
		return
	}
	retryMin := u.retryMin
	if retryMin <= 0 {
		retryMin = 30 * time.Second
	}
	retryMax := u.retryMax
	if retryMax <= 0 {
		retryMax = 5 * time.Minute
	}
	for _, p := range u.pending {
		backoff := retryMin
		for {
			if ctx.Err() != nil {
				return
			}
			a, work, _, err := ensureAssetFull(ctx, u.dataDir, p.arch, p.kind, p.key, u.src, u.d, u.check)
			if err == nil {
				u.log.Info("background asset update ready", "kind", p.kind, "key", p.key, "path", work)
				if onReady != nil {
					onReady(AssetUpdate{Kind: p.kind, Key: p.key, Path: work, Asset: a})
				}
				break
			}
			if ctx.Err() != nil {
				return
			}
			u.log.Warn("background asset update failed; will retry", "kind", p.kind, "key", p.key, "retry_in", backoff.String(), "err", err)
			if !sleep(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, retryMax)
		}
	}
}

// ensureAssetOrFallback returns the verified working copy of (arch, kind, key). When allowDeferred
// is true and the target asset is not yet present locally, it looks for the newest verified local
// asset of the same (arch, kind) so startup can proceed immediately while updater fetches the
// target key in the background. Corrupt files for the target key are still refused.
func ensureAssetOrFallback(ctx context.Context, dataDir, arch, kind, key string, allowDeferred bool, src *sources, d *downloader, check *ImageCheck, updater *AssetUpdater) (string, error) {
	if allowDeferred {
		ready, work, err := checkLocalAsset(ctx, dataDir, arch, kind, key, check)
		if err != nil {
			return "", err
		}
		if ready {
			return work, nil
		}
		if fallback, fbAsset, ok := findLocalFallback(ctx, dataDir, arch, kind, key, check); ok {
			updater.pending = append(updater.pending, pendingAsset{arch: arch, kind: kind, key: key})
			updater.log.Info("starting with existing verified local asset; fetching new version in background",
				"kind", kind, "active_key", fbAsset.Key, "target_key", key, "path", fallback)
			return fallback, nil
		}
	}
	_, work, _, err := ensureAssetFull(ctx, dataDir, arch, kind, key, src, d, check)
	return work, err
}

// checkLocalAsset checks if the exact target asset is already locally present and verified.
// Returns (true, workPath, nil) if ready, (false, "", nil) if missing locally, or an error if
// the local manifest or working file is corrupt/unsafe.
func checkLocalAsset(ctx context.Context, dataDir, arch, kind, key string, check *ImageCheck) (bool, string, error) {
	for _, dir := range []string{filepath.Join(dataDir, "assets"), filepath.Join(dataDir, "assets", arch), filepath.Join(dataDir, kind)} {
		if err := secureDir(dir); err != nil {
			return false, "", err
		}
	}
	a, _, err := ReadAsset(dataDir, arch, kind, key)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		return false, "", nil
	default:
		return false, "", fmt.Errorf("%w (remove it to fetch the manifest again)", err)
	}
	work := a.WorkPath(dataDir)
	want, verify := a.file().artifact, verifyFile
	if kind != KindKernel {
		if recorded(work, want) {
			check.add(work, want)
			return true, work, nil
		}
		verify = func(ctx context.Context, path string, want artifact) (bool, error) {
			return verifyAndRecord(ctx, path, want, asIs)
		}
	}
	if fi, err := os.Lstat(work); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm() != 0o644 && ownedByCurrentUser(fi) {
		if err := os.Chmod(work, 0o644); err != nil {
			return false, "", err
		}
	}
	ok, err := verify(ctx, work, want)
	if err != nil {
		return false, "", fmt.Errorf("%s: %w (remove the corrupt file or place the verified one)", work, err)
	}
	return ok, work, nil
}

// findLocalFallback searches dataDir/assets/<arch>/<kind>-*.json (newest first) for an already
// verified local asset of the same kind and architecture.
func findLocalFallback(ctx context.Context, dataDir, arch, kind, skipKey string, check *ImageCheck) (string, Asset, bool) {
	dir := filepath.Join(dataDir, "assets", arch)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", Asset{}, false
	}
	prefix := kind + "-"
	type candidate struct {
		key   string
		mtime time.Time
	}
	var cands []candidate
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		k := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json")
		if !validKey(k) || k == skipKey {
			continue
		}
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		cands = append(cands, candidate{key: k, mtime: fi.ModTime()})
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].mtime.After(cands[j].mtime) })
	for _, c := range cands {
		a, _, err := ReadAsset(dataDir, arch, kind, c.key)
		if err != nil {
			continue
		}
		work := a.WorkPath(dataDir)
		want := a.file().artifact
		if kind != KindKernel && recorded(work, want) {
			check.add(work, want)
			return work, a, true
		}
		if fi, err := os.Lstat(work); err != nil || !fi.Mode().IsRegular() || !ownedByCurrentUser(fi) || fi.Size() != want.Size {
			continue
		}
		if kind != KindKernel {
			if ok, err := verifyAndRecord(ctx, work, want, asIs); err == nil && ok {
				return work, a, true
			}
		} else {
			if ok, err := verifyFile(ctx, work, want); err == nil && ok {
				return work, a, true
			}
		}
	}
	return "", Asset{}, false
}

// ensureAssetFull makes the verified working copy of one asset exist and returns its manifest,
// path, and whether it was newly unpacked/fetched: from what the data directory has, else from a
// source. An image verified before is not hashed again but left to check.
func ensureAssetFull(ctx context.Context, dataDir, arch, kind, key string, src *sources, d *downloader, check *ImageCheck) (Asset, string, bool, error) {
	for _, dir := range []string{filepath.Join(dataDir, "assets"), filepath.Join(dataDir, "assets", arch), filepath.Join(dataDir, kind)} {
		if err := secureDir(dir); err != nil {
			return Asset{}, "", false, err
		}
	}
	a, _, err := ReadAsset(dataDir, arch, kind, key)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		data, from, ferr := src.manifest(ctx, arch, kind, key)
		if ferr != nil {
			return Asset{}, "", false, fmt.Errorf("%s %s is not in %s: %w", kind, key, filepath.Join(dataDir, "assets", arch), ferr)
		}
		if a, err = ParseAsset(data, kind, arch, key); err != nil {
			return Asset{}, "", false, fmt.Errorf("%s: %w", from, err)
		}
		if err := atomicWriteBytes(ctx, ManifestPath(dataDir, arch, kind, key), data); err != nil {
			return Asset{}, "", false, err
		}
	default:
		return Asset{}, "", false, fmt.Errorf("%w (remove it to fetch the manifest again)", err)
	}
	work := a.WorkPath(dataDir)
	sweepBase(filepath.Dir(work), a.SHA256)
	want, verify := a.file().artifact, verifyFile
	if kind != KindKernel { // the kernel is small: every start hashes it
		sweepRecords(filepath.Dir(work))
		if recorded(work, want) {
			check.add(work, want)
			return a, work, false, nil
		}
		verify = func(ctx context.Context, path string, want artifact) (bool, error) {
			return verifyAndRecord(ctx, path, want, asIs)
		}
	}
	// Before verifying, and only if needed: a chmod changes the ctime that a record names and that
	// machines' memory snapshots are checked against.
	if fi, err := os.Lstat(work); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm() != 0o644 && ownedByCurrentUser(fi) {
		if err := os.Chmod(work, 0o644); err != nil {
			return Asset{}, "", false, err
		}
	}
	ok, err := verify(ctx, work, want)
	if err != nil {
		return Asset{}, "", false, fmt.Errorf("%s: %w (remove the corrupt file or place the verified one)", work, err)
	}
	if ok {
		return a, work, false, nil
	}
	if err := d.fetchBase(ctx, work, func() ([]string, error) { return src.files(ctx, arch, kind, key) }, a.file()); err != nil {
		return Asset{}, "", false, err
	}
	if kind != KindKernel {
		check.add(work, want) // reads it back, and leaves the record for the next start
	}
	return a, work, true, nil
}

// atomicWriteBytes replaces path with data (an asset manifest), never leaving a partial file.
func atomicWriteBytes(ctx context.Context, path string, data []byte) error {
	return atomicWrite(ctx, path, bytes.NewReader(data), digestOf(data), 0o644)
}

func digestOf(b []byte) artifact {
	h := sha256.Sum256(b)
	return artifact{SHA256: hex.EncodeToString(h[:]), Size: int64(len(b))}
}

// sources resolves the asset sources, asking the controller at most once.
type sources struct {
	opts   Options
	client *http.Client
	list   []assetSource
	err    error
	done   bool
}

func (s *sources) resolve(ctx context.Context) ([]assetSource, error) {
	if !s.done {
		s.list, s.err = s.opts.resolveSources(ctx)
		s.done = true
	}
	return s.list, s.err
}

// files lists the URLs of an asset's compressed file, best source first.
func (s *sources) files(ctx context.Context, arch, kind, key string) ([]string, error) {
	list, err := s.resolve(ctx)
	if err != nil {
		return nil, err
	}
	urls := make([]string, len(list))
	for i, src := range list {
		urls[i] = src.fileURL(arch, kind, key)
	}
	return urls, nil
}

// manifest fetches an asset's manifest from the first source that has it.
func (s *sources) manifest(ctx context.Context, arch, kind, key string) ([]byte, string, error) {
	list, err := s.resolve(ctx)
	if err != nil {
		return nil, "", err
	}
	var errs []error
	for _, src := range list {
		u := src.manifestURL(arch, kind, key)
		data, err := s.get(ctx, u)
		if err == nil {
			log(s.opts.Log).Info("fetched asset manifest", "url", u)
			return data, u, nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", u, err))
	}
	return nil, "", errors.Join(errs...)
}

func (s *sources) get(ctx context.Context, u string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 64<<10 {
		return nil, errors.New("asset manifest larger than 64 KiB")
	}
	return data, nil
}
