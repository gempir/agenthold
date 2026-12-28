package session

// AgentBusy reports whether any session of the agent has a running turn
// (either prompted via the manager or started by the harness on its own).
func (m *Manager) AgentBusy(agentID string) bool {
	m.mu.Lock()
	for _, t := range m.turns {
		if t.agentID == agentID {
			m.mu.Unlock()
			return true
		}
	}
	var conns []*harnessConn
	for k, c := range m.conns {
		if k.agentID == agentID {
			conns = append(conns, c)
		}
	}
	m.mu.Unlock()
	for _, c := range conns {
		if c.anySelfTurnRunning() {
			return true
		}
	}
	return false
}

// AgentWorking reports whether the agent is doing anything: a running turn
// or a background task (a Monitor, a background shell, a subagent) that
// outlived its turn and may start the next one. An agent at work must not be
// put to sleep.
func (m *Manager) AgentWorking(agentID string) bool {
	if m.AgentBusy(agentID) {
		return true
	}
	m.mu.Lock()
	var conns []*harnessConn
	for k, c := range m.conns {
		if k.agentID == agentID {
			conns = append(conns, c)
		}
	}
	m.mu.Unlock()
	for _, c := range conns {
		if c.working() {
			return true
		}
	}
	return false
}

// inUse reports whether a turn uses c (m.mu held).
func (m *Manager) inUse(c *harnessConn) bool {
	for _, t := range m.turns {
		if t.conn == c {
			return true
		}
	}
	return false
}

// othersOn reports whether a live turn other than t uses c (m.mu held).
func (m *Manager) othersOn(c *harnessConn, t *turn) bool {
	for _, o := range m.turns {
		if o != t && o.conn == c && !o.finished {
			return true
		}
	}
	return false
}

// turnLive reports whether the session has a turn that is neither cancelled
// nor finished.
func (m *Manager) turnLive(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.turns[sessionID]
	return t != nil && !t.cancelled && !t.finished
}

// Busy reports whether a turn of the agent is in progress.
func (m *Manager) Busy(agentID string) bool {
	return m.AgentBusy(agentID)
}

// selfTurnConn returns the connection and native session id if sessionID is
// currently running a turn the harness started on its own.
func (m *Manager) selfTurnConn(sessionID string) (*harnessConn, string) {
	m.mu.Lock()
	conns := make([]*harnessConn, 0, len(m.conns))
	for _, c := range m.conns {
		conns = append(conns, c)
	}
	m.mu.Unlock()
	for _, c := range conns {
		var acpIDs []string
		c.mu.Lock()
		for acpID, sid := range c.sessions {
			if sid == sessionID {
				acpIDs = append(acpIDs, acpID)
			}
		}
		c.mu.Unlock()
		for _, acpID := range acpIDs {
			if c.selfTurnRunning(acpID) {
				return c, acpID
			}
		}
	}
	return nil, ""
}

// onSelfTurnChange reacts when a harness starts or finishes a turn on its own.
func (m *Manager) onSelfTurnChange(agentID, sessionID string, running bool) {
	m.touch(agentID)
	m.BroadcastNotice(sessionID, "status", map[string]any{"running": running})
	if !running && m.store != nil && m.ctx != nil {
		go m.drainQueue(m.ctx, sessionID)
	}
}

// Running reports whether a turn is in progress (either prompted via the
// manager or started by the harness on its own).
func (m *Manager) Running(sessionID string) bool {
	if _, ok := m.claudeSubagentsRunning.Load(sessionID); ok {
		return true
	}
	m.mu.Lock()
	_, ok := m.turns[sessionID]
	m.mu.Unlock()
	if ok {
		return true
	}
	c, _ := m.selfTurnConn(sessionID)
	return c != nil
}

// BackgroundTasks lists the background tasks (Monitors, background shells,
// subagents) running in sessionID: they outlive its turn, so a thread with
// none running may still be at work.
func (m *Manager) BackgroundTasks(sessionID string) []BackgroundTask {
	m.mu.Lock()
	conns := make([]*harnessConn, 0, len(m.conns))
	for _, c := range m.conns {
		conns = append(conns, c)
	}
	m.mu.Unlock()
	for _, c := range conns {
		var acpIDs []string
		c.mu.Lock()
		for acpID, sid := range c.sessions {
			if sid == sessionID {
				acpIDs = append(acpIDs, acpID)
			}
		}
		c.mu.Unlock()
		for _, acpID := range acpIDs {
			if tasks := c.backgroundTaskList(acpID); len(tasks) > 0 {
				return tasks
			}
		}
	}
	return nil
}

// TurnUser returns who prompted the turn running in sessionID ("" when none runs).
func (m *Manager) TurnUser(sessionID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.turns[sessionID]; t != nil {
		return t.userID
	}
	return ""
}

// AgentDepth is the depth of the deepest turn the agent is running (0 if none).
func (m *Manager) AgentDepth(agentID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := 0
	for _, t := range m.turns {
		if t.agentID == agentID && t.depth > d {
			d = t.depth
		}
	}
	return d
}

// SessionDepth is the depth of sessionID's running turn, falling back to
// AgentDepth when sessionID is empty or not currently running.
func (m *Manager) SessionDepth(agentID, sessionID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sessionID != "" {
		if t, ok := m.turns[sessionID]; ok {
			return t.depth
		}
	}
	d := 0
	for _, t := range m.turns {
		if t.agentID == agentID && t.depth > d {
			d = t.depth
		}
	}
	return d
}

// HasBackgroundTasks reports whether a workspace is still needed after the turn.
func (m *Manager) HasBackgroundTasks(sessionID string) bool {
	return len(m.BackgroundTasks(sessionID)) > 0
}

// ActiveTurns returns the number of turns currently running across all agents.
func (m *Manager) ActiveTurns() int {
	m.mu.Lock()
	n := len(m.turns)
	conns := make([]*harnessConn, 0, len(m.conns))
	for _, c := range m.conns {
		conns = append(conns, c)
	}
	m.mu.Unlock()
	for _, c := range conns {
		if c.anySelfTurnRunning() {
			n++
		}
	}
	return n
}
