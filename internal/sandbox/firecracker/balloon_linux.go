//go:build linux

package firecracker

import (
	"context"
	"time"

	"github.com/gempir/agenthold/internal/sandbox"
)

const (
	// balloonInitialDelay lets cold boots and initial harness startup complete
	// with full guest RAM before live working-set reclamation begins.
	balloonInitialDelay = 45 * time.Second
	// balloonReconcileInterval is how often live balloon targets are checked.
	balloonReconcileInterval = 30 * time.Second
	// balloonMinGuestMiB is the floor below which live ballooning never
	// shrinks a running guest's available RAM.
	balloonMinGuestMiB = 384
	// balloonDeadbandInflateMiB avoids churning the balloon for tiny changes.
	balloonDeadbandInflateMiB = 128
	// balloonDeadbandDeflateMiB deflates promptly when guest working set grows.
	balloonDeadbandDeflateMiB = 64
	// balloonStepFloorMiB is the minimum step when inflating toward target.
	balloonStepFloorMiB = 256
)

// computeLiveBalloonTarget decides the next virtio-balloon target (in MiB)
// for a running guest with memMB configured RAM and current balloon stats st.
//
// Linux free_page_reporting only returns pages on the guest's free list, never
// clean file page cache. Without live ballooning, a 4-16 GiB guest caches
// gigabytes of read-only base/harnesses/home ext4 blocks already cached on the
// host. Tracking (TotalMemory - AvailableMemory) keeps the guest's active
// working set plus a generous cache headroom while returning duplicate page
// cache to the host. Firecracker's deflate_on_oom=true remains an instant
// kernel-level backstop against sudden guest spikes.
func computeLiveBalloonTarget(memMB int64, st balloonStats, headroomMiB int64) (nextMiB int64, change bool) {
	if memMB <= balloonMinGuestMiB || st.TotalMemory <= 0 {
		return 0, false
	}
	if headroomMiB <= 0 {
		headroomMiB = liveBalloonHeadroom(memMB)
	}
	// TotalMemory - AvailableMemory includes the balloon's own pages when
	// deflate_on_oom=true, so subtract ActualMiB to get the guest's actual
	// non-reclaimable working set.
	activeMiB := (st.TotalMemory-st.AvailableMemory)>>20 - st.ActualMiB
	if activeMiB < 0 {
		activeMiB = 0
	}
	maxBalloon := memMB - balloonMinGuestMiB
	desired := memMB - activeMiB - headroomMiB
	if desired < 0 {
		desired = 0
	}
	if desired > maxBalloon {
		desired = maxBalloon
	}

	cur := max(st.ActualMiB, 0)
	// Working set grew: deflate promptly (with extra margin so the guest has
	// immediate room for allocations).
	if desired < cur-balloonDeadbandDeflateMiB {
		target := max(desired-128, 0)
		return target, target != st.TargetMiB
	}
	// Plenty of excess clean page cache / free memory: inflate smoothly.
	if desired > cur+balloonDeadbandInflateMiB {
		delta := desired - cur
		step := max(delta/2, balloonStepFloorMiB)
		target := min(cur+step, desired)
		return target, target != st.TargetMiB
	}
	return cur, false
}

func liveBalloonHeadroom(memMB int64) int64 {
	// Keep 1/8th of guest RAM as clean cache headroom, clamped to [256, 512] MiB.
	return min(max(memMB/8, 256), 512)
}

// watchBalloon periodically adjusts a running VM's virtio-balloon target to
// reclaim duplicate guest page cache while preserving working-set headroom.
// It exits automatically when the VMM exits or is replaced.
func (d *Driver) watchBalloon(id sandbox.ID, p process, memMB int64) {
	if !d.cfg.Balloon || p.PID <= 0 || p.StartTime == "" || memMB <= balloonMinGuestMiB {
		return
	}
	d.balloonMu.Lock()
	if d.balloonWatching == nil {
		d.balloonWatching = map[sandbox.ID]process{}
	}
	if d.balloonWatching[id] == p {
		d.balloonMu.Unlock()
		return
	}
	d.balloonWatching[id] = p
	d.balloonMu.Unlock()

	go func() {
		defer func() {
			d.balloonMu.Lock()
			if d.balloonWatching[id] == p {
				delete(d.balloonWatching, id)
			}
			d.balloonMu.Unlock()
		}()
		t := time.NewTimer(balloonInitialDelay)
		defer t.Stop()
		for range t.C {
			d.balloonMu.Lock()
			current := d.balloonWatching[id] == p
			d.balloonMu.Unlock()
			if !current || !sameProcess(p.PID, p.StartTime) {
				return
			}
			headroom := int64(0)
			interval := balloonReconcileInterval
			if hostMemoryPressureHigh() {
				// Tighten headroom on every VM when host RAM is >= 75% used so
				// duplicate guest page cache is returned before active turns pause.
				headroom = 128
				interval = 10 * time.Second
			}
			if d.suspendingNow(id) == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				d.reconcileBalloon(ctx, id, memMB, headroom)
				cancel()
			}
			t.Reset(interval)
		}
	}()
}

// hostMemoryPressureHigh reports whether the host's MemAvailable is below 25%
// of MemTotal. Best-effort; returns false if /proc/meminfo cannot be read.
func hostMemoryPressureHigh() bool {
	total, err := hostMemoryMB()
	if err != nil || total <= 0 {
		return false
	}
	availPages := (&Driver{}).roomFor() * 4 // roomFor returns MemAvailable/4 in 4 KiB pages
	availMB := (availPages * pageBytes) >> 20
	return availMB*4 < total
}

func (d *Driver) reconcileBalloon(ctx context.Context, id sandbox.ID, memMB, headroomMiB int64) {
	a := newAPI(d.socket(id))
	defer a.close()
	var st balloonStats
	if err := a.request(ctx, "GET", "/balloon/statistics", nil, &st); err != nil || st.TotalMemory == 0 {
		return
	}
	next, change := computeLiveBalloonTarget(memMB, st, headroomMiB)
	if !change {
		return
	}
	if err := a.patch(ctx, "/balloon", map[string]int64{"amount_mib": next}); err != nil {
		d.cfg.Log.Debug("live balloon adjust", "sandbox", id, "target_mib", next, "err", err)
		return
	}
	d.cfg.Log.Debug("adjusted live guest balloon", "sandbox", id,
		"actual_mib", st.ActualMiB, "target_mib", next, "mem_mib", memMB)
}
