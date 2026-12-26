//go:build linux

package firecracker

import (
	"os/exec"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/sandbox"
)

func TestWatchExit(t *testing.T) {
	t.Parallel()
	for name, replaced := range map[string]bool{"died": false, "replaced by a new boot": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := unitDriver(t)
			exited := make(chan sandbox.ID, 4)
			d.cfg.Exited = func(id sandbox.ID) { exited <- id }
			id, err := d.Create(t.Context(), sandbox.Spec{AgentID: "ag_1"})
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "sleep", "60")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			start, _, err := procIdentity(cmd.Process.Pid)
			if err != nil {
				t.Fatal(err)
			}
			p := process{PID: cmd.Process.Pid, StartTime: start}
			m, err := d.load(id)
			if err != nil {
				t.Fatal(err)
			}
			m.Process = p
			if replaced {
				m.Process = process{PID: p.PID, StartTime: start + "1"}
			}
			if err := d.save(id, m); err != nil {
				t.Fatal(err)
			}
			d.watchExit(id, p)
			d.watchExit(id, p) // watched already
			select {
			case <-exited:
				t.Fatal("reported a live VMM")
			case <-time.After(20 * time.Millisecond):
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			deadline := time.Now().Add(5 * time.Second)
			for watching := true; watching; {
				if time.Now().After(deadline) {
					t.Fatal("still watching")
				}
				time.Sleep(5 * time.Millisecond)
				_, watching = d.exitWatching.Load(p)
			}
			want := 1
			if replaced {
				want = 0
			}
			if len(exited) != want {
				t.Fatalf("reported %d times, want %d", len(exited), want)
			}
		})
	}
}
