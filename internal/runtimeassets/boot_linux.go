package runtimeassets

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// bootID identifies the running boot of this host (a test may replace it).
var bootID = func() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	id := strings.TrimSpace(string(b))
	if err == nil && id == "" {
		err = errors.New("empty boot id")
	}
	return id, err
}

// lowerThreadPriority gives the calling thread the lowest CPU priority and the lowest I/O priority
// of the normal class. Not the idle class: booting machines read the same files, and would wait
// for a page whose idle read other disk traffic holds up for seconds.
func lowerThreadPriority() {
	const whoProcess, classBestEffort, classShift, lowest = 1, 2, 13, 7
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, whoProcess, 0, classBestEffort<<classShift|lowest)
	_ = unix.Setpriority(unix.PRIO_PROCESS, 0, 19)
}
