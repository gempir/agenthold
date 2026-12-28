// Package runtimeassets prepares what a release binary needs to run machines: the Firecracker and
// jailer it embeds, and the guest kernel and base image, which are not embedded. Those two are
// built natively on a host of each architecture and published by an operator-run asset source
// (a controller's /dl/assets/); the binary names them by the hash of their build inputs (their
// key) and finds them in its data directory or fetches them (see asset.go).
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
	"runtime"
	"strings"
)

// Paths is a release's extracted runtime. Unbundled development builds return Bundled=false and
// empty paths, so callers keep their explicitly configured development artifacts.
type Paths struct {
	Bundled     bool
	Version     string
	Firecracker string
	Jailer      string
	Kernel      string
	// Sandboxd is the running executable: the agenthold binary is also every guest's sandboxd.
	Sandboxd       string
	BaseImage      string
	HarnessesImage string
	// Check verifies the images again that this start took as verified from their records.
	Check *ImageCheck
	// Updater downloads and verifies newer target assets asynchronously when AllowDeferred
	// let startup proceed with already-verified local assets.
	Updater *AssetUpdater
}

type artifact struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// baseArtifact is a file kept compressed next to its uncompressed working copy.
type baseArtifact struct {
	artifact
	Compressed artifact `json:"compressed"`
}

// manifest is the runtime manifest a release binary embeds (format 2): the files it carries and
// the keys of the kernel and base image it runs with.
type manifest struct {
	Format    int                 `json:"format"`
	Version   string              `json:"version"`
	Arch      string              `json:"arch"`
	Files     map[string]artifact `json:"files"`
	Kernel    assetRef            `json:"kernel"`
	Base      assetRef            `json:"base"`
	Harnesses *assetRef           `json:"harnesses,omitempty"`
}

type assetRef struct {
	Key string `json:"key"`
}

var prepareGate = make(chan struct{}, 1)

// bundledNames are the files a release binary embeds besides itself. There is no separate
// sandboxd: the binary is its own (see cmd/agenthold/sandboxd.go).
var bundledNames = []string{"firecracker", "jailer"}

// executable is the running binary, symlinks resolved (a test may replace it).
var executable = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

// Options say where a missing kernel or base image may be fetched from. Both are verified against
// the asset manifest the same source publishes, so the source must be one the operator trusts (a
// controller, GitHub Releases, or a host of their own).
type Options struct {
	// AssetsURL is sandbox.firecracker.assets_url: the /dl/ root of an asset source, ending in
	// "/" (https://agents.example.com/dl/). It wins over the controller and GitHub Releases.
	AssetsURL string
	// Controller is the controller an edge node joined. Its /dl/ is used when AssetsURL is empty
	// or unavailable.
	Controller Controller
	// GitHubReleasesURL is the GitHub Releases download base URL (for example
	// https://github.com/gempir/agenthold/releases/download) used as a fallback source for
	// `asset-<kind>-<key>` releases. Empty, "off", or "none" disables GitHub Releases fallback.
	GitHubReleasesURL string
	// AllowDeferred lets Prepare start immediately using an already-verified local asset of the
	// same (arch, kind) when the binary's target key is not yet on disk, queuing the download
	// in Paths.Updater so upgrades incur no asset-download downtime.
	AllowDeferred bool
	// HTTPClient overrides http.DefaultClient when set.
	HTTPClient *http.Client
	// Log reports download progress. Default slog.Default().
	Log *slog.Logger
}

// Controller is what an edge node learned about its controller when it joined.
type Controller struct {
	// DownloadURL is the controller's /dl/ root, for example https://agents.example.com/dl/.
	DownloadURL string
	// Version is the agenthold version the controller runs (for messages only: assets are named
	// by key, so a node and its controller need not run the same release to share them).
	Version string
	// Live says both values were just reported by the controller; otherwise they were read from
	// the node's state file and may be stale.
	Live bool
	// Refresh, if set, asks the controller again. It is called only when a download is needed, so
	// a node that already has its assets never needs the controller at start.
	Refresh func(context.Context) (Controller, error)
}

// Prepare extracts the bundled runtime into dataDir/runtime/<release>/ and makes sure the release's
// kernel (dataDir/kernel/<sha256>) and base image (dataDir/base/<sha256>.ext4) are there and verified
// against their asset manifests (dataDir/assets/<arch>/<kind>-<key>.json). Missing ones are fetched
// (see Options and asset.go), kept compressed next to the working copy so this installation can serve
// them to others, decompressed and checked again before an atomic rename. Verified assets in place
// need no network access. The data directories must be owned by the current user (root in
// production), with no group/other write permission. Existing corrupt files are refused.
func Prepare(ctx context.Context, dataDir string, opts Options) (Paths, error) {
	assets := bundledFiles()
	if assets == nil {
		return Paths{}, nil
	}
	select {
	case prepareGate <- struct{}{}:
		defer func() { <-prepareGate }()
	case <-ctx.Done():
		return Paths{}, ctx.Err()
	}
	client := opts.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	return prepare(ctx, dataDir, assets, client, opts)
}

// AssetKeys identifies the content-addressed guest assets a release requires.
type AssetKeys struct {
	Kernel    string
	Base      string
	Harnesses string
}

// StagedAssets holds the verified manifests and working paths prepared by Stage.
type StagedAssets struct {
	Kernel        Asset
	KernelPath    string
	Base          Asset
	BasePath      string
	Harnesses     *Asset
	HarnessesPath string
}

// Stage ensures the guest assets named by keys exist, are decompressed, and are verified in
// dataDir without restarting any running service. Already-verified images with valid records are
// reused immediately without re-hashing; newly unpacked images record their verification once
// settled so the next restart skips full hashing.
func Stage(ctx context.Context, dataDir, arch string, keys AssetKeys, opts Options) (StagedAssets, error) {
	if err := ctx.Err(); err != nil {
		return StagedAssets{}, err
	}
	if dataDir == "" {
		return StagedAssets{}, errors.New("runtime assets: data directory is required")
	}
	if arch != "amd64" && arch != "arm64" {
		return StagedAssets{}, fmt.Errorf("runtime assets: unsupported architecture %q", arch)
	}
	if !validKey(keys.Kernel) || !validKey(keys.Base) || (keys.Harnesses != "" && !validKey(keys.Harnesses)) {
		return StagedAssets{}, errors.New("runtime assets: asset keys must be 32 lowercase hex digits")
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return StagedAssets{}, err
	}
	if err := secureDir(abs); err != nil {
		return StagedAssets{}, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return StagedAssets{}, err
	}
	client := opts.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	src := &sources{opts: opts, client: client}
	d := newDownloader(client, opts.Log)
	check := &ImageCheck{log: log(opts.Log), delay: checkDelay, bad: map[string]error{}}

	var out StagedAssets
	var newlyUnpacked []checkedImage

	kAsset, kPath, _, err := ensureAssetFull(ctx, abs, arch, KindKernel, keys.Kernel, src, d, check)
	if err != nil {
		return StagedAssets{}, fmt.Errorf("guest kernel: %w", err)
	}
	out.Kernel, out.KernelPath = kAsset, kPath

	bAsset, bPath, bNew, err := ensureAssetFull(ctx, abs, arch, KindBase, keys.Base, src, d, check)
	if err != nil {
		return StagedAssets{}, fmt.Errorf("base image: %w", err)
	}
	out.Base, out.BasePath = bAsset, bPath
	if bNew {
		newlyUnpacked = append(newlyUnpacked, checkedImage{path: bPath, want: bAsset.file().artifact})
	}

	if keys.Harnesses != "" {
		hAsset, hPath, hNew, err := ensureAssetFull(ctx, abs, arch, KindHarnesses, keys.Harnesses, src, d, check)
		if err != nil {
			return StagedAssets{}, fmt.Errorf("harnesses image: %w", err)
		}
		out.Harnesses, out.HarnessesPath = &hAsset, hPath
		if hNew {
			newlyUnpacked = append(newlyUnpacked, checkedImage{path: hPath, want: hAsset.file().artifact})
		}
	}

	// Newly unpacked images were already SHA-256 verified while streaming into place. Waiting
	// recordSettle while the old service keeps serving lets us write .verified now so the
	// subsequent restart opens the image without blocking to re-hash gigabytes.
	if len(newlyUnpacked) > 0 {
		recordUnpacked(ctx, newlyUnpacked)
	}
	return out, nil
}

// ParseRuntimeManifest extracts the asset keys from a release's runtime-linux-<arch>.manifest.json.
func ParseRuntimeManifest(data []byte, wantVersion, wantArch string) (AssetKeys, error) {
	var m manifest
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return AssetKeys{}, fmt.Errorf("runtime manifest: %w", err)
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return AssetKeys{}, errors.New("runtime manifest has trailing data")
	}
	if m.Format != 2 || !safeVersion(m.Version) || (wantVersion != "" && m.Version != wantVersion) || (wantArch != "" && m.Arch != wantArch) {
		return AssetKeys{}, fmt.Errorf("runtime manifest has unexpected format, version %q or arch %q", m.Version, m.Arch)
	}
	if !validKey(m.Kernel.Key) || !validKey(m.Base.Key) || (m.Harnesses != nil && !validKey(m.Harnesses.Key)) {
		return AssetKeys{}, errors.New("runtime manifest: asset keys must be 32 lowercase hex digits")
	}
	keys := AssetKeys{Kernel: m.Kernel.Key, Base: m.Base.Key}
	if m.Harnesses != nil {
		keys.Harnesses = m.Harnesses.Key
	}
	return keys, nil
}

func prepare(ctx context.Context, dataDir string, assets fs.FS, client *http.Client, opts Options) (Paths, error) {
	var paths Paths
	if err := ctx.Err(); err != nil {
		return paths, err
	}
	m, err := readManifest(assets)
	if err != nil {
		return paths, err
	}
	if dataDir == "" {
		return paths, errors.New("runtime assets: data directory is required")
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return paths, err
	}
	if err := secureDir(abs); err != nil {
		return paths, err
	}
	// Resolve trusted parent aliases (for example macOS /tmp) once, then reject symlinks in our
	// own directory tree. These directories are never writable by another user.
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return paths, err
	}
	runtimeDir := filepath.Join(abs, "runtime")
	versionDir := filepath.Join(runtimeDir, m.Version)
	for _, dir := range []string{runtimeDir, versionDir} {
		if err := secureDir(dir); err != nil {
			return paths, err
		}
	}
	extractNames := append([]string(nil), bundledNames...)
	if _, hasSandboxd := m.Files["sandboxd"]; hasSandboxd {
		extractNames = append(extractNames, "sandboxd")
	}
	for _, name := range extractNames {
		path := filepath.Join(versionDir, name)
		want := m.Files[name]
		ok, err := verifyFile(ctx, path, want)
		if err != nil && !errors.Is(err, errChecksum) {
			return paths, err
		}
		if !ok {
			f, err := assets.Open(name)
			if err != nil {
				return paths, fmt.Errorf("embedded %s: %w", name, err)
			}
			err = atomicWrite(ctx, path, f, want, 0o755)
			_ = f.Close()
			if err != nil {
				return paths, fmt.Errorf("extract %s: %w", name, err)
			}
		} else if err := os.Chmod(path, 0o755); err != nil {
			return paths, err
		}
	}
	src := &sources{opts: opts, client: client}
	d := newDownloader(client, opts.Log)
	check := &ImageCheck{log: log(opts.Log), delay: checkDelay, bad: map[string]error{}}
	updater := &AssetUpdater{dataDir: abs, src: src, d: d, check: check, log: log(opts.Log)}
	kernel, err := ensureAssetOrFallback(ctx, abs, m.Arch, KindKernel, m.Kernel.Key, opts.AllowDeferred, src, d, check, updater)
	if err != nil {
		return paths, fmt.Errorf("guest kernel: %w", err)
	}
	base, err := ensureAssetOrFallback(ctx, abs, m.Arch, KindBase, m.Base.Key, opts.AllowDeferred, src, d, check, updater)
	if err != nil {
		return paths, fmt.Errorf("base image: %w", err)
	}
	var harnesses string
	if m.Harnesses != nil && m.Harnesses.Key != "" {
		harnesses, err = ensureAssetOrFallback(ctx, abs, m.Arch, KindHarnesses, m.Harnesses.Key, opts.AllowDeferred, src, d, check, updater)
		if err != nil {
			return paths, fmt.Errorf("harnesses image: %w", err)
		}
	}
	sandboxdPath := filepath.Join(versionDir, "sandboxd")
	if _, hasSandboxd := m.Files["sandboxd"]; !hasSandboxd {
		self, err := executable()
		if err != nil {
			return paths, fmt.Errorf("sandboxd (this executable): %w", err)
		}
		sandboxdPath = self
	}
	var pendingUpdater *AssetUpdater
	if len(updater.pending) > 0 {
		pendingUpdater = updater
	}
	return Paths{
		Bundled: true, Version: m.Version,
		Firecracker: filepath.Join(versionDir, "firecracker"), Jailer: filepath.Join(versionDir, "jailer"),
		Kernel: kernel, Sandboxd: sandboxdPath, BaseImage: base, HarnessesImage: harnesses, Check: check, Updater: pendingUpdater,
	}, nil
}

func readManifest(assets fs.FS) (manifest, error) {
	var m manifest
	f, err := assets.Open("manifest.json")
	if err != nil {
		return m, fmt.Errorf("runtime manifest: %w", err)
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, fmt.Errorf("runtime manifest: %w", err)
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return m, errors.New("runtime manifest has trailing data")
	}
	allowedExtra := 0
	if _, ok := m.Files["sandboxd"]; ok {
		allowedExtra = 1
	}
	if m.Format != 2 || m.Arch != runtime.GOARCH || !safeVersion(m.Version) || len(m.Files) != len(bundledNames)+allowedExtra {
		return m, errors.New("runtime manifest has invalid format, architecture, release or file list")
	}
	for _, name := range bundledNames {
		if err := validateArtifact(m.Files[name], 256<<20); err != nil {
			return m, fmt.Errorf("runtime manifest %s: %w", name, err)
		}
	}
	if sb, ok := m.Files["sandboxd"]; ok {
		if err := validateArtifact(sb, 256<<20); err != nil {
			return m, fmt.Errorf("runtime manifest sandboxd: %w", err)
		}
	}
	if !validKey(m.Kernel.Key) || !validKey(m.Base.Key) || (m.Harnesses != nil && !validKey(m.Harnesses.Key)) {
		return m, errors.New("runtime manifest: asset keys must be 32 lowercase hex digits")
	}
	return m, nil
}

// validKey accepts an asset key: the first 32 hex digits of the sha256 of the asset's build inputs
// (scripts/guest/kernel-key.sh, scripts/guest/base-key.sh).
func validKey(k string) bool {
	if len(k) != 32 || strings.ToLower(k) != k {
		return false
	}
	_, err := hex.DecodeString(k)
	return err == nil
}

func validateArtifact(a artifact, maxSize int64) error {
	h, err := hex.DecodeString(a.SHA256)
	if err != nil || len(h) != sha256.Size || strings.ToLower(a.SHA256) != a.SHA256 || a.Size <= 0 || a.Size > maxSize {
		return errors.New("invalid sha256 or size")
	}
	return nil
}

func safeVersion(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 128 {
		return false
	}
	for _, c := range s {
		allowed := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_'
		if !allowed {
			return false
		}
	}
	return true
}

func secureDir(path string) error {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&0o022 != 0 || !ownedByCurrentUser(fi) {
		return fmt.Errorf("runtime directory %s must be a real directory owned by uid %d without group/other write permission", path, os.Geteuid())
	}
	return nil
}

var errChecksum = errors.New("size or sha256 mismatch")

func verifyFile(ctx context.Context, path string, want artifact) (bool, error) {
	return verifyReader(ctx, path, want, asIs)
}

func asIs(r io.Reader) io.Reader { return r }

// verifyReader is verifyFile reading the content through wrap.
func verifyReader(ctx context.Context, path string, want artifact, wrap func(io.Reader) io.Reader) (bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() || !ownedByCurrentUser(fi) {
		return false, fmt.Errorf("%s must be a regular file owned by uid %d", path, os.Geteuid())
	}
	if fi.Size() != want.Size {
		return false, errChecksum
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, wrap(contextReader{ctx, f})); err != nil {
		return false, err
	}
	if hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return false, errChecksum
	}
	return true, nil
}

func atomicWrite(ctx context.Context, path string, r io.Reader, want artifact, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".agenthold-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(contextReader{ctx, r}, want.Size+1))
	if err != nil {
		return err
	}
	if n != want.Size || hex.EncodeToString(h.Sum(nil)) != want.SHA256 {
		return errChecksum
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// PinBase copies an explicitly configured development image into the immutable content-addressed
// base store. Rebuilding sourcePath afterwards cannot change an existing agent's lower layer.
func PinBase(ctx context.Context, dataDir, sourcePath string) (string, error) {
	return pinImage(ctx, dataDir, "base", sourcePath)
}

// PinHarnesses copies an explicitly configured development harnesses layer image into the
// immutable content-addressed harnesses store.
func PinHarnesses(ctx context.Context, dataDir, sourcePath string) (string, error) {
	return pinImage(ctx, dataDir, "harnesses", sourcePath)
}

func pinImage(ctx context.Context, dataDir, subdir, sourcePath string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if dataDir == "" || sourcePath == "" {
		return "", errors.New("pin image: data directory and source image are required")
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", err
	}
	if err := secureDir(abs); err != nil {
		return "", err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	baseDir := filepath.Join(abs, subdir)
	if err := secureDir(baseDir); err != nil {
		return "", err
	}
	f, err := os.Open(sourcePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > 32<<30 {
		return "", errors.New("pin base: source must be a regular image between 1 byte and 32 GiB")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(contextReader{ctx, f}, fi.Size()+1))
	if err != nil {
		return "", err
	}
	if n != fi.Size() {
		return "", errors.New("pin base: source size changed while hashing")
	}
	want := artifact{Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}
	path := filepath.Join(baseDir, want.SHA256+".ext4")
	ok, err := verifyFile(ctx, path, want)
	if err != nil {
		return "", fmt.Errorf("pinned base %s: %w", path, err)
	}
	if ok {
		if err := os.Chmod(path, 0o644); err != nil {
			return "", err
		}
		return path, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if err := atomicWrite(ctx, path, f, want, 0o644); err != nil {
		return "", fmt.Errorf("pin base: %w", err)
	}
	return path, nil
}
