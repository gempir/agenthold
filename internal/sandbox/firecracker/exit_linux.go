//go:build linux

package firecracker

import (
	"time"

	"github.com/gempir/agenthold/internal/sandbox"
)

// exitPoll is how often a VMM is checked for having ended. It is not always a
// child of this process: VMs outlive the server.
const exitPoll = 500 * time.Millisecond

// watchExit calls cfg.Exited once p, the VMM of id, has ended. Watching a
// process that is watched already does nothing.
func (d *Driver) watchExit(id sandbox.ID, p process) {
	if d.cfg.Exited == nil || p.PID <= 0 || p.StartTime == "" {
		return
	}
	if _, watched := d.exitWatching.LoadOrStore(p, struct{}{}); watched {
		return
	}
	go func() {
		defer d.exitWatching.Delete(p)
		for {
			if alive, err := d.running(&manifest{Process: p}); err == nil && !alive {
				break
			}
			time.Sleep(exitPoll)
		}
		// The process of a new boot is recorded before its guest runs.
		if m, err := d.load(id); err == nil && m.Process.PID != 0 && m.Process != p {
			return
		}
		d.cfg.Exited(id)
	}()
}
