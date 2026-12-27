package sandboxd

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The janitor keeps the home volume from filling up with caches. Build and
// package caches grow without bound while agents work (every worktree of a
// Go project fills the build cache anew, every install adds to the package
// caches), and a full home breaks git and the harnesses in confusing ways.
//
// Caches are safe to delete: the tools rebuild or download what they need.
// So when the home is fuller than janitorHigh, the janitor deletes the caches
// below, in order, until it is below janitorLow. It never touches anything
// else: work that cannot be regenerated is the user's call.
const (
	janitorEvery = 5 * time.Minute
	janitorHigh  = 0.85
	janitorLow   = 0.70
)

// janitorCaches are cache directories relative to the home, cheapest to
// regenerate first. The Go module download zips and full Go module cache are
// kept last so they are only evicted if clearing the cheaper build/package
// caches was not enough to bring the home below janitorLow. Left out on
// purpose: pnpm's store (hard-linked into node_modules, so deleting it frees
// little on its own) and browser installs (nothing downloads them again on
// its own).
var janitorCaches = []string{
	".cache/go-build",
	".cache/golangci-lint",
	".bun/install/cache",
	".npm/_cacache",
	".cache/yarn",
	".cache/pip",
	".cache/uv",
	".cargo/registry/cache",
	"go/pkg/mod/cache/download",
	"go/pkg/mod",
}

// diskFullness reports a filesystem's fullness as a fraction in [0, 1]
// (0 when unknown).
type diskFullness func(path string) float64

// runJanitor checks the home on startup and then every janitorEvery until ctx
// ends. Checking immediately handles agents that boot or wake with an already
// full home before the first turn runs.
func (d *Daemon) runJanitor(ctx context.Context) {
	sweep := func() {
		if freed := tidyHome(d.acct.home, fsFullness); len(freed) > 0 {
			trimFS(d.acct.home)
			total, used := fsUsage(d.acct.home)
			d.log.Info("home was nearly full: deleted caches", "caches", freed, "usedBytes", used, "totalBytes", total)
		}
	}
	sweep()
	t := time.NewTicker(janitorEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		sweep()
	}
}

// tidyHome deletes caches under home while it is fuller than janitorHigh,
// until it is below janitorLow, and returns the caches it deleted.
func tidyHome(home string, fullness diskFullness) []string {
	if fullness(home) < janitorHigh {
		return nil
	}
	var freed []string
	for _, rel := range janitorCaches {
		dir, ok := isRealSubdir(home, rel)
		if !ok {
			continue
		}
		if err := removeCacheDir(dir); err != nil {
			continue
		}
		freed = append(freed, rel)
		if fullness(home) < janitorLow {
			break
		}
	}
	return freed
}

// isRealSubdir resolves rel under home and verifies every path component
// between home and the target is a real directory (never a symlink).
func isRealSubdir(home, rel string) (string, bool) {
	cur := home
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil || !fi.IsDir() {
			return "", false
		}
	}
	return cur, true
}

// removeCacheDir removes a real directory tree. Read-only directories inside
// it (such as Go's 0555 module cache entries) are made owner-writable first
// so RemoveAll can unlink their contents.
func removeCacheDir(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}
