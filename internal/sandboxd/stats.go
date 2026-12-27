package sandboxd

import (
	"bytes"
	"os"
	"strconv"
	"strings"

	"github.com/gempir/agenthold/internal/tunnel"
)

// stats sums the CPU time of every process in the sandbox except sandboxd
// and supervised services. The server compares successive readings to tell
// idle sandboxes from busy ones (a long build keeps an agent awake; a
// service alone does not). It also reports the machine's live usage (see
// tunnel.Stats) for the admin overview; home is the persistent home volume.
func stats(home string) tunnel.Stats {
	var st tunnel.Stats
	addUsage(&st, home)
	if ticks, procs, ok := cgroupNonServiceStats(); ok {
		st.CPUTicks = ticks
		st.Processes = procs
		return st
	}
	self := os.Getpid()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return st
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self || inServiceCgroup(e.Name()) {
			continue
		}
		if t, ok := procCPUTicks("/proc/" + e.Name() + "/stat"); ok {
			st.CPUTicks += t
			st.Processes++
		}
	}
	return st
}

func procCPUTicks(path string) (uint64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	// Fields after the command (which may contain spaces) start after ')'.
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(string(b[i+1:]))
	// f[0] is state (field 3); utime and stime are fields 14 and 15.
	if len(f) < 13 {
		return 0, false
	}
	ut, _ := strconv.ParseUint(f[11], 10, 64)
	stt, _ := strconv.ParseUint(f[12], 10, 64)
	return ut + stt, true
}

// inServiceCgroup reports whether the process runs in a service's cgroup.
func inServiceCgroup(pid string) bool {
	b, err := os.ReadFile("/proc/" + pid + "/cgroup")
	return err == nil && bytes.Contains(b, []byte("/"+serviceCgroupPrefix))
}
