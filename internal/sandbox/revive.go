package sandbox

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// ErrKeepsDying is returned for a machine whose VM has died so often lately that
// it is not started again by itself.
var ErrKeepsDying = errors.New("this machine stopped unexpectedly several times in a row (its host may be out of memory). Stop it and start it again to retry")

// A machine is revived at most maxRevivals times per revivalWindow.
const (
	maxRevivals   = 3
	revivalWindow = 10 * time.Minute
	// reviveCheckTimeout bounds how long Revive holds the agent's lock.
	reviveCheckTimeout = 10 * time.Second
)

// Revive starts a machine that is recorded as running but whose VM has ended
// without being stopped, for example killed by the host's out-of-memory killer.
// It reports whether it did. Only the driver's word that the VM is stopped
// counts: a machine that runs (even without a tunnel), that an operation is
// working on or whose status cannot be told is left alone. allow, if set, can
// refuse the start.
func (m *Manager) Revive(ctx context.Context, agentID string, allow func() error) (bool, error) {
	if m.Moving(agentID) {
		return false, nil
	}
	// Under the lock no boot, stop or copy runs between the driver's answer
	// and the transition. One that is running now decides the phase itself.
	unlock, ok := m.tryLock(agentID)
	if !ok {
		return false, nil
	}
	defer unlock()
	sb, err := m.store.GetSandbox(ctx, agentID)
	if err != nil {
		return false, notFound(err)
	}
	if Phase(sb.State) != PhaseRunning || sb.DriverID == "" {
		return false, nil
	}
	sctx, cancel := context.WithTimeout(ctx, reviveCheckTimeout)
	defer cancel()
	st, err := m.driver.Status(sctx, ID(sb.DriverID))
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("wake: cannot tell whether the machine still runs", "agent", agentID, "err", err)
		}
		return false, nil
	}
	if st.State != StateStopped {
		return false, nil
	}
	a, err := m.store.GetAgent(ctx, agentID)
	if err != nil {
		return false, notFound(err)
	}
	if a.IsTemplate == 1 {
		return false, ErrTemplate
	}
	if allow != nil {
		if err := allow(); err != nil {
			return false, err
		}
	}
	if !m.mayRevive(agentID) {
		return false, ErrKeepsDying
	}
	// Loses against a stop, delete, copy or move that was requested meanwhile.
	if err := m.transition(ctx, agentID, []Phase{PhaseRunning}, PhaseStarting); errors.Is(err, ErrConflict) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	m.noteRevival(agentID)
	m.log.Warn("wake: the machine's VM ended unexpectedly; starting it again", "agent", agentID)
	m.background(agentID, "start", func(ctx context.Context) error {
		_ = m.driver.Disconnect(ctx, agentID) // the dead VM's tunnel, if it still looks open
		return m.boot(ctx, agentID, ID(sb.DriverID))
	})
	return true, nil
}

// mayRevive reports whether the agent has a revival left in the window.
func (m *Manager) mayRevive(agentID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	recent := slices.DeleteFunc(m.revivals[agentID], func(t time.Time) bool { return m.now().Sub(t) >= revivalWindow })
	if len(recent) == 0 {
		delete(m.revivals, agentID)
	} else {
		m.revivals[agentID] = recent
	}
	return len(recent) < maxRevivals
}

func (m *Manager) noteRevival(agentID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.revivals == nil {
		m.revivals = map[string][]time.Time{}
	}
	m.revivals[agentID] = append(m.revivals[agentID], m.now())
}

// tryLock is lock, unless an operation on the agent holds it already.
func (m *Manager) tryLock(agentID string) (unlock func(), ok bool) {
	v, _ := m.locks.LoadOrStore(agentID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	return mu.Unlock, mu.TryLock()
}
