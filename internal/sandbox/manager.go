package sandbox

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	id2 "github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

// ErrConflict is returned when an operation is not allowed in the current phase.
var ErrConflict = errors.New("operation not allowed in the current state")

// ErrTemplate is returned when a template would be started, chatted with or
// scheduled. Templates are stopped machines that only exist to be cloned.
var ErrTemplate = errors.New("this machine is a template: it cannot be started, chatted with or scheduled. Clone it to get a machine, or convert it back to an agent")

// ErrCloneFailed is returned when a machine whose clone never finished is started.
var ErrCloneFailed = errors.New("this machine's clone did not finish: delete it and clone again")

// ErrNeedsReset is returned when a machine cannot be cloned because it has
// changes that only a system reset applies.
var ErrNeedsReset = errors.New("reset the system first: this machine has changes that only a system reset applies, and a clone would inherit them unapplied. Use Reset system (your home files are kept), then clone it")

// SpecFunc builds the sandbox spec for an agent.
type SpecFunc func(a db.Agent) Spec

// Tunnel is what the manager needs from the tunnel hub.
type Tunnel interface {
	// WaitConnected blocks until the agent's sandboxd is connected.
	WaitConnected(ctx context.Context, agentID string) error
	// Disconnect drops the agent's connection.
	Disconnect(agentID string)
}

// Options configures optional manager behavior.
type Options struct {
	// Tunnel, if set, makes "running" mean "sandboxd is connected".
	Tunnel Tunnel
	// TunnelPort is passed to sandboxes in their boot configuration.
	TunnelPort int
	// ConnectTimeout bounds how long a start waits for sandboxd. Default 60s.
	ConnectTimeout time.Duration
	// BootFiles returns extra files written into the sandbox before each start.
	BootFiles func(ctx context.Context, agentID string) (map[string][]byte, error)
	// PrepareLayers ensures any custom image layers required by agent are
	// present on nodeID before Create or Rebuild runs.
	PrepareLayers func(ctx context.Context, nodeID string, agent db.Agent) error
	// LastActivity, if set, describes what last happened for an agent since
	// a time (its activity log): a start that times out says why.
	LastActivity func(agentID string, since time.Time) string
}

// Backend is the lifecycle part of the node boundary. All calls carry a
// context and values so a remote node can implement it.
type Backend interface {
	Name(context.Context) (string, error)
	Create(context.Context, Spec) (ID, error)
	Start(context.Context, ID, Boot) error
	Stop(context.Context, ID) error
	Destroy(context.Context, ID, DestroyOpts) error
	Status(context.Context, ID) (Status, error)
	Rebuild(context.Context, ID, Spec) error
	Clone(context.Context, ID, Spec) (ID, error)
	Attach(context.Context, ID) error
	WaitConnected(context.Context, string) error
	Disconnect(context.Context, string) error
	SetTunnelToken(context.Context, string, string) error
}

type driverBackend struct {
	Driver
	tunnel Tunnel
}

func (d driverBackend) SetTunnelToken(context.Context, string, string) error { return nil }
func (d driverBackend) Name(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return d.Driver.Name(), nil
}

func (d driverBackend) Attach(ctx context.Context, id ID) error {
	if a, ok := d.Driver.(Attacher); ok {
		return a.Attach(ctx, id)
	}
	return ctx.Err()
}

func (d driverBackend) WaitConnected(ctx context.Context, id string) error {
	if d.tunnel != nil {
		return d.tunnel.WaitConnected(ctx, id)
	}
	return nil
}

func (d driverBackend) Disconnect(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d.tunnel != nil {
		d.tunnel.Disconnect(id)
	}
	return nil
}

// Manager drives agents' sandboxes through their lifecycle. Every operation
// first moves the persisted state with a guarded UPDATE (so concurrent requests
// cannot both win) and then performs the driver call in the background.
type Manager struct {
	store  *store.Store
	driver Backend
	spec   SpecFunc
	opts   Options
	log    *slog.Logger
	now    func() time.Time

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	locks  sync.Map // agent id -> *sync.Mutex

	mu        sync.Mutex
	listeners []func(agentID string, phase Phase)
	pending   map[string]bool // "op/agent" -> queued or running (backgroundOnce)
	busy      func(agentID string) bool
	revivals  map[string][]time.Time // agent id -> when Revive started it lately
	stops     map[string]int         // agent id -> how often Stop was accepted

	moves moveTable

	retries     sync.Map // agent id -> *reconcileRetry, the latest one pending
	retryDelays []time.Duration
}

// SetBusy sets how the manager asks whether an agent is working on a prompt.
// A clone refuses to stop a machine that is.
func (m *Manager) SetBusy(fn func(agentID string) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.busy = fn
}

func (m *Manager) isBusy(agentID string) bool {
	m.mu.Lock()
	fn := m.busy
	m.mu.Unlock()
	return fn != nil && fn(agentID)
}

// NewManager returns a manager. Call Close to wait for background operations.
func NewManager(st *store.Store, d Driver, spec SpecFunc, log *slog.Logger) *Manager {
	return NewManagerWithOptions(st, d, spec, Options{}, log)
}

// NewManagerWithOptions returns a manager with options.
func NewManagerWithOptions(st *store.Store, d Driver, spec SpecFunc, opts Options, log *slog.Logger) *Manager {
	return NewManagerWithNode(st, driverBackend{Driver: d, tunnel: opts.Tunnel}, spec, opts, log)
}

// NewManagerWithNode constructs a controller lifecycle manager backed by a node.
func NewManagerWithNode(st *store.Store, d Backend, spec SpecFunc, opts Options, log *slog.Logger) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	if log == nil {
		log = slog.Default()
	}
	if opts.ConnectTimeout == 0 {
		opts.ConnectTimeout = 60 * time.Second
	}
	return &Manager{store: st, driver: d, spec: spec, opts: opts, log: log, now: time.Now, ctx: ctx, cancel: cancel, retryDelays: reconcileRetryDelays}
}

// AuthenticateTunnel checks a sandboxd's boot token. Only sandboxes that are
// starting or running may connect.
func (m *Manager) AuthenticateTunnel(ctx context.Context, agentID, token string) error {
	sb, err := m.store.GetSandbox(ctx, agentID)
	if err != nil {
		return notFound(err)
	}
	if sb.BootTokenHash == "" || subtle.ConstantTimeCompare([]byte(sb.BootTokenHash), []byte(hashToken(token))) != 1 {
		return errors.New("invalid boot token")
	}
	switch Phase(sb.State) {
	case PhaseStarting, PhaseRunning:
		return nil
	}
	return fmt.Errorf("sandbox is %s", sb.State)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// boot starts a sandbox with a fresh token and waits for sandboxd.
func (m *Manager) boot(ctx context.Context, agentID string, id ID) error {
	token := id2.Random(32)
	if err := m.store.SetBootToken(ctx, db.SetBootTokenParams{BootTokenHash: hashToken(token), AgentID: agentID}); err != nil {
		return err
	}
	if err := m.driver.SetTunnelToken(ctx, agentID, hashToken(token)); err != nil {
		return err
	}
	began := time.Now()
	m.log.Info("wake: starting the machine", "agent", agentID)
	boot := Boot{AgentID: agentID, Token: token, TunnelPort: m.opts.TunnelPort}
	if a, err := m.store.GetAgent(ctx, agentID); err == nil {
		boot.Hostname = Hostname(a.Name)
	}
	if m.opts.BootFiles != nil {
		files, err := m.opts.BootFiles(ctx, agentID)
		if err != nil {
			return err
		}
		boot.Files = files
	}
	if err := m.driver.Start(ctx, id, boot); err != nil {
		m.log.Warn("wake: the machine did not start", "agent", agentID, "took", time.Since(began), "err", err)
		return err
	}
	m.log.Info("wake: machine started, waiting for sandboxd", "agent", agentID, "took", time.Since(began))
	if st, err := m.driver.Status(ctx, id); err == nil && st.Subnet.IsValid() {
		if err := m.store.SetSandboxSubnet(ctx, db.SetSandboxSubnetParams{Subnet: st.Subnet.String(), AgentID: agentID}); err != nil {
			return err
		}
		m.notify(agentID, PhaseStarting)
	}
	{
		wctx, cancel := context.WithTimeout(ctx, m.opts.ConnectTimeout)
		defer cancel()
		if err := m.driver.WaitConnected(wctx, agentID); err != nil {
			st, _ := m.driver.Status(ctx, id)
			detail := ""
			if st.State != StateRunning {
				detail = fmt.Sprintf(" (sandbox %s %s)", st.State, st.Detail)
			}
			if m.opts.LastActivity != nil {
				if last := m.opts.LastActivity(agentID, began); last != "" {
					detail += "; last: " + last
				}
			}
			return fmt.Errorf("sandboxd did not connect within %s%s: %w", m.opts.ConnectTimeout, detail, err)
		}
	}
	m.log.Info("wake: sandboxd connected", "agent", agentID, "took", time.Since(began))
	m.set(agentID, PhaseRunning, "")
	return nil
}

// OnChange registers a callback for phase changes (used for live UI updates
// and, later, waking agents).
func (m *Manager) OnChange(fn func(agentID string, phase Phase)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listeners = append(m.listeners, fn)
}

func (m *Manager) notify(agentID string, p Phase) {
	m.mu.Lock()
	ls := append([]func(string, Phase){}, m.listeners...)
	m.mu.Unlock()
	for _, fn := range ls {
		fn(agentID, p)
	}
}

// Close cancels running operations and waits for them to return. An
// interrupted operation keeps its transient phase (see background); Reconcile
// resumes it, or fails it with a reason, at the next start.
func (m *Manager) Close() {
	m.cancel()
	m.wg.Wait()
}

// Wait blocks until all background operations have finished (tests).
func (m *Manager) Wait() { m.wg.Wait() }

func (m *Manager) lock(agentID string) func() {
	v, _ := m.locks.LoadOrStore(agentID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (m *Manager) transition(ctx context.Context, agentID string, from []Phase, to Phase) error {
	n, err := m.store.TransitionSandbox(ctx, db.TransitionSandboxParams{
		ToState: string(to), Error: "", Now: m.now().Unix(), AgentID: agentID, FromStates: phases(from),
	})
	if err != nil {
		return err
	}
	if n == 0 {
		if _, err := m.store.GetSandbox(ctx, agentID); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return ErrConflict
	}
	m.notify(agentID, to)
	return nil
}

func (m *Manager) set(agentID string, p Phase, errMsg string) {
	if p == PhaseError {
		_ = m.driver.SetTunnelToken(m.ctx, agentID, "")
	}
	if err := m.store.SetSandboxState(m.ctx, db.SetSandboxStateParams{
		State: string(p), Error: errMsg, StateChangedAt: m.now().Unix(), AgentID: agentID,
	}); err != nil {
		m.log.Error("persist sandbox state", "agent", agentID, "state", p, "err", err)
	}
	m.notify(agentID, p)
}

// background runs fn for agentID, serialized with other operations on the same agent.
func (m *Manager) background(agentID, op string, fn func(ctx context.Context) error) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		unlock := m.lock(agentID)
		defer unlock()
		ctx, cancel := context.WithTimeout(m.ctx, 15*time.Minute)
		defer cancel()
		if err := fn(ctx); err != nil {
			if m.ctx.Err() != nil {
				// The server is shutting down: not the sandbox's fault either.
				m.log.Warn("sandbox operation interrupted by shutdown", "agent", agentID, "op", op, "err", err)
				return
			}
			if errors.Is(err, ErrUnreachable) {
				// Not the sandbox's fault: keep the transient phase, which
				// ReconcileNode resolves when the node reconnects.
				m.log.Warn("sandbox operation interrupted: node unreachable", "agent", agentID, "op", op, "err", err)
				return
			}
			m.log.Warn("sandbox operation failed", "agent", agentID, "op", op, "err", err)
			m.set(agentID, PhaseError, fmt.Sprintf("%s failed: %v", op, err))
		}
	}()
}

// backgroundOnce is background unless the same operation for the agent is
// already queued or running: two reconciles (for example two connects of the
// same edge node) must not queue two jobs for one clone.
func (m *Manager) backgroundOnce(agentID, op string, fn func(ctx context.Context) error) {
	key := op + "/" + agentID
	m.mu.Lock()
	if m.pending[key] {
		m.mu.Unlock()
		return
	}
	if m.pending == nil {
		m.pending = map[string]bool{}
	}
	m.pending[key] = true
	m.mu.Unlock()
	m.background(agentID, op, func(ctx context.Context) error {
		defer func() {
			m.mu.Lock()
			delete(m.pending, key)
			m.mu.Unlock()
		}()
		return fn(ctx)
	})
}

// SpecJSON is the canonical form of a spec, stored to detect pending rebuilds.
func SpecJSON(s Spec) string {
	b, _ := json.Marshal(struct {
		Image     string
		Layers    []string `json:",omitempty"`
		Resources Resources
		Env       map[string]string `json:",omitempty"`
	}{s.Image, s.Layers, s.Resources, s.Env})
	return string(b)
}

// NeedsRebuild reports whether the agent's settings differ from what its
// sandbox was built with.
func (m *Manager) NeedsRebuild(a db.Agent, sb db.Sandbox) bool {
	return sb.AppliedSpec != "" && sb.AppliedSpec != SpecJSON(m.spec(a))
}

// Provision creates the sandbox row for a new agent (inside the caller's
// transaction q) and returns a function that starts provisioning; call it
// after the transaction commits.
func (m *Manager) Provision(ctx context.Context, q *db.Queries, agentID string) (start func(), err error) {
	place, err := m.PlaceNew(ctx, PlaceRequest{})
	if err != nil {
		return nil, err
	}
	return m.ProvisionAt(ctx, q, agentID, place)
}

// PlaceNew decides where a new agent goes: the node req names (it has to exist,
// be connected and have the memory), or the best node when req names none.
// It queries the store, so call it before the transaction that ProvisionAt
// runs in.
func (m *Manager) PlaceNew(ctx context.Context, req PlaceRequest) (place Placement, err error) {
	if req.NodeID != "" || len(req.AllowedArches) > 0 || req.DiskGB > 0 {
		if p, ok := m.driver.(NodePlacer); ok {
			return p.PlaceOn(ctx, req)
		}
	}
	if req.NodeID == "" && len(req.AllowedArches) == 0 {
		if p, ok := m.driver.(Placer); ok {
			return p.Place(ctx)
		}
	}
	// A single in-process node is the built-in node and nothing else.
	if req.NodeID != "" && req.NodeID != LocalNodeID {
		return Placement{}, fmt.Errorf("%w %q", ErrUnknownNode, req.NodeID)
	}
	place.Driver, err = m.driver.Name(ctx)
	return place, err
}

// ProvisionAt is Provision for a placement PlaceNew decided.
func (m *Manager) ProvisionAt(ctx context.Context, q *db.Queries, agentID string, place Placement) (start func(), err error) {
	if err := q.CreateSandbox(ctx, db.CreateSandboxParams{
		AgentID: agentID, NodeID: place.NodeID, Driver: place.Driver, State: string(PhaseCreating), StateChangedAt: m.now().Unix(),
	}); err != nil {
		return nil, err
	}
	return func() { m.background(agentID, "create", m.create(agentID)) }, nil
}

func (m *Manager) create(agentID string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		// The job may have been queued from a stale snapshot (Reconcile): only
		// a sandbox that is still waiting for its first creation is created.
		sb, err := m.store.GetSandbox(ctx, agentID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		if Phase(sb.State) != PhaseCreating || sb.DriverID != "" {
			return nil
		}
		a, err := m.store.GetAgent(ctx, agentID)
		if err != nil {
			return err
		}
		if m.opts.PrepareLayers != nil {
			if err := m.opts.PrepareLayers(ctx, sb.NodeID, a); err != nil {
				return err
			}
		}
		spec := m.spec(a)
		id, err := m.driver.Create(ctx, spec)
		if err != nil {
			return err
		}
		if err := m.store.SetSandboxBuilt(ctx, db.SetSandboxBuiltParams{DriverID: string(id), AppliedSpec: SpecJSON(spec), AgentID: agentID}); err != nil {
			return err
		}
		m.set(agentID, PhaseStarting, "")
		return m.boot(ctx, agentID, id)
	}
}

// ProvisionClone creates the sandbox row of a clone of srcID (inside the
// caller's transaction q, which also inserts the clone's agent row with
// cloned_from = srcID) and returns a function that starts the clone; call it
// after the transaction commits.
//
// The source is moved to stopping, which keeps every other operation off it
// while its disks are copied, and remembers whether to boot it again. A clone
// lives on the node of its source: disks never leave their node.
//
// The caller checks Reachable(srcID) first: it queries the store, which must
// not be done from inside the transaction.
func (m *Manager) ProvisionClone(ctx context.Context, q *db.Queries, srcID, dstID string) (start func(), err error) {
	src, err := q.GetSandbox(ctx, srcID)
	if err != nil {
		return nil, notFound(err)
	}
	if src.DriverID == "" {
		return nil, ErrConflict
	}
	// Each guarded update is atomic, so the phase we left is the one we saw.
	moved, wasRunning := false, false
	for _, from := range []Phase{PhaseRunning, PhaseSleeping} {
		n, err := q.TransitionSandbox(ctx, db.TransitionSandboxParams{
			ToState: string(PhaseStopping), Now: m.now().Unix(), AgentID: srcID, FromStates: phases([]Phase{from}),
		})
		if err != nil {
			return nil, err
		}
		if n > 0 {
			moved, wasRunning = true, from == PhaseRunning
			break
		}
	}
	if !moved {
		return nil, ErrConflict
	}
	resume := int64(0)
	if wasRunning {
		resume = 1
	}
	if err := q.SetSandboxResume(ctx, db.SetSandboxResumeParams{Resume: resume, AgentID: srcID}); err != nil {
		return nil, err
	}
	if err := q.CreateSandbox(ctx, db.CreateSandboxParams{
		AgentID: dstID, NodeID: src.NodeID, Driver: src.Driver, State: string(PhaseCreating), StateChangedAt: m.now().Unix(),
	}); err != nil {
		return nil, err
	}
	return func() {
		m.notify(srcID, PhaseStopping)
		m.backgroundOnce(dstID, "clone", m.clone(dstID, srcID))
	}, nil
}

// CheckCloneable refuses to clone a machine with changes pending (a clone
// copies the system disk as it is). The base image does not matter: a clone
// stays on its source's base, which stays on the node while any machine uses
// it, and the node's own sandboxd (delivered at every boot) resets the copy's
// identity whatever that base contains. Only a pre-G1 edge node, which has no
// delivered sandboxd, still reports an older base; such a clone is refused.
func (m *Manager) CheckCloneable(ctx context.Context, agentID string) error {
	sb, err := m.store.GetSandbox(ctx, agentID)
	if err != nil {
		return notFound(err)
	}
	a, err := m.store.GetAgent(ctx, agentID)
	if err != nil {
		return notFound(err)
	}
	if m.NeedsRebuild(a, sb) {
		return ErrNeedsReset
	}
	if sb.DriverID == "" {
		return ErrConflict
	}
	return nil
}

// holdEnd says in what state a clone job leaves its source.
type holdEnd int

const (
	holdUntouched holdEnd = iota // the job never stopped it
	holdStopped                  // stopped for the copy
	holdStuck                    // could not be stopped
)

// clone copies the disks of the clone's source into the new sandbox. It is
// resumable and idempotent: Reconcile runs it again after a restart, and two
// queued jobs for one clone are harmless, because everything is decided from
// the rows as they are once the job holds the locks.
func (m *Manager) clone(dstID, srcID string) func(ctx context.Context) error {
	return func(ctx context.Context) (err error) {
		unlock := m.lock(srcID)
		defer unlock()
		dsb, err := m.store.GetSandbox(ctx, dstID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			m.abandonSource(ctx, srcID) // deleted before the copy began
			return nil
		case err != nil:
			return err
		case Phase(dsb.State) == PhaseDestroying:
			m.abandonSource(ctx, srcID)
			return nil
		case Phase(dsb.State) != PhaseCreating || dsb.DriverID != "":
			return nil // done by an earlier job
		}
		dst, err := m.store.GetAgent(ctx, dstID)
		if err != nil {
			return err
		}
		src, err := m.store.GetSandbox(ctx, srcID)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("the source machine was deleted")
		} else if err != nil {
			return err
		}
		if Phase(src.State) != PhaseStopping {
			// Not held for this copy any more: do not touch it.
			return errors.New("the source machine changed while the clone was waiting; delete this clone and clone again")
		}
		end := holdUntouched
		defer func() {
			if errors.Is(err, ErrUnreachable) || m.ctx.Err() != nil {
				return // the node or the server returns, and Reconcile runs the clone again
			}
			m.releaseSource(srcID, ID(src.DriverID), end)
		}()
		if src.DriverID == "" {
			return errors.New("the source machine has no sandbox to clone")
		}
		// A turn that began between the API's check and the source leaving
		// running would be killed by the stop below.
		if m.isBusy(srcID) {
			return errors.New("the source machine started working on a prompt; clone it again when it is idle")
		}
		// Normally stopped already; not when the server restarted mid-clone.
		end = holdStuck
		if err = m.driver.Stop(ctx, ID(src.DriverID)); err != nil {
			return fmt.Errorf("stop the source: %w", err)
		}
		end = holdStopped
		m.disconnect(srcID)
		spec := m.spec(dst)
		id, err := m.driver.Clone(ctx, ID(src.DriverID), spec)
		if err != nil {
			return err
		}
		// The overlay and base of the clone are the source's, so is what it
		// was built from: needsRebuild stays truthful.
		applied := src.AppliedSpec
		if applied == "" {
			applied = SpecJSON(spec)
		}
		if err = m.store.SetSandboxBuilt(ctx, db.SetSandboxBuiltParams{DriverID: string(id), AppliedSpec: applied, AgentID: dstID}); err != nil {
			// Nothing refers to the copy: remove it rather than leak its disks.
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			if derr := m.driver.Destroy(cctx, id, DestroyOpts{}); derr != nil {
				m.log.Warn("remove unrecorded clone", "agent", dstID, "err", derr)
			}
			return err
		}
		// Not m.set: a destroy that arrived meanwhile wins.
		if err = m.transition(ctx, dstID, []Phase{PhaseCreating}, PhaseSleeping); errors.Is(err, ErrConflict) {
			err = nil
		}
		return err
	}
}

// abandonSource ends the hold of a clone that will never run (its destination
// is gone). The caller holds the source's lock.
func (m *Manager) abandonSource(ctx context.Context, srcID string) {
	sb, err := m.store.GetSandbox(ctx, srcID)
	if err != nil || Phase(sb.State) != PhaseStopping || sb.DriverID == "" {
		return
	}
	end := holdStuck
	// It may still be running (the server died before the job stopped it).
	if m.driver.Stop(ctx, ID(sb.DriverID)) == nil {
		end = holdStopped
		m.disconnect(srcID)
	}
	m.releaseSource(srcID, ID(sb.DriverID), end)
}

// releaseSource ends the hold a clone has on its source: it is booted again if
// it was running before, otherwise it goes back to sleep. A source that could
// not be stopped is an error, not asleep. One the job never touched is simply
// running again.
func (m *Manager) releaseSource(srcID string, driverID ID, end holdEnd) {
	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Minute)
	defer cancel()
	sb, err := m.store.GetSandbox(ctx, srcID)
	if err != nil || Phase(sb.State) != PhaseStopping {
		return // deleted, or resolved by someone else
	}
	if err := m.store.SetSandboxResume(ctx, db.SetSandboxResumeParams{AgentID: srcID}); err != nil {
		m.log.Error("clear resume", "agent", srcID, "err", err)
	}
	switch {
	case end == holdStuck:
		m.set(srcID, PhaseError, "could not stop the machine to clone it")
	case sb.Resume == 0:
		_ = m.transition(ctx, srcID, []Phase{PhaseStopping}, PhaseSleeping)
	case end == holdUntouched:
		_ = m.transition(ctx, srcID, []Phase{PhaseStopping}, PhaseRunning)
	default:
		if err := m.transition(ctx, srcID, []Phase{PhaseStopping}, PhaseStarting); err != nil {
			return
		}
		if err := m.boot(ctx, srcID, driverID); err != nil && !errors.Is(err, ErrUnreachable) {
			m.log.Warn("start after clone failed", "agent", srcID, "err", err)
			m.set(srcID, PhaseError, fmt.Sprintf("start failed after cloning: %v", err))
		}
	}
}

func (m *Manager) driverID(ctx context.Context, agentID string) (ID, error) {
	sb, err := m.store.GetSandbox(ctx, agentID)
	if err != nil {
		return "", err
	}
	if sb.DriverID == "" {
		return "", errors.New("sandbox was never created")
	}
	return ID(sb.DriverID), nil
}

// Reachable returns an error wrapping ErrUnreachable when the agent's node is
// disconnected. Lifecycle operations check it first so they fail fast.
func (m *Manager) Reachable(ctx context.Context, agentID string) error {
	if r, ok := m.driver.(Reachability); ok {
		return r.Reachable(ctx, agentID)
	}
	return nil
}

// Start wakes a sleeping sandbox (or retries one in error).
func (m *Manager) Start(ctx context.Context, agentID string) error {
	if m.Moving(agentID) {
		return ErrMoving
	}
	sb, err := m.store.GetSandbox(ctx, agentID)
	if err != nil {
		return notFound(err)
	}
	if err := m.Reachable(ctx, agentID); err != nil {
		return err
	}
	a, err := m.store.GetAgent(ctx, agentID)
	if err != nil {
		return notFound(err)
	}
	if a.IsTemplate == 1 {
		return ErrTemplate
	}
	if sb.State == string(PhaseError) && sb.DriverID == "" && a.ClonedFrom != "" {
		return ErrCloneFailed
	}
	if sb.State == string(PhaseError) && sb.DriverID == "" {
		// Creation failed before the driver produced a sandbox: retry it.
		if err := m.transition(ctx, agentID, []Phase{PhaseError}, PhaseCreating); err != nil {
			return err
		}
		m.background(agentID, "create", m.create(agentID))
		return nil
	}
	if err := m.transition(ctx, agentID, startFrom, PhaseStarting); err != nil {
		return err
	}
	m.background(agentID, "start", func(ctx context.Context) error {
		id, err := m.driverID(ctx, agentID)
		if err != nil {
			return err
		}
		return m.boot(ctx, agentID, id)
	})
	return nil
}

// Stop puts a sandbox to sleep; its disk is kept.
func (m *Manager) Stop(ctx context.Context, agentID string) error {
	if m.Moving(agentID) {
		return ErrMoving
	}
	if err := m.Reachable(ctx, agentID); err != nil {
		return err
	}
	if err := m.transition(ctx, agentID, stopFrom, PhaseStopping); err != nil {
		return err
	}
	m.mu.Lock()
	if m.stops == nil {
		m.stops = map[string]int{}
	}
	m.stops[agentID]++
	m.mu.Unlock()
	m.background(agentID, "stop", func(ctx context.Context) error {
		id, err := m.driverID(ctx, agentID)
		if err != nil {
			return err
		}
		if err := m.driver.Stop(ctx, id); err != nil {
			return err
		}
		m.disconnect(agentID)
		m.set(agentID, PhaseSleeping, "")
		return nil
	})
	return nil
}

// Stops counts the stops accepted for the agent (since the server started), so
// that a waiting start can tell whether somebody stopped the machine since. A
// machine stopped for a copy or a move does not count.
func (m *Manager) Stops(agentID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stops[agentID]
}

// Rebuild recreates the sandbox from the agent's current settings, keeping the
// home volume. A running sandbox is started again afterwards.
func (m *Manager) Rebuild(ctx context.Context, agentID string) error {
	if m.Moving(agentID) {
		return ErrMoving
	}
	sb, err := m.store.GetSandbox(ctx, agentID)
	if err != nil {
		return notFound(err)
	}
	wasRunning := sb.State == string(PhaseRunning)
	if err := m.Reachable(ctx, agentID); err != nil {
		return err
	}
	if err := m.transition(ctx, agentID, rebuildFrom, PhaseRebuilding); err != nil {
		return err
	}
	m.background(agentID, "reset system", func(ctx context.Context) error {
		a, err := m.store.GetAgent(ctx, agentID)
		if err != nil {
			return err
		}
		spec := m.spec(a)
		sb, err := m.store.GetSandbox(ctx, agentID)
		if err != nil {
			return err
		}
		if m.opts.PrepareLayers != nil {
			if err := m.opts.PrepareLayers(ctx, sb.NodeID, a); err != nil {
				return err
			}
		}
		id := ID(sb.DriverID)
		if id == "" {
			if id, err = m.driver.Create(ctx, spec); err != nil {
				return err
			}
		} else if err := m.driver.Rebuild(ctx, id, spec); err != nil {
			return err
		}
		if err := m.store.SetSandboxBuilt(ctx, db.SetSandboxBuiltParams{DriverID: string(id), AppliedSpec: SpecJSON(spec), AgentID: agentID}); err != nil {
			return err
		}
		if !wasRunning {
			m.set(agentID, PhaseSleeping, "")
			return nil
		}
		m.set(agentID, PhaseStarting, "")
		return m.boot(ctx, agentID, id)
	})
	return nil
}

func (m *Manager) disconnect(agentID string) {
	_ = m.driver.SetTunnelToken(m.ctx, agentID, "")
	_ = m.driver.Disconnect(m.ctx, agentID)
}

// Destroy removes the sandbox, its home volume and finally the agent row.
func (m *Manager) Destroy(ctx context.Context, agentID string) error {
	if err := m.Reachable(ctx, agentID); err != nil {
		return err
	}
	if err := m.transition(ctx, agentID, destroyFrom, PhaseDestroying); err != nil {
		return err
	}
	m.background(agentID, "destroy", m.destroy(agentID))
	return nil
}

func (m *Manager) destroy(agentID string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		sb, err := m.store.GetSandbox(ctx, agentID)
		if err != nil {
			return err
		}
		if sb.DriverID != "" {
			if err := m.driver.Destroy(ctx, ID(sb.DriverID), DestroyOpts{}); err != nil {
				return err
			}
		} else if err := m.driver.Destroy(ctx, ID(agentID), DestroyOpts{}); err != nil && !errors.Is(err, ErrNotFound) {
			// No sandbox was recorded, but an interrupted clone or creation
			// may have left disks under the agent's id (drivers name their
			// sandbox after the agent).
			return err
		}
		m.disconnect(agentID)
		if err := m.store.Tx(ctx, func(q *db.Queries) error { return store.RemoveAgent(ctx, q, agentID) }); err != nil {
			return err
		}
		m.store.PurgeDeleted()
		m.locks.Delete(agentID)
		m.mu.Lock()
		delete(m.revivals, agentID)
		delete(m.stops, agentID)
		m.mu.Unlock()
		m.notify(agentID, PhaseDestroying)
		return nil
	}
}

// Reconcile aligns persisted state with the driver after a (re)start of the
// server: interrupted operations are resolved from what actually exists.
func (m *Manager) Reconcile(ctx context.Context) error {
	sbs, err := m.store.ListSandboxes(ctx)
	if err != nil {
		return err
	}
	return m.reconcile(ctx, sbs)
}

// ReconcileNode aligns the sandboxes of one node after it (re)connected.
func (m *Manager) ReconcileNode(ctx context.Context, nodeID string) error {
	sbs, err := m.store.ListNodeSandboxes(ctx, nodeID)
	if err != nil {
		return err
	}
	return m.reconcile(ctx, sbs)
}

// pendingClones finds the clones a restart interrupted before their disks
// existed, and the sources they hold (by id).
func (m *Manager) pendingClones(ctx context.Context, sbs []db.Sandbox) (clones map[string]string, held map[string]bool, err error) {
	clones, held = map[string]string{}, map[string]bool{}
	for _, sb := range sbs {
		if Phase(sb.State) != PhaseCreating || sb.DriverID != "" {
			continue
		}
		a, err := m.store.GetAgent(ctx, sb.AgentID)
		if err != nil {
			return nil, nil, err
		}
		if a.ClonedFrom != "" {
			clones[sb.AgentID], held[a.ClonedFrom] = a.ClonedFrom, true
		}
	}
	return clones, held, nil
}

func (m *Manager) reconcile(ctx context.Context, sbs []db.Sandbox) error {
	clones, held, err := m.pendingClones(ctx, sbs)
	if err != nil {
		return err
	}
	var failed []*reconcileRetry
	defer func() { m.retryReconcile(failed) }()
	for _, sb := range sbs {
		m.retries.Delete(sb.AgentID) // this reconcile replaces an earlier one's
		if err := m.Reachable(ctx, sb.AgentID); err != nil {
			// Reconciled by ReconcileNode once the node connects.
			continue
		}
		if held[sb.AgentID] {
			continue // the clone job started below releases its source
		}
		if m.Moving(sb.AgentID) {
			continue // the move job resolves its hold
		}
		phase := Phase(sb.State)
		// Keep a stopped-for-clone marker until the driver reports the
		// machine state. A disconnected node may need a later reconcile.
		resume := sb.Resume == 1
		if resume && (phase != PhaseStopping || sb.DriverID == "") {
			if err := m.store.SetSandboxResume(ctx, db.SetSandboxResumeParams{AgentID: sb.AgentID}); err != nil {
				return err
			}
		}
		if phase == PhaseRunning || phase == PhaseStarting {
			if err := m.driver.SetTunnelToken(ctx, sb.AgentID, sb.BootTokenHash); err != nil {
				return err
			}
		}
		switch {
		case phase == PhaseDestroying:
			m.background(sb.AgentID, "destroy", m.destroy(sb.AgentID))
			continue
		case sb.DriverID == "":
			switch {
			case clones[sb.AgentID] != "":
				m.backgroundOnce(sb.AgentID, "clone", m.clone(sb.AgentID, clones[sb.AgentID]))
			case phase == PhaseCreating:
				m.backgroundOnce(sb.AgentID, "create", m.create(sb.AgentID))
			}
			continue
		}
		if err := m.resolve(ctx, &sb, resume); err != nil {
			m.log.Warn("reconcile: not resolved yet", "agent", sb.AgentID, "err", err)
			if !errors.Is(err, ErrUnreachable) { // else ReconcileNode runs when the node returns
				failed = append(failed, m.newRetry(sb, resume))
			}
		}
	}
	return nil
}

// resolve aligns one sandbox with what its driver reports. sb is the row it
// decides from; a row that has moved on since is left alone. An error means
// that it is worth trying again (sb then holds what was persisted so far).
func (m *Manager) resolve(ctx context.Context, sb *db.Sandbox, resume bool) error {
	phase := Phase(sb.State)
	st, err := m.driver.Status(ctx, ID(sb.DriverID))
	if err != nil {
		// A busy host can keep a healthy VM from answering in time, and until
		// it is attached the new firewall drops all its traffic. Attach does
		// not ask the VM: the driver itself verifies that the sandbox's own
		// process is running, and does nothing if it is not.
		if phase == PhaseRunning && !errors.Is(err, ErrUnreachable) {
			if aerr := m.driver.Attach(ctx, ID(sb.DriverID)); aerr != nil {
				err = errors.Join(err, fmt.Errorf("reattach: %w", aerr))
			}
		}
		return fmt.Errorf("status: %w", err)
	}
	var actual Phase
	var attachErr error
	msg := ""
	switch st.State {
	case StateRunning:
		actual = PhaseRunning
		// A recreated server container is not on the agent's network yet.
		if err := m.driver.Attach(ctx, ID(sb.DriverID)); err != nil {
			attachErr = fmt.Errorf("reattach: %w", err)
		}
	case StateCreated, StateStopped:
		actual = PhaseSleeping
	case StateMissing:
		actual, msg = PhaseError, "sandbox no longer exists on the node; reset the system to recreate it"
	}
	if actual == phase && (phase != PhaseError || sb.Error != "") {
		return attachErr
	}
	if phase == PhaseError && actual != PhaseError {
		return attachErr // keep the error visible until someone acts on it
	}
	now := m.now().Unix()
	params := db.TransitionSandboxParams{
		ToState: string(actual), Error: msg, Now: now, AgentID: sb.AgentID, FromStates: []string{sb.State},
	}
	var n int64
	if resume && phase == PhaseStopping {
		err = m.store.Tx(ctx, func(q *db.Queries) error {
			var transitionErr error
			n, transitionErr = q.TransitionSandbox(ctx, params)
			if transitionErr != nil || n == 0 {
				return transitionErr
			}
			return q.SetSandboxResume(ctx, db.SetSandboxResumeParams{AgentID: sb.AgentID})
		})
	} else {
		n, err = m.store.TransitionSandbox(ctx, params)
	}
	if err != nil {
		return errors.Join(attachErr, fmt.Errorf("persist state: %w", err))
	}
	if n == 0 {
		return nil // an operation has moved it on meanwhile
	}
	m.log.Info("reconcile", "agent", sb.AgentID, "persisted", phase, "actual", actual)
	sb.State, sb.Error, sb.StateChangedAt = string(actual), msg, now
	if actual == PhaseError {
		_ = m.driver.SetTunnelToken(ctx, sb.AgentID, "")
	}
	m.notify(sb.AgentID, actual)
	if resume && phase == PhaseStopping && actual == PhaseSleeping {
		// It was stopped for a clone that has finished (or is gone): boot it again.
		if err := m.Start(ctx, sb.AgentID); err != nil {
			m.log.Warn("reconcile: start after clone", "agent", sb.AgentID, "err", err)
		}
	}
	return attachErr
}

// reconcileRetryDelays are the waits before each further try to resolve a
// sandbox that Reconcile could not: about three minutes in all.
var reconcileRetryDelays = []time.Duration{
	time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, time.Minute, time.Minute,
}

// reconcileRetry is a sandbox that Reconcile could not resolve, as it was then.
type reconcileRetry struct {
	sb     db.Sandbox
	resume bool
}

func (m *Manager) newRetry(sb db.Sandbox, resume bool) *reconcileRetry {
	r := &reconcileRetry{sb: sb, resume: resume}
	m.retries.Store(sb.AgentID, r)
	return r
}

// retryReconcile resolves what one reconcile could not, in the background and
// one sandbox at a time: a status call can hold the driver for seconds.
func (m *Manager) retryReconcile(failed []*reconcileRetry) {
	if len(failed) == 0 {
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		errs := map[string]error{}
		for _, d := range m.retryDelays {
			select {
			case <-m.ctx.Done():
				return
			case <-time.After(d):
			}
			var again []*reconcileRetry
			for _, r := range failed {
				if m.ctx.Err() != nil {
					return
				}
				if err := m.retryResolve(r); err != nil {
					errs[r.sb.AgentID] = err
					again = append(again, r)
				}
			}
			if failed = again; len(failed) == 0 {
				return
			}
		}
		for _, r := range failed {
			m.retries.CompareAndDelete(r.sb.AgentID, r)
			m.log.Error("reconcile: gave up", "agent", r.sb.AgentID, "err", errs[r.sb.AgentID])
		}
	}()
}

// retryResolve is one more try, serialized with the agent's operations. It
// returns nil when there is nothing left to do, which includes that anything
// happened to the sandbox since: whoever did that is responsible for it now.
func (m *Manager) retryResolve(r *reconcileRetry) (err error) {
	agentID := r.sb.AgentID
	defer func() {
		if err == nil {
			m.retries.CompareAndDelete(agentID, r)
		}
	}()
	v, _ := m.locks.LoadOrStore(agentID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	if !mu.TryLock() {
		return errors.New("another operation is running") // do not hold up the others
	}
	defer mu.Unlock()
	if cur, ok := m.retries.Load(agentID); !ok || cur != r {
		return nil // reconciled again since (its node reconnected)
	}
	ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
	defer cancel()
	sb, err := m.store.GetSandbox(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		m.locks.Delete(agentID) // destroyed; the lock above may be a new one
		return nil
	} else if err != nil {
		return err
	}
	// The token changes with every boot, the driver id and node with a move.
	was := r.sb
	if sb.State != was.State || sb.StateChangedAt != was.StateChangedAt || sb.BootTokenHash != was.BootTokenHash ||
		sb.DriverID != was.DriverID || sb.NodeID != was.NodeID || m.Moving(agentID) {
		return nil
	}
	if err := m.resolve(ctx, &r.sb, r.resume); err != nil {
		if errors.Is(err, ErrUnreachable) {
			return nil // ReconcileNode runs when the node returns
		}
		return err
	}
	m.log.Info("reconcile: resolved after a retry", "agent", agentID)
	return nil
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
