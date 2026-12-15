//go:build linux

package sandboxd

import (
	"os"

	"golang.org/x/sys/unix"

	"github.com/gempir/agenthold/internal/tunnel"
)

// addUsage fills the machine-wide usage fields of st.
func addUsage(st *tunnel.Stats, home string) {
	if f, err := os.Open("/proc/stat"); err == nil {
		st.CPUBusyTicks, st.CPUTotalTicks, _ = parseCPUStat(f)
		_ = f.Close()
	}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		if total, avail, ok := parseMeminfo(f); ok && avail <= total {
			st.MemTotalBytes, st.MemUsedBytes = total, total-avail
		}
		_ = f.Close()
	}
	st.HomeTotalBytes, st.HomeUsedBytes = fsUsage(home)
	st.RootTotalBytes, st.RootUsedBytes = fsUsage("/")
}

func fsUsage(path string) (total, used uint64) {
	var fs unix.Statfs_t
	if unix.Statfs(path, &fs) != nil || fs.Bsize <= 0 {
		return 0, 0
	}
	unit := uint64(fs.Bsize)
	total = fs.Blocks * unit
	free := fs.Bfree * unit
	if free > total {
		return 0, 0
	}
	return total, total - free
}

// fsFullness reports how full path's filesystem is (0..1) from an unprivileged
// user's perspective, taking the higher of non-root block usage (Bavail) and
// inode usage (Ffree). Returns 0 when the filesystem cannot be inspected.
func fsFullness(path string) float64 {
	var fs unix.Statfs_t
	if unix.Statfs(path, &fs) != nil || fs.Bsize <= 0 {
		return 0
	}
	var full float64
	if fs.Blocks > 0 {
		avail := fs.Bavail
		if avail > fs.Blocks {
			avail = fs.Blocks
		}
		if r := float64(fs.Blocks-avail) / float64(fs.Blocks); r > full {
			full = r
		}
	}
	if fs.Files > 0 && fs.Ffree <= fs.Files {
		if r := float64(fs.Files-fs.Ffree) / float64(fs.Files); r > full {
			full = r
		}
	}
	return full
}
