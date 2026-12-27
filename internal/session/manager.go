package session

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/memory"
	"github.com/gempir/agenthold/internal/push"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

// Errors.
var (
	ErrBusy              = errors.New("a turn is already running in this session")
	ErrNotFound          = errors.New("session not found")
	ErrReadOnly          = errors.New("this session is read-only")
	ErrEventNotFound     = errors.New("event not found")
	ErrNoTurn            = errors.New("no turn is running")
	ErrUnknownPermission = errors.New("permission request not found or already answered")
	errShuttingDown      = errors.New("the server is shutting down")
)

var errLoginNeeded = errors.New("the harness is not signed in: connect it under Settings → Provider logins and let the agent use your logins (Overview tab), or attach an API key secret and rebuild")

func authRequired(err error) bool {
	var re *acp.RequestError
	return errors.As(err, &re) && re.Code == -32000
}

// Timeouts of the harness protocol. A turn itself has none: it may run for
// hours, and the user can always cancel it.
var (
	// wakeTimeout bounds waking the sandbox (a cold boot under nested
	// virtualization is slow).
	wakeTimeout = 10 * time.Minute
	// loginsTimeout bounds preparing the account login.
	loginsTimeout = 2 * time.Minute
	// openTimeout bounds opening the harness stream to sandboxd.
	openTimeout = 2 * time.Minute
	// setupIdle is how long a setup request (initialize, authenticate,
	// session/new, load or resume) may go without the harness showing life
	// (an ACP message or a stderr line); setupCap bounds it in any case.
	setupIdle = 2 * time.Minute
	setupCap  = 15 * time.Minute
	// cancelGrace is how long a harness may take to end a turn after
	// session/cancel before the turn is ended without it.
	cancelGrace = 15 * time.Second
)

// HomeDir is the harness's working directory.
const HomeDir = "/home/agent"

// Waker returns the agent's tunnel session, starting the sandbox if needed.
// ctx says whether a turn asks (IsTurn).
type Waker func(ctx context.Context, agentID string, status func(string)) (*tunnel.Session, error)

type turnKey struct{}

// IsTurn reports whether a Waker is called for a turn (a message, a schedule,
// another agent) and not for a warm-up or a look at the harness.
func IsTurn(ctx context.Context) bool { return ctx.Value(turnKey{}) != nil }

// connKey identifies one live harness process inside an agent's sandbox. An
// agent can run more than one harness at once when a thread starts a sub-thread
// on another harness (for example Claude Code starting a Codex sub-thread in
// the same worktree).
type connKey struct {
	agentID string
	harness string
}

// Manager runs harness connections and sessions.
//
// One harness process (a harnessConn) serves all sessions of an agent on that
// harness. A failure of the process ends every turn on it; a harness that stops
// answering one turn's request ends only that turn while other turns use it,
// and is restarted once none does.
type Manager struct {
	Notifier push.Notifier
	store    *store.Store
	wake     Waker
	log      *log
	lg       *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu         sync.Mutex
	closing    bool                     // Close was called: no new turns or connections
	resumed    bool                     // ResumeInterrupted already ran
	conns      map[connKey]*harnessConn // by agent + harness id
	publishing map[string]chan struct{} // previous turn released but turn_end still being written
	turns      map[string]*turn         // by session id
	// starting serializes harness startup per agent+harness (a size-1 channel,
	// so a waiting turn can be cancelled).
	starting map[connKey]chan struct{}
	warming  map[string]bool
	activity func(agentID string)
	audit    *audit.Log
	tools    Tools
	// workspaces prepares where project threads work; nil: they work where
	// their cwd says.
	workspaces Workspaces
	logins     Logins
	clis       CLIs
	skills     Skills
	memories   *memory.Service
	resolver   Resolver
	versions   HarnessVersions
	catMu      sync.Mutex // serializes model catalog updates
	qmu        sync.Mutex // serializes queue enqueue/pop transitions
	probe      bool       // describe unknown models after turns (SetModelProbe)
	// commandsLogged: session id -> the slash commands last logged for it
	// (see publishCommands).
	commandsLogged         sync.Map
	claudeSubagentsRunning sync.Map // IDs of live read-only Claude Code transcripts

	// Resource pressure gating & preemption (optional; nil disables).
	resources         ResourceGuard
	watchingResources bool
	pauseSeq          uint64
	pauseCh           chan struct{}        // closed+replaced when a paused turn leaves the FIFO queue
	turnCh            chan struct{}        // closed+replaced when a turn is added
	lastResume        map[string]time.Time // node id -> last time a paused turn resumed
	preemptAfter      time.Duration        // 0 uses defaultPreemptAfter
	resumeStagger     time.Duration        // defaultResumeStagger unless resumeStaggerSet
	resumeStaggerSet  bool

	// Optional per-Manager overrides (tests); zero uses the package default.
	openTimeout       time.Duration
	setupIdle         time.Duration
	setupCap          time.Duration
	cancelGrace       time.Duration
	exitWait          time.Duration
	maxRetries        int             // <0 disables retries, 0 uses defaultMaxTurnRetries
	retryBackoffs     []time.Duration // nil uses defaultRetryBackoffs
	interruptedMaxAge time.Duration   // 0 uses defaultInterruptedMaxAge
}

func durOr(override, fallback time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	return fallback
}

func (m *Manager) openTimeoutDur() time.Duration { return durOr(m.openTimeout, openTimeout) }
func (m *Manager) setupIdleDur() time.Duration   { return durOr(m.setupIdle, setupIdle) }
func (m *Manager) setupCapDur() time.Duration    { return durOr(m.setupCap, setupCap) }
func (m *Manager) cancelGraceDur() time.Duration { return durOr(m.cancelGrace, cancelGrace) }
func (m *Manager) exitWaitDur() time.Duration    { return durOr(m.exitWait, exitWait) }

// Resolver resolves built-in and user-configured ACP Store / local ACP
// harnesses, installing Registry agents into the sandbox on demand.
type Resolver interface {
	AdapterFor(ctx context.Context, harnessID string) (*harness.Adapter, bool, error)
	Prepare(ctx context.Context, ad *harness.Adapter, ts *tunnel.Session, home string, cfg harness.Config, status func(string)) ([]string, map[string]string, error)
}

// SetResolver sets the custom harness resolver (ACP Store + local ACP commands).
func (m *Manager) SetResolver(r Resolver) { m.resolver = r }

// Logins supplies the account login of an agent's harness: files are written
// into the sandbox, the returned environment is added to the harness.
type Logins interface {
	Prepare(ctx context.Context, agent db.Agent, ts *tunnel.Session) (map[string]string, error)
}

// SetLogins sets the account logins provider.
func (m *Manager) SetLogins(l Logins) { m.logins = l }

// CLIs delivers org-configured CLI files, environment variables, and AGENTS.md hints.
type CLIs interface {
	Prepare(ctx context.Context, agent db.Agent, ts *tunnel.Session) error
	Env(ctx context.Context, agent db.Agent) map[string]string
	GuideSection(ctx context.Context, agent db.Agent) string
}

// SetCLIs sets the org CLI tools provider.
func (m *Manager) SetCLIs(c CLIs) { m.clis = c }

// Skills delivers global and tool-attached agent skills into sandboxes.
type Skills interface {
	Prepare(ctx context.Context, agent db.Agent, ts *tunnel.Session) error
	GuideSection() string
}

// SetSkills sets the global skills provider.
func (m *Manager) SetSkills(s Skills) { m.skills = s }

// SetMemories sets the memories service for rendering home MEMORY.md files.
func (m *Manager) SetMemories(mem *memory.Service) { m.memories = mem }

// NewManager returns a session manager. When wake is non-nil, turns that were
// running when a previous server process stopped are automatically resumed and
// retried; when wake is nil, call ResumeInterrupted after SetWaker.
func NewManager(st *store.Store, wake Waker, lg *slog.Logger) *Manager {
	if lg == nil {
		lg = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		store: st, wake: wake, log: newLog(st), lg: lg, ctx: ctx, cancel: cancel,
		conns: map[connKey]*harnessConn{}, turns: map[string]*turn{}, starting: map[connKey]chan struct{}{},
		warming: map[string]bool{}, pauseCh: make(chan struct{}), turnCh: make(chan struct{}),
		lastResume: map[string]time.Time{},
	}
	m.log.lg = lg
	if wake != nil {
		m.ResumeInterrupted()
	}
	go m.closeIdleSessionsLoop()
	return m
}

// sessionIdleClose is how long an ACP session may go without a turn before
// it is closed in its harness (session/close, where the harness offers it
// and can restore sessions); the next prompt resumes it. Claude Code keeps
// a process of about 220 MiB per session, which also works for about a
// minute after it starts: without this, every chat an agent ever had stays
// in its machine's memory until the harness restarts.
var sessionIdleClose = 3 * time.Minute

// harnessIdleClose is how long a completely idle harness process (no active
// turns, no background tasks, no self-turns) may stay resident before it is
// stopped to free its 200-500 MiB RAM inside the VM. The next prompt restarts
// it and resumes the session from disk.
var harnessIdleClose = 6 * time.Minute

// idleCheckEvery is how often idle sessions and harnesses are looked for.
var idleCheckEvery = time.Minute

func (m *Manager) closeIdleSessionsLoop() {
	t := time.NewTicker(idleCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-t.C:
			now := time.Now()
			m.closeIdleSessions(now)
			m.closeIdleHarnesses(now, harnessIdleClose, nil)
		}
	}
}

// ReclaimIdleHarnesses immediately stops idle harness processes belonging to
// agents matching filter (nil matches all agents) that have been idle for at
// least minIdle. Used by the host memory-pressure reclamation ladder before
// pausing active turns. Returns the number of harness processes stopped.
func (m *Manager) ReclaimIdleHarnesses(minIdle time.Duration, match func(agentID string) bool) int {
	return m.closeIdleHarnesses(time.Now(), minIdle, match)
}

func (m *Manager) closeIdleHarnesses(now time.Time, minIdle time.Duration, match func(agentID string) bool) int {
	if minIdle <= 0 {
		return 0
	}
	cutoff := now.Add(-minIdle)
	var idle []*harnessConn
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return 0
	}
	for _, c := range m.conns {
		if c.closed() || m.inUse(c) || c.probing.Load() {
			continue
		}
		if match != nil && !match(c.agentID) {
			continue
		}
		if c.lastActivityAt().After(cutoff) {
			continue
		}
		if c.working() {
			continue
		}
		idle = append(idle, c)
	}
	m.mu.Unlock()
	for _, c := range idle {
		c.close("the idle harness was stopped to free memory; the next message restarts it")
		m.lg.Info("harness: stopped idle harness process", "agent", c.agentID, "harness", c.adapter.ID, "idleFor", minIdle)
	}
	return len(idle)
}

// closeIdleSessions closes the sessions without a turn since sessionIdleClose
// before now.
func (m *Manager) closeIdleSessions(now time.Time) {
	type closing struct {
		c    *harnessConn
		s    idleSession
		done chan struct{}
	}
	var todo []closing
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return
	}
	for _, c := range m.conns {
		caps := c.init.AgentCapabilities
		if c.closed() || caps.SessionCapabilities.Close == nil || (caps.SessionCapabilities.Resume == nil && !caps.LoadSession) {
			continue
		}
		for _, s := range c.idleSessions(now.Add(-sessionIdleClose)) {
			if _, busy := m.turns[s.sessionID]; busy {
				continue
			}
			// Under m.mu: a turn that starts after this waits for the close.
			todo = append(todo, closing{c, s, c.beginClose(s.acpID)})
		}
	}
	m.mu.Unlock()
	for _, x := range todo {
		ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
		err := x.c.proto.CloseSession(ctx, x.s.acpID)
		cancel()
		x.c.endClose(x.s.acpID, x.done)
		if err != nil {
			m.lg.Warn("harness: closing an idle session failed", "agent", x.c.agentID, "session", x.s.sessionID, "err", err)
		} else {
			m.lg.Info("harness: closed an idle session; the next message resumes it", "agent", x.c.agentID, "session", x.s.sessionID, "idleFor", sessionIdleClose)
		}
	}
}

// Observe calls fn with every event appended to any session's log, after it
// is stored, in order per session. fn runs while the log is locked: it must
// return at once and never call back into the Manager (hand the event to a
// goroutine of its own).
func (m *Manager) Observe(fn func(sessionID string, ev Event)) {
	m.log.mu.Lock()
	defer m.log.mu.Unlock()
	m.log.observers = append(m.log.observers, fn)
}

// OnActivity is called with an agent id whenever a session is used.
func (m *Manager) OnActivity(fn func(agentID string)) { m.activity = fn }

func (m *Manager) touch(agentID string) {
	if m.activity != nil {
		m.activity(agentID)
	}
}

// Tools supplies the MCP servers a session gets.
type Tools interface {
	MCPServers(ctx context.Context, agentID, sessionID string, caps acp.McpCapabilities) ([]acp.McpServer, error)
}

// SetTools sets the tools provider.
func (m *Manager) SetTools(t Tools) { m.tools = t }

// Workspaces prepares the working directories of project threads.
type Workspaces interface {
	// Prepare makes sure the workspace of sess exists on the machine and
	// returns its working directory, relative to the home.
	Prepare(ctx context.Context, ts *tunnel.Session, sess db.AgentSession) (string, error)
}

// SetWorkspaces sets how project threads' workspaces are prepared.
func (m *Manager) SetWorkspaces(w Workspaces) { m.workspaces = w }

// SetWaker sets how agents are woken (the API provides it).
func (m *Manager) SetWaker(w Waker) { m.wake = w }

// Close stops all harness connections and waits for turns to end. Running
// turns are left open in their logs so the restarted server automatically
// retries them on startup.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closing = true // no turn or connection is added after this
	conns := make([]*harnessConn, 0, len(m.conns))
	for _, c := range m.conns {
		conns = append(conns, c)
	}
	m.mu.Unlock()
	for _, c := range conns {
		c.close("the server shut down during the turn")
	}
	m.cancel()
	m.wg.Wait()
	m.log.flushAll(context.Background())
}

// Wait blocks until running turns have finished (tests).
func (m *Manager) Wait() { m.wg.Wait() }

func (m *Manager) shuttingDown() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closing
}
