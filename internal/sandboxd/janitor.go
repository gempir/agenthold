package sandboxd

import (
	"context"
	"os"
	"path/filepath"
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
// regenerate first. Left out on purpose: the Go module cache (read-only
// files, and builds need the network to refill it), pnpm's store (hardlinked
// into node_modules, so deleting it frees nothing) and browser installs
// (nothing downloads them again on its own).
var janitorCaches = []string{
	".cache/go-build",
	".cache/golangci-lint",
	".bun/install/cache",
	".npm/_cacache",
	".cache/yarn",
	".cache/pip",
	".cache/uv",
	".cargo/registry/cache",
}

// diskUsage reports a filesystem's size and used bytes (0, 0: unknown).
type diskUsage func(path string) (total, used uint64)

// runJanitor checks the home every janitorEvery until ctx ends.
func (d *Daemon) runJanitor(ctx context.Context) {
	t := time.NewTicker(janitorEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if freed := tidyHome(d.acct.home, fsUsage); len(freed) > 0 {
			total, used := fsUsage(d.acct.home)
			d.log.Info("home was nearly full: deleted caches", "caches", freed, "usedBytes", used, "totalBytes", total)
		}
	}
}

// tidyHome deletes caches under home while it is fuller than janitorHigh,
// until it is below janitorLow, and returns the caches it deleted.
func tidyHome(home string, usage diskUsage) []string {
	full := func() float64 {
		total, used := usage(home)
		if total == 0 {
			return 0
		}
		return float64(used) / float64(total)
	}
	if full() < janitorHigh {
		return nil
	}
	var freed []string
	for _, rel := range janitorCaches {
		dir := filepath.Join(home, rel)
		// Only real directories: a symlink may point anywhere.
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			continue
		}
		freed = append(freed, rel)
		if full() < janitorLow {
			break
		}
	}
	return freed
}
