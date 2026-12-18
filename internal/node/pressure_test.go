package node

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPressureMonitorCPUHysteresis(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pm := NewPressureMonitor(PressureConfig{
		CPUPausePercent:  90,
		CPUResumePercent: 75,
		Now:              func() time.Time { return now },
	})

	// First sample establishes CPU tick baseline; cannot be low yet.
	st := pm.Record(LocalID, Capacity{CPUs: 4, CPUBusyTicks: 100, CPUTotalTicks: 1000}, now)
	if st.Low || st.HasCPU {
		t.Fatalf("first sample should not be low or have CPU delta: %+v", st)
	}

	_, ch1 := pm.Status(LocalID)

	// 95% busy -> enters low state and closes ch1.
	now = now.Add(5 * time.Second)
	st = pm.Record(LocalID, Capacity{CPUs: 4, CPUBusyTicks: 195, CPUTotalTicks: 1100}, now)
	if !st.Low || !st.HasCPU || !strings.Contains(st.Reason, "CPU at 95%") {
		t.Fatalf("expected CPU low at 95%%, got %+v", st)
	}
	select {
	case <-ch1:
	default:
		t.Fatal("expected change channel to close on low transition")
	}

	// 80% busy -> stays low due to hysteresis (resume threshold is 75%).
	now = now.Add(5 * time.Second)
	st = pm.Record(LocalID, Capacity{CPUs: 4, CPUBusyTicks: 275, CPUTotalTicks: 1200}, now)
	if !st.Low {
		t.Fatalf("expected hysteresis to keep node low at 80%%, got %+v", st)
	}

	_, ch2 := pm.Status(LocalID)

	// 70% busy -> recovers below 75% and closes ch2.
	now = now.Add(5 * time.Second)
	st = pm.Record(LocalID, Capacity{CPUs: 4, CPUBusyTicks: 345, CPUTotalTicks: 1300}, now)
	if st.Low {
		t.Fatalf("expected recovery at 70%%, got %+v", st)
	}
	select {
	case <-ch2:
	default:
		t.Fatal("expected change channel to close on recovery")
	}
}

func TestPressureMonitorMemoryAndMinFree(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const gib = 1 << 30
	const mib = 1 << 20
	pm := NewPressureMonitor(PressureConfig{
		MemoryPausePercent:   90,
		MemoryResumePercent:  80,
		MinAvailableMemoryMB: 512,
		Now:                  func() time.Time { return now },
	})

	// 8 GiB total, 2 GiB free (75% used) -> healthy.
	st := pm.Record("n1", Capacity{MemoryTotalBytes: 8 * gib, MemoryBytes: 2 * gib}, now)
	if st.Low {
		t.Fatalf("expected healthy, got %+v", st)
	}

	// 8 GiB total, 400 MiB free (~95% used) -> low.
	now = now.Add(5 * time.Second)
	st = pm.Record("n1", Capacity{MemoryTotalBytes: 8 * gib, MemoryBytes: 400 * mib}, now)
	if !st.Low || !strings.Contains(st.Reason, "memory at") {
		t.Fatalf("expected memory low, got %+v", st)
	}

	// 8 GiB total, 1.2 GiB free (85% used) -> stays low (resume <= 80%).
	now = now.Add(5 * time.Second)
	st = pm.Record("n1", Capacity{MemoryTotalBytes: 8 * gib, MemoryBytes: 1228 * mib}, now)
	if !st.Low {
		t.Fatalf("expected hysteresis to keep memory low at 85%%, got %+v", st)
	}

	// 8 GiB total, 2 GiB free (75% used) -> recovers.
	now = now.Add(5 * time.Second)
	st = pm.Record("n1", Capacity{MemoryTotalBytes: 8 * gib, MemoryBytes: 2 * gib}, now)
	if st.Low {
		t.Fatalf("expected memory recovery at 75%%, got %+v", st)
	}

	// Absolute floor: 2 GiB total, 400 MiB free (80% used, < 512 MiB floor) -> low.
	now = now.Add(5 * time.Second)
	st = pm.Record("n2", Capacity{MemoryTotalBytes: 2 * gib, MemoryBytes: 400 * mib}, now)
	if !st.Low || !strings.Contains(st.Reason, "only 400 MiB memory free") {
		t.Fatalf("expected absolute free-memory floor trigger, got %+v", st)
	}

	// 600 MiB free (< 768 MiB resume floor) -> stays low.
	now = now.Add(5 * time.Second)
	st = pm.Record("n2", Capacity{MemoryTotalBytes: 2 * gib, MemoryBytes: 600 * mib}, now)
	if !st.Low {
		t.Fatalf("expected floor hysteresis at 600 MiB, got %+v", st)
	}

	// 800 MiB free (>= 768 MiB) -> recovers.
	now = now.Add(5 * time.Second)
	st = pm.Record("n2", Capacity{MemoryTotalBytes: 2 * gib, MemoryBytes: 800 * mib}, now)
	if st.Low {
		t.Fatalf("expected floor recovery at 800 MiB, got %+v", st)
	}
}

func TestPressureMonitorStaleReadingClearsLow(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pm := NewPressureMonitor(PressureConfig{
		MemoryPausePercent:  90,
		MemoryResumePercent: 80,
		StaleAfter:          10 * time.Second,
		Now:                 func() time.Time { return now },
	})
	pm.Record(LocalID, Capacity{MemoryTotalBytes: 1000, MemoryBytes: 50}, now)
	if st, _ := pm.Status(LocalID); !st.Low {
		t.Fatal("expected low")
	}
	now = now.Add(11 * time.Second)
	if st, _ := pm.Status(""); st.Low {
		t.Fatal("expected stale reading to clear low status")
	}
}

func TestPressureMonitorSample(t *testing.T) {
	pm := NewPressureMonitor(PressureConfig{
		MemoryPausePercent:  90,
		MemoryResumePercent: 80,
		Nodes:               func() []string { return []string{LocalID} },
		Capacity: func(context.Context, string) (Capacity, error) {
			return Capacity{MemoryTotalBytes: 1000, MemoryBytes: 50}, nil
		},
	})
	pm.Sample(t.Context())
	if st, _ := pm.Status(LocalID); !st.Low {
		t.Fatalf("expected low after Sample, got %+v", st)
	}
}
