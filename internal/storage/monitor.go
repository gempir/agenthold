package storage

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/tunnel"
)

// LowFraction is how full a disk is when it counts as nearly full.
const LowFraction = 0.9

// DiskUsage is how full a machine's two disks were at a reading.
type DiskUsage struct {
	HomeUsed, HomeTotal uint64
	RootUsed, RootTotal uint64
	At                  time.Time
}

// Fraction returns used over total for the fuller of the two disks (0 when
// neither is known).
func (u DiskUsage) Fraction() float64 {
	f := 0.0
	if u.HomeTotal > 0 {
		f = max(f, float64(u.HomeUsed)/float64(u.HomeTotal))
	}
	if u.RootTotal > 0 {
		f = max(f, float64(u.RootUsed)/float64(u.RootTotal))
	}
	return f
}

// Low reports whether a disk is nearly full.
func (u DiskUsage) Low() bool { return u.Fraction() >= LowFraction }

// StatsFunc reads a running machine's stats from inside it.
type StatsFunc func(ctx context.Context, agentID string) (tunnel.Stats, error)

// Monitor reads how full every running machine's disks are, so that a nearly
// full one shows (and is cleaned) before it runs out. A stopped machine keeps
// its last reading: its disks do not change while it sleeps.
type Monitor struct {
	Store *store.Store
	Stats StatsFunc
	// OnLow is called when a machine's disk is nearly full at a reading (in
	// the background; for example Janitor.Poke).
	OnLow func(agentID string)
	Log   *slog.Logger
	// Every is the time between readings (default two minutes).
	Every time.Duration
	Now   func() time.Time

	mu    sync.RWMutex
	usage map[string]DiskUsage
	poked map[string]time.Time // last OnLow per agent
}

// lowEvery bounds how often OnLow is called for one machine.
const lowEvery = 30 * time.Minute

// Run reads at start and then every Every until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	every := m.Every
	if every <= 0 {
		every = 2 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		m.Once(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Once reads every running machine once.
func (m *Monitor) Once(ctx context.Context) {
	sbs, err := m.Store.ListSandboxes(ctx)
	if err != nil {
		m.logger().Warn("disk monitor: list machines", "err", err)
		return
	}
	known := make(map[string]bool, len(sbs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, sb := range sbs {
		known[sb.AgentID] = true
		if sandbox.Phase(sb.State) != sandbox.PhaseRunning {
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		go func(id string) {
			defer wg.Done()
			defer func() { <-slots }()
			m.read(ctx, id)
		}(sb.AgentID)
	}
	wg.Wait()
	m.mu.Lock()
	for id := range m.usage {
		if !known[id] {
			delete(m.usage, id)
			delete(m.poked, id)
		}
	}
	m.mu.Unlock()
}

func (m *Monitor) read(ctx context.Context, agentID string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := m.Stats(ctx, agentID)
	if err != nil || st.HomeTotalBytes == 0 && st.RootTotalBytes == 0 {
		return
	}
	u := DiskUsage{HomeUsed: st.HomeUsedBytes, HomeTotal: st.HomeTotalBytes, RootUsed: st.RootUsedBytes, RootTotal: st.RootTotalBytes, At: m.now()}
	m.mu.Lock()
	if m.usage == nil {
		m.usage = map[string]DiskUsage{}
	}
	m.usage[agentID] = u
	poke := u.Low() && m.OnLow != nil && u.At.Sub(m.poked[agentID]) >= lowEvery
	if poke {
		if m.poked == nil {
			m.poked = map[string]time.Time{}
		}
		m.poked[agentID] = u.At
	}
	m.mu.Unlock()
	if poke {
		m.logger().Info("a machine's disk is nearly full", "agent", agentID, "home_used", u.HomeUsed, "home_total", u.HomeTotal, "root_used", u.RootUsed, "root_total", u.RootTotal)
		m.OnLow(agentID)
	}
}

// Usage returns the last reading of the agent's disks.
func (m *Monitor) Usage(agentID string) (DiskUsage, bool) {
	if m == nil {
		return DiskUsage{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	u, ok := m.usage[agentID]
	return u, ok
}

// Record stores a reading taken elsewhere (the storage page reads live).
func (m *Monitor) Record(agentID string, st tunnel.Stats) {
	if m == nil || st.HomeTotalBytes == 0 && st.RootTotalBytes == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.usage == nil {
		m.usage = map[string]DiskUsage{}
	}
	m.usage[agentID] = DiskUsage{HomeUsed: st.HomeUsedBytes, HomeTotal: st.HomeTotalBytes, RootUsed: st.RootUsedBytes, RootTotal: st.RootTotalBytes, At: m.now()}
}

func (m *Monitor) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Monitor) logger() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}
