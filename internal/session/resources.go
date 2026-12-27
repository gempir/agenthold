package session

import (
	"context"
	"time"
)

const (
	defaultPreemptAfter  = 15 * time.Second
	defaultResumeStagger = 5 * time.Second
)

// ResourceStatus describes whether an agent's host node currently has headroom
// to start or keep running turns.
type ResourceStatus struct {
	// Low is true when the node's CPU or memory is under pressure (or has not
	// yet recovered below the hysteresis resume threshold).
	Low bool
	// Elevated is true when the node's memory usage is elevated (e.g. >= 70%)
	// so optional background work like harness pre-warming should be skipped.
	Elevated bool
	// Reason is a short human-readable summary of why resources are low
	// (e.g. "host CPU at 95%" or "host memory at 92% (320 MiB free)").
	Reason string
	// NodeID identifies the host node (empty is treated as "local").
	NodeID string
}

// ResourceGuard checks host resource pressure for an agent's node and returns a
// channel that closes the next time any node's pressure status transitions.
type ResourceGuard interface {
	Check(ctx context.Context, agentID string) (ResourceStatus, <-chan struct{})
}

// PauseState describes a turn currently paused waiting for host resources to recover.
type PauseState struct {
	Reason   string
	PausedAt time.Time
}

type pauseEvent struct {
	Status   string `json:"status"` // "paused" | "resumed" | "cancelled"
	Reason   string `json:"reason,omitempty"`
	PausedAt string `json:"pausedAt,omitempty"`
}

// SetResourceGuard installs a host resource guard. When non-nil, turns wait
// before waking/starting while their node is under pressure, and excess active
// turns (beyond 1 per node) are preempted and paused if pressure persists.
func (m *Manager) SetResourceGuard(g ResourceGuard) {
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	m.resources = g
	if g != nil && !m.watchingResources {
		m.watchingResources = true
		m.wg.Add(1)
		go m.watchResources()
	}
	m.mu.Unlock()
}

// SetResourceTimings overrides the preemption grace window and FIFO resume
// stagger between consecutive paused turns on the same node.
func (m *Manager) SetResourceTimings(preemptAfter, resumeStagger time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if preemptAfter > 0 {
		m.preemptAfter = preemptAfter
	}
	if resumeStagger >= 0 {
		m.resumeStagger = resumeStagger
		m.resumeStaggerSet = true
	}
}

func (m *Manager) preemptAfterDur() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return durOr(m.preemptAfter, defaultPreemptAfter)
}

func (m *Manager) resumeStaggerDur() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.resumeStaggerSet {
		return m.resumeStagger
	}
	return defaultResumeStagger
}

// PauseState returns the active pause state of sessionID, or nil if the session
// is not currently paused waiting for resources.
func (m *Manager) PauseState(sessionID string) *PauseState {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.turns[sessionID]
	if t == nil || t.paused == nil {
		return nil
	}
	cp := *t.paused
	return &cp
}

func (m *Manager) resourceGuard() ResourceGuard {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resources
}

func (m *Manager) resourcesLow(ctx context.Context, agentID string) bool {
	g := m.resourceGuard()
	if g == nil {
		return false
	}
	st, _ := g.Check(ctx, agentID)
	return st.Low
}

func (m *Manager) resourcesElevated(ctx context.Context, agentID string) bool {
	g := m.resourceGuard()
	if g == nil {
		return false
	}
	st, _ := g.Check(ctx, agentID)
	return st.Low || st.Elevated
}

func (m *Manager) notifyTurnAddedLocked() {
	if m.turnCh != nil {
		close(m.turnCh)
		m.turnCh = make(chan struct{})
	}
}

func (m *Manager) notifyPauseQueueLocked() {
	if m.pauseCh != nil {
		close(m.pauseCh)
		m.pauseCh = make(chan struct{})
	}
}

func (m *Manager) emitPause(ctx context.Context, sessionID string, ev pauseEvent) {
	if err := m.log.append(ctx, sessionID, EventPause, "", ev); err != nil {
		m.lg.Warn("append pause event", "session", sessionID, "status", ev.Status, "err", err)
	}
}

func normalizeNodeID(id string) string {
	if id == "" {
		return "local"
	}
	return id
}

func (m *Manager) clearTurnPauseLocked(t *turn) {
	if t.paused == nil {
		return
	}
	t.paused = nil
	t.pauseNodeID = ""
	t.pauseSeq = 0
	m.notifyPauseQueueLocked()
}

// waitForResources blocks until agentID's host node has enough resources to run
// t, honoring FIFO order and resume stagger when multiple turns are queued on
// the same node. Returns false if t was cancelled or the manager is closing.
func (m *Manager) waitForResources(lctx context.Context, t *turn, agentID string) bool {
	g := m.resourceGuard()
	if g == nil {
		return true
	}
	emitted := false
	lastReason := ""
	var pausedAt time.Time
	stagger := m.resumeStaggerDur()

	for {
		m.mu.Lock()
		setup := t.setup
		cancelled := t.cancelled
		m.mu.Unlock()
		if cancelled || m.shuttingDown() {
			m.mu.Lock()
			m.clearTurnPauseLocked(t)
			m.mu.Unlock()
			if cancelled && emitted {
				m.emitPause(lctx, t.sessionID, pauseEvent{
					Status: "cancelled",
					Reason: lastReason,
				})
			}
			return false
		}

		st, changed := g.Check(setup, agentID)
		nodeID := normalizeNodeID(st.NodeID)

		if !st.Low {
			// Check whether an earlier paused turn on this node is ahead of us
			// or whether we need to honor the resume stagger window.
			m.mu.Lock()
			ahead := false
			for _, other := range m.turns {
				if other == t || other.paused == nil || other.pauseNodeID != nodeID {
					continue
				}
				if t.paused == nil || other.pauseSeq < t.pauseSeq {
					ahead = true
					break
				}
			}
			var waitFor time.Duration
			if !ahead && stagger > 0 && t.paused != nil {
				if last, ok := m.lastResume[nodeID]; ok {
					if rem := stagger - time.Since(last); rem > 0 {
						waitFor = rem
					}
				}
			}
			if !ahead && waitFor == 0 {
				if t.paused != nil {
					if m.lastResume == nil {
						m.lastResume = map[string]time.Time{}
					}
					m.lastResume[nodeID] = time.Now()
					m.clearTurnPauseLocked(t)
				}
				t.startedAt = time.Now()
				m.notifyTurnAddedLocked()
				m.mu.Unlock()
				if emitted {
					m.emitPause(lctx, t.sessionID, pauseEvent{
						Status: "resumed",
						Reason: lastReason,
					})
					m.lg.Info("resuming paused turn after host resources recovered",
						"session", t.sessionID, "agent", agentID, "node", nodeID)
				}
				return true
			}
			if t.paused == nil {
				m.pauseSeq++
				pausedAt = time.Now().UTC()
				reason := "waiting for earlier paused turns to resume"
				t.paused = &PauseState{Reason: reason, PausedAt: pausedAt}
				t.pauseNodeID = nodeID
				t.pauseSeq = m.pauseSeq
				lastReason = reason
			}
			pch := m.pauseCh
			m.mu.Unlock()
			if !emitted {
				emitted = true
				m.emitPause(lctx, t.sessionID, pauseEvent{
					Status:   "paused",
					Reason:   lastReason,
					PausedAt: pausedAt.Format(time.RFC3339Nano),
				})
			}

			var timerC <-chan time.Time
			var timer *time.Timer
			if waitFor > 0 {
				timer = time.NewTimer(waitFor)
				timerC = timer.C
			}
			select {
			case <-timerC:
			case <-pch:
			case <-changed:
			case <-setup.Done():
			case <-m.ctx.Done():
			}
			if timer != nil {
				timer.Stop()
			}
			continue
		}

		reason := st.Reason
		if reason == "" {
			reason = "host resources are low"
		}
		m.mu.Lock()
		if t.paused == nil {
			m.pauseSeq++
			pausedAt = time.Now().UTC()
			t.pauseSeq = m.pauseSeq
		}
		t.paused = &PauseState{Reason: reason, PausedAt: pausedAt}
		t.pauseNodeID = nodeID
		m.mu.Unlock()

		if !emitted || reason != lastReason {
			if !emitted {
				m.lg.Info("pausing turn while host resources are low",
					"session", t.sessionID, "agent", agentID, "node", nodeID, "reason", reason)
			}
			emitted = true
			lastReason = reason
			m.emitPause(lctx, t.sessionID, pauseEvent{
				Status:   "paused",
				Reason:   reason,
				PausedAt: pausedAt.Format(time.RFC3339Nano),
			})
		}

		select {
		case <-changed:
		case <-setup.Done():
		case <-m.ctx.Done():
		}
	}
}

type activeTurnSnap struct {
	t         *turn
	agentID   string
	sessionID string
	prompting bool
	startedAt time.Time
}

// watchResources monitors active turns and preempts the newest excess turn on a
// node that stays continuously under pressure for preemptAfter. It always keeps
// at least one active turn running per node so work finishes instead of thrashing.
func (m *Manager) watchResources() {
	defer m.wg.Done()
	lowSince := map[string]time.Time{}
	lastPreempt := map[string]time.Time{}

	for {
		m.mu.Lock()
		if m.closing {
			m.mu.Unlock()
			return
		}
		g := m.resources
		turnCh := m.turnCh
		var active []activeTurnSnap
		for _, t := range m.turns {
			if t.finished || t.cancelled || t.paused != nil || t.pausedByMgr || (t.retry != nil && t.retry.Status == "waiting") {
				continue
			}
			active = append(active, activeTurnSnap{
				t:         t,
				agentID:   t.agentID,
				sessionID: t.sessionID,
				prompting: t.prompting,
				startedAt: t.startedAt,
			})
		}
		m.mu.Unlock()

		if g == nil || len(active) == 0 {
			for k := range lowSince {
				delete(lowSince, k)
			}
			select {
			case <-turnCh:
				continue
			case <-m.ctx.Done():
				return
			}
		}

		now := time.Now()
		preemptAfter := m.preemptAfterDur()
		agentStatus := map[string]ResourceStatus{}
		byNode := map[string][]activeTurnSnap{}
		nodeStatus := map[string]ResourceStatus{}
		var changed <-chan struct{}

		for _, a := range active {
			st, ok := agentStatus[a.agentID]
			if !ok {
				var ch <-chan struct{}
				st, ch = g.Check(m.ctx, a.agentID)
				if ch != nil && changed == nil {
					changed = ch
				}
				agentStatus[a.agentID] = st
			}
			nid := normalizeNodeID(st.NodeID)
			byNode[nid] = append(byNode[nid], a)
			nodeStatus[nid] = st
		}

		for nid := range lowSince {
			if st, ok := nodeStatus[nid]; !ok || !st.Low {
				delete(lowSince, nid)
			}
		}

		var nextWake time.Duration
		for nid, list := range byNode {
			st := nodeStatus[nid]
			if !st.Low {
				continue
			}
			if lowSince[nid].IsZero() {
				lowSince[nid] = now
			}
			if len(list) < 2 {
				continue
			}
			sinceLow := now.Sub(lowSince[nid])
			sincePreempt := preemptAfter
			if lp, ok := lastPreempt[nid]; ok {
				sincePreempt = now.Sub(lp)
			}
			if sinceLow >= preemptAfter && sincePreempt >= preemptAfter {
				victim := pickPreemptVictim(list)
				if victim != nil {
					m.preemptTurn(victim, st.Reason)
					lastPreempt[nid] = now
				}
				if nextWake == 0 || preemptAfter < nextWake {
					nextWake = preemptAfter
				}
				continue
			}
			rem := max(preemptAfter-sinceLow, preemptAfter-sincePreempt)
			if rem > 0 && (nextWake == 0 || rem < nextWake) {
				nextWake = rem
			}
		}

		var timer *time.Timer
		var timerC <-chan time.Time
		if nextWake > 0 {
			timer = time.NewTimer(nextWake)
			timerC = timer.C
		}
		select {
		case <-timerC:
		case <-changed:
		case <-turnCh:
		case <-m.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

// pickPreemptVictim chooses a turn to pause: prefer turns still in setup
// (not yet prompting) over actively prompting turns, then newest startedAt.
func pickPreemptVictim(list []activeTurnSnap) *turn {
	if len(list) == 0 {
		return nil
	}
	best := list[0]
	for _, cur := range list[1:] {
		if best.prompting && !cur.prompting {
			best = cur
			continue
		}
		if !best.prompting && cur.prompting {
			continue
		}
		if cur.startedAt.After(best.startedAt) || (cur.startedAt.Equal(best.startedAt) && cur.sessionID > best.sessionID) {
			best = cur
		}
	}
	return best.t
}

func (m *Manager) preemptTurn(t *turn, reason string) {
	m.mu.Lock()
	if t.finished || t.cancelled || t.paused != nil || t.pausedByMgr || (t.retry != nil && t.retry.Status == "waiting") {
		m.mu.Unlock()
		return
	}
	t.pausedByMgr = true
	t.pauseReason = reason
	conn, acpID, prompting, stopSetup := t.conn, t.acpID, t.prompting, t.stopSetup
	if prompting && t.killTimer == nil {
		m.armCancelTimer(t)
	}
	m.mu.Unlock()

	m.lg.Warn("preempting turn due to sustained low host resources",
		"session", t.sessionID, "agent", t.agentID, "prompting", prompting, "reason", reason)
	if !prompting {
		if stopSetup != nil {
			stopSetup()
		}
		return
	}
	if conn != nil {
		go func() {
			cctx, cancel := context.WithTimeout(m.ctx, m.cancelGraceDur())
			defer cancel()
			_ = conn.proto.Cancel(cctx, acpID)
		}()
	}
}
