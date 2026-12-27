package node

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"
)

// PressureConfig controls how PressureMonitor detects low host CPU and memory.
type PressureConfig struct {
	// CheckInterval is how often connected nodes are sampled. Default 5s.
	CheckInterval time.Duration
	// SampleTimeout bounds each Capacity RPC. Default 3s.
	SampleTimeout time.Duration
	// StaleAfter is how long a reading remains valid before it is treated as
	// unknown (not low) when a node stops reporting. Default 30s.
	StaleAfter time.Duration
	// CPUWindow is the maximum span between two CPU tick readings that still
	// yields a CPU percentage. Default 1m.
	CPUWindow time.Duration

	// CPUPausePercent triggers pressure when host CPU reaches or exceeds this
	// value. Zero or negative disables the CPU check.
	CPUPausePercent float64
	// CPUResumePercent clears CPU pressure once usage falls to or below this
	// value (hysteresis).
	CPUResumePercent float64

	// MemoryPausePercent triggers pressure when host memory usage reaches or
	// exceeds this value. Zero or negative disables the memory percent check.
	MemoryPausePercent float64
	// MemoryResumePercent clears memory pressure once usage falls to or below
	// this value (hysteresis).
	MemoryResumePercent float64

	// MinAvailableMemoryMB triggers pressure when available host memory drops
	// below this many MiB. Zero or negative disables the absolute floor.
	// Pressure clears once available memory reaches 1.5x this floor.
	MinAvailableMemoryMB int64

	// Nodes lists currently connected node IDs to sample.
	Nodes func() []string
	// Capacity fetches the live capacity of nodeID.
	Capacity func(ctx context.Context, nodeID string) (Capacity, error)
	// OnSample, if set, is called after each node reading is recorded so the
	// caller can run proactive memory reclamation before pausing active turns.
	OnSample func(nodeID string, st PressureStatus)

	Now func() time.Time
	Log *slog.Logger
}

// PressureStatus describes the latest resource pressure reading for one node.
type PressureStatus struct {
	Low                  bool
	Reason               string
	CPUPercent           float64
	HasCPU               bool
	MemoryUsedPercent    float64
	MemoryAvailableBytes uint64
	MemoryTotalBytes     uint64
	SampledAt            time.Time
}

type nodePressureState struct {
	prevBusy  uint64
	prevTotal uint64
	prevAt    time.Time
	status    PressureStatus
}

// PressureMonitor tracks per-node CPU and memory pressure with hysteresis so
// callers can pause and stagger thread execution when a host is starved.
type PressureMonitor struct {
	cfg PressureConfig
	now func() time.Time
	log *slog.Logger

	mu      sync.RWMutex
	nodes   map[string]*nodePressureState
	changed chan struct{}
}

// NewPressureMonitor constructs a PressureMonitor with defaults filled in.
func NewPressureMonitor(cfg PressureConfig) *PressureMonitor {
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = 5 * time.Second
	}
	if cfg.SampleTimeout <= 0 {
		cfg.SampleTimeout = 3 * time.Second
	}
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = 30 * time.Second
	}
	if cfg.CPUWindow <= 0 {
		cfg.CPUWindow = time.Minute
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	return &PressureMonitor{
		cfg:     cfg,
		now:     now,
		log:     log,
		nodes:   map[string]*nodePressureState{},
		changed: make(chan struct{}),
	}
}

// Run samples all connected nodes immediately and then every CheckInterval until
// ctx ends.
func (m *PressureMonitor) Run(ctx context.Context) {
	m.Sample(ctx)
	t := time.NewTicker(m.cfg.CheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.Sample(ctx)
		}
	}
}

// Sample queries every currently connected node once and updates its state.
func (m *PressureMonitor) Sample(ctx context.Context) {
	if m.cfg.Nodes == nil || m.cfg.Capacity == nil {
		return
	}
	ids := m.cfg.Nodes()
	if len(ids) == 0 {
		m.pruneStale()
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		slots <- struct{}{}
		go func(nodeID string) {
			defer wg.Done()
			defer func() { <-slots }()
			sctx, cancel := context.WithTimeout(ctx, m.cfg.SampleTimeout)
			c, err := m.cfg.Capacity(sctx, nodeID)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					m.log.Debug("resource pressure: sample failed", "node", nodeID, "err", err)
				}
				return
			}
			m.Record(nodeID, c, m.now())
		}(id)
	}
	wg.Wait()
	m.pruneStale()
}

func (m *PressureMonitor) pruneStale() {
	now := m.now()
	m.mu.Lock()
	var notify bool
	for id, st := range m.nodes {
		if !st.status.SampledAt.IsZero() && now.Sub(st.status.SampledAt) > m.cfg.StaleAfter {
			if st.status.Low {
				notify = true
			}
			delete(m.nodes, id)
		}
	}
	if notify {
		m.broadcastLocked()
	}
	m.mu.Unlock()
}

// Record ingests a single Capacity reading for nodeID at time at.
func (m *PressureMonitor) Record(nodeID string, c Capacity, at time.Time) PressureStatus {
	if nodeID == "" {
		nodeID = LocalID
	}
	m.mu.Lock()
	st := m.nodes[nodeID]
	if st == nil {
		st = &nodePressureState{}
		m.nodes[nodeID] = st
	}
	prevLow := st.status.Low
	prevReason := st.status.Reason

	var cpuPct float64
	var hasCPU bool
	if c.CPUTotalTicks > 0 {
		if !st.prevAt.IsZero() && c.CPUTotalTicks > st.prevTotal && c.CPUBusyTicks >= st.prevBusy && at.Sub(st.prevAt) <= m.cfg.CPUWindow {
			cpuPct = float64(c.CPUBusyTicks-st.prevBusy) / float64(c.CPUTotalTicks-st.prevTotal) * 100
			cpuPct = math.Min(math.Max(cpuPct, 0), 100)
			hasCPU = true
		}
		st.prevBusy = c.CPUBusyTicks
		st.prevTotal = c.CPUTotalTicks
		st.prevAt = at
	}

	var memPct float64
	var hasMem bool
	if c.MemoryTotalBytes > 0 && c.MemoryBytes <= c.MemoryTotalBytes {
		memPct = float64(c.MemoryTotalBytes-c.MemoryBytes) / float64(c.MemoryTotalBytes) * 100
		hasMem = true
	}

	next := PressureStatus{
		CPUPercent:           cpuPct,
		HasCPU:               hasCPU,
		MemoryUsedPercent:    memPct,
		MemoryAvailableBytes: c.MemoryBytes,
		MemoryTotalBytes:     c.MemoryTotalBytes,
		SampledAt:            at,
	}
	next.Low, next.Reason = m.evaluate(prevLow, hasCPU, cpuPct, hasMem, memPct, c.MemoryBytes)
	st.status = next

	if next.Low != prevLow {
		if next.Low {
			m.log.Warn("host resources low; pausing thread execution", "node", nodeID, "reason", next.Reason)
		} else {
			m.log.Info("host resources recovered; resuming thread execution", "node", nodeID)
		}
		m.broadcastLocked()
	} else if next.Low && next.Reason != prevReason {
		m.broadcastLocked()
	}
	onSample := m.cfg.OnSample
	m.mu.Unlock()
	if onSample != nil {
		onSample(nodeID, next)
	}
	return next
}

func (m *PressureMonitor) evaluate(wasLow, hasCPU bool, cpuPct float64, hasMem bool, memPct float64, availBytes uint64) (bool, string) {
	var reasons []string
	if hasCPU && m.cfg.CPUPausePercent > 0 {
		thresh := m.cfg.CPUPausePercent
		if wasLow {
			thresh = m.cfg.CPUResumePercent
		}
		if (wasLow && cpuPct > thresh) || (!wasLow && cpuPct >= thresh) {
			reasons = append(reasons, fmt.Sprintf("CPU at %.0f%%", cpuPct))
		}
	}
	memFlagged := false
	if hasMem && m.cfg.MemoryPausePercent > 0 {
		thresh := m.cfg.MemoryPausePercent
		if wasLow {
			thresh = m.cfg.MemoryResumePercent
		}
		if (wasLow && memPct > thresh) || (!wasLow && memPct >= thresh) {
			reasons = append(reasons, fmt.Sprintf("memory at %.0f%% (%s free)", memPct, formatMiB(availBytes)))
			memFlagged = true
		}
	}
	if !memFlagged && hasMem && m.cfg.MinAvailableMemoryMB > 0 {
		minBytes := uint64(m.cfg.MinAvailableMemoryMB) << 20
		if wasLow {
			minBytes += minBytes / 2
		}
		if availBytes < minBytes {
			reasons = append(reasons, fmt.Sprintf("only %s memory free", formatMiB(availBytes)))
		}
	}
	if len(reasons) == 0 {
		return false, ""
	}
	return true, "host " + strings.Join(reasons, ", ")
}

func formatMiB(b uint64) string {
	mib := b >> 20
	if mib >= 1024 {
		return fmt.Sprintf("%.1f GiB", float64(mib)/1024)
	}
	return fmt.Sprintf("%d MiB", mib)
}

func (m *PressureMonitor) broadcastLocked() {
	close(m.changed)
	m.changed = make(chan struct{})
}

// Status returns the latest pressure status for nodeID along with a channel
// that is closed the next time any node's pressure status transitions.
func (m *PressureMonitor) Status(nodeID string) (PressureStatus, <-chan struct{}) {
	if nodeID == "" {
		nodeID = LocalID
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ch := m.changed
	st := m.nodes[nodeID]
	if st == nil || st.status.SampledAt.IsZero() {
		return PressureStatus{}, ch
	}
	if m.now().Sub(st.status.SampledAt) > m.cfg.StaleAfter {
		return PressureStatus{}, ch
	}
	return st.status, ch
}
