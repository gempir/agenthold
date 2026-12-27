package session

import (
	"context"
	"time"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/harnessupdate"
	"github.com/gempir/agenthold/internal/tunnel"
)

// HarnessVersions picks and installs the version of a built-in harness a new
// process runs (see harnessupdate.Service).
type HarnessVersions interface {
	Resolve(ctx context.Context, ad *harness.Adapter, g harnessupdate.Guest, home string) harnessupdate.Resolved
	Install(ctx context.Context, key string, ad *harness.Adapter, g harnessupdate.Guest, home string) (string, error)
}

// SetHarnessVersions sets the harness version manager.
func (m *Manager) SetHarnessVersions(v HarnessVersions) { m.versions = v }

const harnessInstallLimit = 20 * time.Minute

// An installation writes hundreds of MiB, and on a slow disk a harness that
// opens a thread meanwhile can be silent until its request times out. So it
// waits while someone waits for an agent's first answer, up to installHold.
const (
	installHold = 5 * time.Minute
	installPoll = 250 * time.Millisecond
)

// harnessCommand returns the command and version a new process of ad runs,
// and whether the selected version still has to be installed in the sandbox:
// then the harness starts with what is there and the caller installs the
// selected version in the background (installHarness), so work never waits
// for an update.
func (m *Manager) harnessCommand(ctx context.Context, ad *harness.Adapter, ts *tunnel.Session, home string) ([]string, string, bool) {
	r := m.versions.Resolve(ctx, ad, ts, home)
	return r.Command, r.Version, r.Pending
}

// installHarness installs the selected version of ad into the agent's sandbox
// and retires the agent's process of ad if it runs another version: it
// restarts once no turn uses it.
func (m *Manager) installHarness(agentID string, ad *harness.Adapter, ts *tunnel.Session, home string) {
	m.holdInstall(agentID, installHold, installPoll)
	ctx, cancel := context.WithTimeout(m.ctx, harnessInstallLimit)
	defer cancel()
	version, err := m.versions.Install(ctx, agentID, ad, ts, home)
	if err != nil {
		if m.ctx.Err() == nil {
			m.lg.Warn("harness: installing the selected version failed", "agent", agentID, "harness", ad.ID, "err", err)
		}
		return
	}
	m.retireOutdated(agentID, ad.ID, version)
}

// holdInstall returns once no turn of the agent waits for its first answer, or
// after limit: a busy agent gets its update too.
func (m *Manager) holdInstall(agentID string, limit, poll time.Duration) {
	began := time.Now()
	for m.awaitingAnswer(agentID) && time.Since(began) < limit {
		select {
		case <-m.ctx.Done():
			return
		case <-time.After(poll):
		}
	}
	if held := time.Since(began); held >= poll {
		m.lg.Info("harness: held an installation back while a turn started", "agent", agentID, "took", held)
	}
}

// awaitingAnswer reports whether a turn of the agent is still being set up
// (starting the harness, opening the session, waiting for a retry) or has seen
// nothing of the harness since its prompt was sent.
func (m *Manager) awaitingAnswer(agentID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.turns {
		if t.agentID != agentID || t.cancelled || t.finished {
			continue
		}
		if !t.prompting || t.conn != nil && t.conn.promptAt.Load() != 0 {
			return true
		}
	}
	return false
}

// retireOutdated marks the agent's process of harnessID stale when it does
// not run version, so the next turn starts the new one (a turn in progress
// finishes first).
func (m *Manager) retireOutdated(agentID, harnessID, version string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.conns[connKey{agentID: agentID, harness: harnessID}]
	if c == nil || c.closed() || c.version == version {
		return
	}
	m.lg.Info("harness: a new version is installed; restarting once idle", "agent", agentID, "harness", harnessID, "from", c.version, "to", version)
	c.stale, c.staleWhy = true, c.name+" restarted to update to "+version
}

// HarnessVersionChanged updates the running processes of harnessID after the
// selected version changed: each sandbox installs it in the background, then
// the process restarts once no turn uses it.
func (m *Manager) HarnessVersionChanged(harnessID string) {
	if m.versions == nil {
		return
	}
	m.mu.Lock()
	var live []*harnessConn
	for k, c := range m.conns {
		if k.harness == harnessID && !c.closed() {
			live = append(live, c)
		}
	}
	m.mu.Unlock()
	for _, c := range live {
		go m.installHarness(c.agentID, c.adapter, c.ts, c.home)
	}
}

// HarnessUpdate is the outcome of UpdateHarness.
type HarnessUpdate struct {
	// Before and After are the versions the process ran before and runs now
	// ("" when unknown). Restarted: the process runs the selected version; false
	// while a turn still uses the old one (it restarts once the turn ends).
	Before, After string
	Restarted     bool
	// Managed: agenthold manages this harness's versions (a built-in one).
	Managed bool
}

// UpdateHarness brings the agent's harness to the selected version now: it
// installs the version in the sandbox (waiting for it) and restarts the
// process on it, starting the harness (and waking the agent) if needed. A
// process that a turn uses restarts once the turn ends.
func (m *Manager) UpdateHarness(ctx context.Context, agentID, harnessID string) (HarnessUpdate, error) {
	conn, err := m.connectionFor(ctx, agentID, harnessID, nil)
	if err != nil {
		return HarnessUpdate{}, err
	}
	if m.versions == nil || conn.ts == nil || (conn.adapter.Package == "" && conn.adapter.Binary == "") {
		return HarnessUpdate{Before: conn.version, After: conn.version}, nil
	}
	out := HarnessUpdate{Before: conn.version, After: conn.version, Managed: true}
	version, err := m.versions.Install(ctx, agentID, conn.adapter, conn.ts, conn.home)
	if err != nil {
		return out, err
	}
	if version == "" || version == conn.version {
		out.Restarted = true // already on the selected version
		return out, nil
	}
	m.retireOutdated(agentID, conn.adapter.ID, version)
	c, err := m.connectionFor(ctx, agentID, harnessID, nil)
	if err != nil {
		return out, err
	}
	out.After, out.Restarted = c.version, c != conn
	return out, nil
}

// RunningHarnessVersion is the version of the agent's running process of
// harnessID, and whether one runs (a sleeping agent or a harness that never
// started has none).
func (m *Manager) RunningHarnessVersion(agentID, harnessID string) (version string, running bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.conns[connKey{agentID: agentID, harness: harnessID}]
	if c == nil || c.closed() {
		return "", false
	}
	return c.version, true
}
