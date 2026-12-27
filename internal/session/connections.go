package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/guide"
	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/memory"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

// Restart stops the agent's harnesses so the next turn starts them with current
// settings (an account login changed). Running turns finish first.
func (m *Manager) Restart(agentID string) {
	m.mu.Lock()
	var idle []*harnessConn
	for k, c := range m.conns {
		if k.agentID != agentID {
			continue
		}
		if m.inUse(c) {
			c.stale, c.staleWhy = true, "the harness restarted to apply new settings"
		} else {
			idle = append(idle, c)
		}
	}
	m.mu.Unlock()
	for _, c := range idle {
		c.close("the harness restarted to apply new settings")
	}
}

// homeGuide is the file in an agent's home that guides threads outside any
// project (harnesses read the AGENTS.md of the directories above their
// working directory).
const homeGuide = "AGENTS.md"

// writeHomeGuide writes the user's home guide into the agent's home. A file
// the user or the agent wrote themselves (without agenthold's marker) stays.
func (m *Manager) writeHomeGuide(ctx context.Context, ts *tunnel.Session, sess db.AgentSession) error {
	want := guide.Render(guide.For(ctx, m.store, sess).Home, nil)
	ag, agErr := m.store.GetAgent(ctx, sess.AgentID)
	if m.clis != nil && agErr == nil {
		if sec := m.clis.GuideSection(ctx, ag); sec != "" {
			want = strings.TrimRight(want, "\n") + "\n\n" + sec + "\n"
		}
	}
	if m.skills != nil {
		if sec := m.skills.GuideSection(); sec != "" {
			want = strings.TrimRight(want, "\n") + "\n\n" + sec + "\n"
		}
	}
	if m.memories != nil {
		agentName := ""
		if agErr == nil {
			agentName = ag.Name
		}
		if memMD, err := m.memories.RenderMarkdown(ctx, "", "", sess.AgentID, agentName); err == nil {
			if err := ts.WriteFile(ctx, memory.FileName, 0o644, strings.NewReader(memMD)); err == nil {
				if !strings.Contains(want, "@"+memory.FileName) {
					want = strings.TrimRight(want, "\n") + "\n\n" + memory.GuideSection() + "\n"
				}
			}
		}
	}
	var have bytes.Buffer
	if err := ts.ReadFile(ctx, homeGuide, nil, &have); err == nil {
		if have.String() == want || !strings.Contains(have.String(), guide.Marker) {
			return nil
		}
	}
	return ts.WriteFile(ctx, homeGuide, 0o644, strings.NewReader(want))
}

// HarnessInfo is what the UI shows about an agent's harness.
type HarnessInfo struct {
	Connected   bool
	AgentName   string
	AgentVer    string
	LoadSession bool
	AuthMethods []acp.AuthMethod
	// UpdatePending: the process runs an older version than the selected one
	// and restarts on it once no turn uses it.
	UpdatePending bool
}

// Harness returns the agent's primary harness state, connecting if connect is set.
func (m *Manager) Harness(ctx context.Context, agentID string, connect bool) (HarnessInfo, error) {
	ag, err := m.store.GetAgent(ctx, agentID)
	if err != nil {
		return HarnessInfo{}, err
	}
	m.mu.Lock()
	c := m.conns[connKey{agentID: agentID, harness: ag.Harness}]
	m.mu.Unlock()
	if c == nil && connect {
		if c, err = m.connectionFor(ctx, agentID, ag.Harness, nil); err != nil {
			return HarnessInfo{}, err
		}
	}
	if c == nil {
		return HarnessInfo{}, nil
	}
	m.mu.Lock()
	pending := c.stale
	m.mu.Unlock()
	info := HarnessInfo{Connected: true, UpdatePending: pending, LoadSession: c.init.AgentCapabilities.LoadSession, AuthMethods: c.init.AuthMethods}
	if c.init.AgentInfo != nil {
		info.AgentName, info.AgentVer = c.init.AgentInfo.Name, c.init.AgentInfo.Version
	}
	if info.AgentVer == "" {
		info.AgentVer = c.version
	}
	return info, nil
}

// Disconnect stops all of an agent's harnesses (after settings changes, or when the sandbox sleeps).
func (m *Manager) Disconnect(agentID string) {
	m.mu.Lock()
	var cs []*harnessConn
	for k, c := range m.conns {
		if k.agentID == agentID {
			cs = append(cs, c)
		}
	}
	m.mu.Unlock()
	for _, c := range cs {
		c.closePermanent("the harness was stopped because the agent's sandbox is stopping or its settings changed")
	}
}

// warmTimeout bounds a background harness pre-warm.
var warmTimeout = time.Minute

// Warm starts an already-running agent's harness connection in the background
// so the process and ACP initialize (and any background binary warm-up) are
// already done before the first prompt arrives. It never wakes a sleeping
// sandbox and does not count as user activity.
func (m *Manager) Warm(agentID string) {
	m.mu.Lock()
	if m.closing || m.wake == nil || m.warming[agentID] {
		m.mu.Unlock()
		return
	}
	m.warming[agentID] = true
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		defer func() {
			m.mu.Lock()
			delete(m.warming, agentID)
			m.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(m.ctx, warmTimeout)
		defer cancel()
		ag, err := m.store.GetAgent(ctx, agentID)
		if err != nil {
			return
		}
		m.mu.Lock()
		if c := m.conns[connKey{agentID: agentID, harness: ag.Harness}]; c != nil && !c.closed() && !m.restartable(c) {
			m.mu.Unlock()
			return
		}
		m.mu.Unlock()
		sb, err := m.store.GetSandbox(ctx, agentID)
		if err != nil || sb.State != "running" {
			return
		}
		if m.resourcesElevated(ctx, agentID) {
			return
		}
		if _, err := m.connectionFor(ctx, agentID, ag.Harness, nil); err != nil && m.ctx.Err() == nil {
			m.lg.Debug("harness: background warm-up skipped", "agent", agentID, "err", err)
		}
	}()
}

// connectionFor returns the live connection for agentID running harnessID
// (empty = the agent's default harness), starting it if needed.
func (m *Manager) connectionFor(ctx context.Context, agentID, harnessID string, notice func(string)) (*harnessConn, error) {
	agent, err := m.store.GetAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	if harnessID == "" {
		harnessID = agent.Harness
	}
	key := connKey{agentID: agentID, harness: harnessID}

	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, errShuttingDown
	}
	if c := m.conns[key]; c != nil && !c.closed() && (c.ts == nil || !c.ts.Closed()) && !m.restartable(c) {
		m.mu.Unlock()
		return c, nil
	}
	lock := m.starting[key]
	if lock == nil {
		lock = make(chan struct{}, 1)
		m.starting[key] = lock
	}
	m.mu.Unlock()
	select {
	case lock <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-lock }()
	m.mu.Lock()
	var stale *harnessConn
	why := ""
	if c := m.conns[key]; c != nil && !c.closed() && (c.ts == nil || !c.ts.Closed()) {
		if !m.restartable(c) {
			m.mu.Unlock()
			return c, nil
		}
		stale, why = c, c.staleWhy
	}
	m.mu.Unlock()
	if stale != nil {
		stale.close(why)
	}

	// Reload agent in case settings changed while waiting for the startup lock.
	agent, err = m.store.GetAgent(ctx, agentID)
	if err != nil {
		return nil, err
	}
	var ad *harness.Adapter
	var ok bool
	if m.resolver != nil {
		ad, ok, err = m.resolver.AdapterFor(ctx, harnessID)
		if err != nil {
			return nil, err
		}
	} else {
		ad, ok = harness.Get(harnessID)
	}
	if !ok {
		return nil, &permanentError{fmt.Errorf("unknown harness %q", harnessID)}
	}
	status := func(msg string) {
		if notice != nil {
			notice(msg)
		}
	}
	began := time.Now()
	m.lg.Info("harness: starting "+ad.Name+"; waiting for the machine", "agent", agentID, "harness", ad.ID)
	wctx, wcancel := context.WithTimeout(ctx, wakeTimeout)
	ts, err := m.wake(wctx, agentID, status)
	wcancel()
	if err != nil {
		m.lg.Warn("harness: the machine is not reachable", "agent", agentID, "took", time.Since(began), "err", err)
		if ctx.Err() == nil && errors.Is(wctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("the agent's sandbox did not start within %s: %w", wakeTimeout, err)
		}
		return nil, err
	}
	// The default model goes into the environment only for the agent's own
	// harness, and only while the harness is not known to switch models
	// through its session config options.
	var cfg harness.Config
	if harnessID == agent.Harness {
		cfg.Model = agent.Model
		if c, ok, _ := m.Catalog(ctx, agentID); ok && c.Harness == ad.ID {
			if _, switches := c.ModelOption(); switches {
				cfg.Model = ""
			}
		}
	}
	home := sandboxHome(ctx, ts)
	cmd := ad.Command
	env := ad.Environment(cfg)
	if m.resolver != nil && (ad.Source == "registry" || ad.Source == "local") {
		cmd, env, err = m.resolver.Prepare(ctx, ad, ts, home, cfg, status)
		if err != nil {
			return nil, fmt.Errorf("prepare %s: %w", ad.Name, err)
		}
	}
	version, outdated := "", false
	if m.versions != nil && (ad.Package != "" || ad.Binary != "") {
		cmd, version, outdated = m.harnessCommand(ctx, ad, ts, home)
	}
	m.lg.Info("harness: machine reachable", "agent", agentID, "took", time.Since(began))
	if m.logins != nil {
		lbegan := time.Now()
		lctx, lcancel := context.WithTimeout(ctx, loginsTimeout)
		loginAgent := agent
		loginAgent.Harness = harnessID
		extra, err := m.logins.Prepare(lctx, loginAgent, ts)
		lcancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			m.lg.Warn("account login unavailable", "agent", agentID, "harness", harnessID, "err", err)
			status("The account login could not be prepared: " + err.Error())
		}
		for k, v := range extra {
			env[k] = v
		}
		m.lg.Info("harness: account login prepared", "agent", agentID, "harness", harnessID, "took", time.Since(lbegan))
	}
	if m.clis != nil {
		if err := m.clis.Prepare(ctx, agent, ts); err != nil {
			m.lg.Warn("cli tools prepare failed", "agent", agentID, "err", err)
		}
		for k, v := range m.clis.Env(ctx, agent) {
			env[k] = v
		}
	}
	if m.skills != nil {
		if err := m.skills.Prepare(ctx, agent, ts); err != nil {
			m.lg.Warn("skills prepare failed", "agent", agentID, "err", err)
		}
	}

	hc := newHarnessConn(m, agentID, ad, ts)
	hc.teamAgent = agent.Kind == "team" || agent.TeamID != ""
	hc.startModel = cfg.Model
	hc.home = home
	hc.command, hc.version = cmd, version
	spawned := time.Now()
	proc, err := m.open(ctx, hc, ts, cmd, env)
	if err != nil {
		m.lg.Warn("harness: could not start the process", "agent", agentID, "harness", ad.ID, "took", time.Since(spawned), "err", err)
		return nil, err
	}
	m.lg.Info("harness: process started", "agent", agentID, "harness", ad.ID, "command", strings.Join(cmd, " "), "took", time.Since(spawned))
	hc.start(proc, env)
	var init acp.InitializeResponse
	var initOpts []ConfigOption
	var initByModel map[string][]ConfigOption
	err = m.step(ctx, hc, "initialize", func(ctx context.Context) error {
		var err error
		init, initOpts, initByModel, err = hc.proto.Initialize(ctx)
		return err
	})
	if err != nil {
		var se *stoppedError
		var st *stepTimeout
		var re *acp.RequestError
		switch {
		case errors.As(err, &se):
			return nil, err // the harness ended; step waited for how
		case ctx.Err() != nil:
			hc.close("the turn was cancelled while the harness started")
			return nil, ctx.Err()
		case errors.As(err, &st):
			return nil, m.giveUp(nil, hc, st.msg)
		case errors.As(err, &re):
			hc.closePermanent(fmt.Sprintf("%s refused initialize: %v", ad.Name, err))
		default:
			hc.close(fmt.Sprintf("%s did not start: %v", ad.Name, err))
		}
		return nil, hc.failure()
	}
	hc.init = init
	if len(initOpts) > 0 {
		m.observeOptions(hc, "", initOpts, initByModel, true)
	}
	m.mu.Lock()
	if m.closing || hc.closed() {
		m.mu.Unlock()
		hc.close("the server shut down while the harness started")
		return nil, hc.failure()
	}
	m.conns[key] = hc
	m.mu.Unlock()
	if outdated {
		// Registered first, so the install can mark this process stale.
		go m.installHarness(agentID, ad, ts, home)
	}
	m.lg.Info("harness connected", "agent", agentID, "harness", ad.ID, "took", time.Since(began))
	return hc, nil
}

// open opens the harness stream. The stream lives as long as the harness,
// so it is opened with a context of its own, but ctx and openTimeout bound
// the opening (a remote node that hangs must not hold the agent's startup
// lock forever).
func (m *Manager) open(ctx context.Context, hc *harnessConn, ts *tunnel.Session, cmd []string, env map[string]string) (*tunnel.Process, error) {
	openLimit := m.openTimeoutDur()
	sctx, scancel := context.WithCancel(m.ctx)
	octx, ocancel := context.WithTimeout(ctx, openLimit)
	defer ocancel()
	detach := context.AfterFunc(octx, scancel)
	proc, err := ts.StartHarness(sctx, cmd, env, func(line string) {
		m.lg.Debug("harness stderr", "agent", hc.agentID, "line", line)
		hc.stderr(line)
	})
	detached := detach()
	if err == nil && !detached {
		_ = proc.Close() // opened just as the deadline or the cancel hit
		err = octx.Err()
	}
	if err != nil {
		scancel()
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(octx.Err(), context.DeadlineExceeded):
			return nil, fmt.Errorf("could not start %s: the sandbox did not open the harness within %s", hc.name, openLimit)
		}
		return nil, fmt.Errorf("could not start %s: %w", hc.name, err)
	}
	hc.mu.Lock()
	hc.stopStream = scancel
	hc.mu.Unlock()
	return proc, nil
}

// restartable reports whether c is stale and no turn uses it (m.mu held).
func (m *Manager) restartable(c *harnessConn) bool {
	return c.stale && !m.inUse(c)
}

func (m *Manager) dropConn(hc *harnessConn) {
	key := connKey{agentID: hc.agentID, harness: hc.adapter.ID}
	m.mu.Lock()
	if m.conns[key] == hc {
		delete(m.conns, key)
	}
	m.mu.Unlock()
}
