package upgrade

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const keepReleases = 3

var (
	sha64Re        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	ext4AssetRe    = regexp.MustCompile(`^([0-9a-f]{64})\.ext4(\.zst)?$`)
	kernelAssetRe  = regexp.MustCompile(`^([0-9a-f]{64})(\.zst)?$`)
	releaseDirName = regexp.MustCompile(`^([0-9a-f]{40}|v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?)$`)
)

// pruneAfterUpgrade reclaims old release directories and unreferenced guest assets after a
// verified switch. Any ambiguity in reading agent state.json files skips asset pruning so an
// in-use base or harnesses layer is never deleted.
func pruneAfterUpgrade(root, dataDir, arch, newReleaseDir, prevReleaseDir string, logger *slog.Logger) (int64, error) {
	var freed int64

	// 1. Prune release directories under <root>/releases (keep newest keepReleases + new + prev).
	releasesDir := filepath.Join(root, "releases")
	if entries, err := os.ReadDir(releasesDir); err == nil {
		type relEntry struct {
			path  string
			mtime time.Time
		}
		var rels []relEntry
		for _, e := range entries {
			if !e.IsDir() || e.Type()&os.ModeSymlink != 0 || !releaseDirName.MatchString(e.Name()) {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			rels = append(rels, relEntry{path: filepath.Join(releasesDir, e.Name()), mtime: fi.ModTime()})
		}
		sort.Slice(rels, func(i, j int) bool { return rels[i].mtime.After(rels[j].mtime) })
		for i, r := range rels {
			if i < keepReleases || r.path == newReleaseDir || r.path == prevReleaseDir {
				continue
			}
			sz := dirSize(r.path)
			if err := os.RemoveAll(r.path); err == nil {
				freed += sz
				logger.Info("pruned old release", "path", r.path, "bytes", sz)
			}
		}
	}

	// 2. Collect referenced base/harnesses SHAs from all agent state.json files.
	agentBases, agentLayers, err := scanAgentStates(dataDir)
	if err != nil {
		logger.Warn("skipping guest asset prune: cannot read all agent states", "err", err)
		return freed, nil
	}

	keepBases := map[string]bool{}
	keepHarnesses := map[string]bool{}
	keepKernels := map[string]bool{}
	for sha := range agentBases {
		keepBases[sha] = true
	}
	for sha := range agentLayers {
		keepHarnesses[sha] = true
	}

	recordKeep := func(dir string) bool {
		if dir == "" {
			return true
		}
		bSHA, ok := readAssetSHA(filepath.Join(dir, "base.json"))
		if !ok {
			return false
		}
		keepBases[bSHA] = true
		if kSHA, ok := readAssetSHA(filepath.Join(dir, "kernel.json")); ok {
			keepKernels[kSHA] = true
		}
		if hSHA, ok := readAssetSHA(filepath.Join(dir, "harnesses.json")); ok {
			keepHarnesses[hSHA] = true
		}
		return true
	}
	if !recordKeep(newReleaseDir) || !recordKeep(prevReleaseDir) {
		return freed, nil
	}

	freed += pruneAssetDir(filepath.Join(dataDir, "base"), ext4AssetRe, keepBases, logger)
	freed += pruneAssetDir(filepath.Join(dataDir, "harnesses"), ext4AssetRe, keepHarnesses, logger)
	if len(keepKernels) > 0 {
		freed += pruneAssetDir(filepath.Join(dataDir, "kernel"), kernelAssetRe, keepKernels, logger)
	}
	freed += pruneOrphanManifests(dataDir, arch, logger)
	return freed, nil
}

func scanAgentStates(dataDir string) (bases, layers map[string]bool, err error) {
	bases = map[string]bool{}
	layers = map[string]bool{}
	agentsDir := filepath.Join(dataDir, "agents")
	if _, statErr := os.Stat(agentsDir); os.IsNotExist(statErr) {
		return bases, layers, nil
	}
	err = filepath.WalkDir(agentsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || d.Name() != "state.json" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var st struct {
			BaseImagePath string `json:"baseImagePath"`
			Layers        []struct {
				Path string `json:"path"`
			} `json:"layers"`
		}
		if err := json.Unmarshal(data, &st); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if m := ext4AssetRe.FindStringSubmatch(filepath.Base(st.BaseImagePath)); m != nil {
			bases[m[1]] = true
		}
		for _, l := range st.Layers {
			if m := ext4AssetRe.FindStringSubmatch(filepath.Base(l.Path)); m != nil {
				layers[m[1]] = true
			}
		}
		return nil
	})
	return bases, layers, err
}

func readAssetSHA(manifestPath string) (string, bool) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return "", false
	}
	var m struct {
		SHA256 string `json:"sha256"`
	}
	if err := json.Unmarshal(data, &m); err != nil || !sha64Re.MatchString(m.SHA256) {
		return "", false
	}
	return m.SHA256, true
}

func pruneAssetDir(dir string, nameRe *regexp.Regexp, keep map[string]bool, logger *slog.Logger) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var freed int64
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		m := nameRe.FindStringSubmatch(e.Name())
		if m == nil || keep[m[1]] {
			continue
		}
		p := filepath.Join(dir, e.Name())
		var sz int64
		if fi, err := e.Info(); err == nil {
			sz = fi.Size()
		}
		if err := os.Remove(p); err == nil {
			freed += sz
			logger.Info("pruned unused guest asset", "path", p, "bytes", sz)
			// Remove companion .verified record if present.
			_ = os.Remove(filepath.Join(dir, "."+e.Name()+".verified"))
		}
	}
	return freed
}

func pruneOrphanManifests(dataDir, arch string, logger *slog.Logger) int64 {
	dir := filepath.Join(dataDir, "assets", arch)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var freed int64
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var m struct {
			Kind   string `json:"kind"`
			SHA256 string `json:"sha256"`
		}
		if err := json.Unmarshal(data, &m); err != nil || !sha64Re.MatchString(m.SHA256) {
			continue
		}
		var work string
		switch m.Kind {
		case "kernel":
			work = filepath.Join(dataDir, "kernel", m.SHA256)
		case "base":
			work = filepath.Join(dataDir, "base", m.SHA256+".ext4")
		case "harnesses":
			work = filepath.Join(dataDir, "harnesses", m.SHA256+".ext4")
		default:
			continue
		}
		if _, err := os.Stat(work); os.IsNotExist(err) {
			if err := os.Remove(p); err == nil {
				freed += int64(len(data))
				logger.Info("pruned orphan asset manifest", "path", p)
			}
		}
	}
	return freed
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			total += fi.Size()
		}
		return nil
	})
	return total
}
