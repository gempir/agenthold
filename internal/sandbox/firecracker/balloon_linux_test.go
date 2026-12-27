//go:build linux

package firecracker

import "testing"

func TestComputeLiveBalloonTarget(t *testing.T) {
	const mib = int64(1 << 20)

	// 16 GiB guest, 250 MiB active working set, 2.5 GiB duplicate page cache ->
	// should inflate smoothly toward reclaiming unused RAM while keeping 512 MiB headroom.
	next, change := computeLiveBalloonTarget(16384, balloonStats{
		TotalMemory:     16384 * mib,
		AvailableMemory: (16384 - 250) * mib,
		ActualMiB:       0,
		TargetMiB:       0,
	}, 0)
	if !change || next <= 0 {
		t.Fatalf("expected live balloon inflation, got next=%d change=%v", next, change)
	}
	// Desired = 16384 - 250 - 512 = 15622; step = delta/2 = 7811.
	if next != 7811 {
		t.Fatalf("first step next=%d, want 7811", next)
	}

	// Within deadband: no change.
	if _, change := computeLiveBalloonTarget(4096, balloonStats{
		TotalMemory:     4096 * mib,
		AvailableMemory: (4096 - 500 - 3000) * mib, // 500 active + 3000 balloon
		ActualMiB:       3000,
		TargetMiB:       3000,
	}, 0); change {
		t.Fatal("expected no change within deadband")
	}

	// Guest working set spikes by 400 MiB -> prompt deflation with margin.
	next, change = computeLiveBalloonTarget(4096, balloonStats{
		TotalMemory:     4096 * mib,
		AvailableMemory: (4096 - 900 - 3000) * mib, // 900 active + 3000 balloon
		ActualMiB:       3000,
		TargetMiB:       3000,
	}, 0)
	// Desired = 4096 - 900 - 512 = 2684 (< 3000 - 64); deflate to 2684 - 128 = 2556.
	if !change || next != 2556 {
		t.Fatalf("deflate next=%d change=%v, want 2556, true", next, change)
	}

	// Floor: never shrink guest below balloonMinGuestMiB (384 MiB).
	next, change = computeLiveBalloonTarget(1024, balloonStats{
		TotalMemory:     1024 * mib,
		AvailableMemory: 1000 * mib, // 24 MiB active
		ActualMiB:       600,
		TargetMiB:       600,
	}, 64)
	if change && next > 1024-balloonMinGuestMiB {
		t.Fatalf("balloon exceeded floor: next=%d max=%d", next, 1024-balloonMinGuestMiB)
	}
}
