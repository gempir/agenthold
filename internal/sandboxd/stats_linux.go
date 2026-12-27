//go:build linux

package sandboxd

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// cgroupNonServiceStats computes total non-service, non-sandboxd CPU ticks
// (in USER_HZ = 100 Hz) and process count directly from cgroup v2 files
// instead of reading /proc/<pid>/stat and /proc/<pid>/cgroup for every PID.
func cgroupNonServiceStats() (ticks uint64, procs int, ok bool) {
	rootUsec, err := readCgroupCPUUsec(filepath.Join(cgroupRoot, "cpu.stat"))
	if err != nil {
		return 0, 0, false
	}
	var svcUsec uint64
	if entries, err := os.ReadDir(cgroupRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), serviceCgroupPrefix) {
				if u, err := readCgroupCPUUsec(filepath.Join(cgroupRoot, e.Name(), "cpu.stat")); err == nil {
					svcUsec += u
				}
			}
		}
	}
	var nonSvcUsec uint64
	if rootUsec > svcUsec {
		nonSvcUsec = rootUsec - svcUsec
	}
	// Convert microseconds to USER_HZ (100 ticks/sec = 10,000 usec/tick).
	ticks = nonSvcUsec / 10_000
	if selfTicks, ok := procCPUTicks("/proc/self/stat"); ok && ticks > selfTicks {
		ticks -= selfTicks
	}
	if b, err := os.ReadFile(filepath.Join(cgroupRoot, "pids.current")); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
			procs = n - 1 // exclude sandboxd itself
		}
	}
	return ticks, procs, true
}

func readCgroupCPUUsec(path string) (uint64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for line := range strings.SplitSeq(string(b), "\n") {
		if val, ok := strings.CutPrefix(line, "usage_usec "); ok {
			return strconv.ParseUint(strings.TrimSpace(val), 10, 64)
		}
	}
	return 0, os.ErrNotExist
}
