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

// UpdateHarness brings the agent's primary harness to the selected version
// now: it installs the version in the sandbox (waiting for it) and restarts
// the process on it. A process that a turn uses restarts once the turn
// ends; restarted tells whether it restarted already. Nothing runs when the
// harness is not started.
func (m *Manager) UpdateHarness(ctx context.Context, agentID string) (restarted bool, err error) {
	ag, err := m.store.GetAgent(ctx, agentID)
	if err != nil {
		return false, err
	}
	conn, err := m.connectionFor(ctx, agentID, ag.Harness, nil)
	if err != nil {
		return false, err
	}
	if m.versions == nil || conn.ts == nil || (conn.adapter.Package == "" && conn.adapter.Binary == "") {
		return false, nil
	}
	version, err := m.versions.Install(ctx, agentID, conn.adapter, conn.ts, conn.home)
	if err != nil {
		return false, err
	}
	if version == "" || version == conn.version {
		return true, nil // already on the selected version
	}
	m.retireOutdated(agentID, conn.adapter.ID, version)
	c, err := m.connectionFor(ctx, agentID, ag.Harness, nil)
	if err != nil {
		return false, err
	}
	return c != conn, nil
}
