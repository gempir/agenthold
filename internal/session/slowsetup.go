package session

import (
	"context"
	"strings"
	"time"
)

// A setup request that takes this long is unusual, and says nothing of why. So
// what the machine does meanwhile is logged, once and then every slowSetupEvery.
const (
	slowSetupAfter = 20 * time.Second
	slowSetupEvery = time.Minute
)

// machineScript prints on one line what a machine is busy with or short of: its
// load, the time its CPUs spent (user nice system idle iowait, in ticks since
// the boot), memory in kB, what its disks read and wrote (512 byte sectors since
// the boot, and requests under way), and the names of the processes that wait
// for a disk. It starts no program, as a starved machine would have to read it.
const machineScript = `read -r a b c _ </proc/loadavg; echo -n "load=$a/$b/$c"
read -r _ u n s i w _ </proc/stat; echo -n " cpu=$u/$n/$s/$i/$w"
while read -r k v _; do case "$k" in MemAvailable:|Dirty:|Writeback:) echo -n " ${k%:}=$v";; esac; done </proc/meminfo
while read -r _ _ d _ _ r _ _ _ w _ q _; do case "$d" in vd*) [ "$r$w" = 00 ] || echo -n " $d=$r/$w/$q";; esac; done </proc/diskstats
echo -n " waiting="
for p in /proc/[0-9]*/stat; do { read -r x <"$p"; } 2>/dev/null || continue; case "${x##*) }" in D*) x="${x#*(}"; echo -n "${x%)*},";; esac; done
echo
`

// logSlowSetup logs what conn's machine does, until ctx ends with the request.
func (m *Manager) logSlowSetup(ctx context.Context, conn *harnessConn, method string, after, every time.Duration) {
	start := time.Now()
	timer := time.NewTimer(after)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		took, idle := time.Since(start), conn.idleSince(start)
		res, err := conn.ts.Exec(ctx, []string{"bash", "-c", machineScript}, "", nil, 30, 4096)
		if ctx.Err() != nil {
			return
		}
		attrs := []any{"agent", conn.agentID, "took", took, "idle", idle, "machine", strings.TrimSpace(res.Output), "asked", time.Since(start) - took}
		if err != nil {
			attrs = append(attrs, "err", err)
		}
		m.lg.Info("harness: "+method+" is slow", attrs...)
		timer.Reset(every)
	}
}
