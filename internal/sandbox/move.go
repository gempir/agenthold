package sandbox

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	id2 "github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

// Mover is implemented by backends that can move a machine to another node.
type Mover interface {
	// MoveHome copies the home disk of the stopped sandbox src from fromNode
	// into a new sandbox for spec.AgentID on toNode (its system disk is
	// provisioned there anew). The source is left as it is.
	MoveHome(ctx context.Context, src ID, fromNode, toNode string, spec Spec, progress func(done, total int64)) (ID, error)
	// DestroyOn destroys sandbox id on nodeID, whatever the store says.
	DestroyOn(ctx context.Context, nodeID string, id ID) error
}

// ErrMoveUnsupported is returned when this server cannot move machines.
var ErrMoveUnsupported = errors.New("moving machines between nodes is not available on this server")

// ErrSameNode is returned when a machine would be moved to the node it is on.
var ErrSameNode = errors.New("the machine is already on that node")

// ErrMoving is returned while a machine is being moved.
var ErrMoving = errors.New("the machine is being moved to another node; try again when the move has finished")

// ErrBusyMove is returned when a machine that works on a prompt would be moved.
var ErrBusyMove = errors.New("the machine is working on a prompt; move it when it is idle, because it is stopped first")

// MoveState is the step a move is at.
type MoveState string

// Move steps. The first four are in progress; the rest are final.
const (
	MoveStopping  MoveState = "stopping"  // the machine is stopped
	MovePreparing MoveState = "preparing" // the image layers are delivered to the new node
	MoveCopying   MoveState = "copying"   // the home disk is copied
	MoveFinishing MoveState = "finishing" // the new placement is recorded, the old copy removed
	MoveDone      MoveState = "done"
	MoveFailed    MoveState = "failed"
	MoveCanceled  MoveState = "canceled"
)

// Active reports whether the move is still in progress.
func (s MoveState) Active() bool {
	switch s {
	case MoveStopping, MovePreparing, MoveCopying, MoveFinishing:
		return true
	}
	return false
}

// Move is the progress report of moving a machine to another node.
type Move struct {
	ID       string
	AgentID  string
	FromNode string
	ToNode   string
	State    MoveState
	// DoneBytes of about TotalBytes have been copied (the home disk's
	// allocated space; DoneBytes may end a little short of it or above it).
	DoneBytes  int64
	TotalBytes int64
	// Error says why a failed move failed.
	Error string
	// Warning is set when a move succeeded with a problem (for example the
	// old copy could not be removed, or the machine did not start again).
	Warning    string
	WasRunning bool
	StartedAt  time.Time
	// CopyStartedAt is when the copy began (zero before), for the rate.
	CopyStartedAt time.Time
	FinishedAt    time.Time
}

type moveJob struct {
	Move
	cancel context.CancelFunc
}

// moveTable holds the moves of this server's lifetime: the active one, or the
// latest finished one, per agent. A restart forgets them (an interrupted move
// is resolved by Reconcile: the source was never touched).
type moveTable struct {
	mu   sync.Mutex
	jobs map[string]*moveJob
}

func (t *moveTable) get(agentID string) (Move, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	j, ok := t.jobs[agentID]
	if !ok {
		return Move{}, false
	}
	return j.Move, true
}

func (t *moveTable) active(agentID string) bool {
	mv, ok := t.get(agentID)
	return ok && mv.State.Active()
}

func (t *moveTable) update(agentID string, fn func(*Move)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if j, ok := t.jobs[agentID]; ok {
		fn(&j.Move)
	}
}

// GetMove returns the agent's current move, or the latest one that finished
// since the server started.
func (m *Manager) GetMove(agentID string) (Move, bool) { return m.moves.get(agentID) }

// Moving reports whether the agent is being moved.
func (m *Manager) Moving(agentID string) bool { return m.moves.active(agentID) }

// CancelMove stops a move that has not begun to record its result. The
// machine stays on its node.
func (m *Manager) CancelMove(agentID string) error {
	m.moves.mu.Lock()
	defer m.moves.mu.Unlock()
	j, ok := m.moves.jobs[agentID]
	if !ok || !j.State.Active() {
		return ErrNotFound
	}
	if j.State == MoveFinishing {
		return fmt.Errorf("%w: the move is finishing", ErrConflict)
	}
	j.cancel()
	return nil
}

// Move moves an agent's machine to the node of place (which PlaceNew chose
// and checked). It returns once the move has begun: the machine is held in
// stopping (so nothing else starts or changes it) while it is stopped, its
// home disk is copied and the new placement is recorded. A machine that was
// running is booted again afterwards, on its new node, or on its old one when
// the move fails.
func (m *Manager) Move(ctx context.Context, agentID string, place Placement) (Move, error) {
	mover, ok := m.driver.(Mover)
	if !ok {
		return Move{}, ErrMoveUnsupported
	}
	sb, err := m.store.GetSandbox(ctx, agentID)
	if err != nil {
		return Move{}, notFound(err)
	}
	if sb.DriverID == "" {
		return Move{}, fmt.Errorf("%w: the machine has no sandbox yet", ErrConflict)
	}
	from, to := cmp.Or(sb.NodeID, LocalNodeID), cmp.Or(place.NodeID, LocalNodeID)
	if from == to {
		return Move{}, ErrSameNode
	}
	if err := m.Reachable(ctx, agentID); err != nil {
		return Move{}, err
	}
	if m.isBusy(agentID) {
		return Move{}, ErrBusyMove
	}
	m.moves.mu.Lock()
	if j, ok := m.moves.jobs[agentID]; ok && j.State.Active() {
		m.moves.mu.Unlock()
		return Move{}, ErrMoving
	}
	jobCtx, cancel := context.WithCancel(m.ctx)
	job := &moveJob{Move: Move{
		ID: id2.New("mv"), AgentID: agentID, FromNode: from, ToNode: to, State: MoveStopping, StartedAt: m.now(),
	}, cancel: cancel}
	if m.moves.jobs == nil {
		m.moves.jobs = map[string]*moveJob{}
	}
	prev, hadPrev := m.moves.jobs[agentID]
	m.moves.jobs[agentID] = job
	m.moves.mu.Unlock()
	undo := func() {
		cancel()
		m.moves.mu.Lock()
		defer m.moves.mu.Unlock()
		if hadPrev {
			m.moves.jobs[agentID] = prev
		} else {
			delete(m.moves.jobs, agentID)
		}
	}
	// Each guarded update is atomic, so the phase we left is the one we saw.
	moved := false
	for _, p := range []Phase{PhaseRunning, PhaseSleeping} {
		if err = m.transition(ctx, agentID, []Phase{p}, PhaseStopping); err == nil {
			moved = true
			m.setMove(agentID, func(mv *Move) { mv.WasRunning = p == PhaseRunning })
			break
		} else if !errors.Is(err, ErrConflict) {
			undo()
			return Move{}, err
		}
	}
	if !moved {
		undo()
		return Move{}, fmt.Errorf("%w: only a running or sleeping machine can be moved", ErrConflict)
	}
	snapshot := job.Move
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		unlock := m.lock(agentID)
		defer unlock()
		m.runMove(jobCtx, mover, sb, place, job)
	}()
	return snapshot, nil
}

func (m *Manager) setMove(agentID string, fn func(*Move)) { m.moves.update(agentID, fn) }

// runMove does the work of a move and leaves the machine sleeping or booted
// again, on whichever node it ends up on.
func (m *Manager) runMove(ctx context.Context, mover Mover, sb db.Sandbox, place Placement, job *moveJob) {
	agentID, srcID := sb.AgentID, ID(sb.DriverID)
	from, to := job.FromNode, job.ToNode
	newID, err := m.copyForMove(ctx, mover, sb, place, job)
	end := m.now()
	if err != nil {
		state := MoveFailed
		msg := err.Error()
		// A cancelled copy fails with whatever broke first (often a closed
		// stream), so the job's context says whether it was cancelled.
		if ctx.Err() != nil && m.ctx.Err() == nil {
			state, msg = MoveCanceled, ""
		}
		m.log.Warn("move failed", "agent", agentID, "from", from, "to", to, "err", err)
		m.setMove(agentID, func(mv *Move) { mv.State, mv.Error, mv.FinishedAt = state, msg, end })
		if m.ctx.Err() != nil {
			return // shutting down: Reconcile resolves the held phase at the next start
		}
		m.releaseMoved(agentID, srcID, job.WasRunning, errors.Is(err, errStopForMove))
		return
	}
	// Committed: the machine lives on its new node now.
	var warnings []string
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if err := mover.DestroyOn(cctx, from, srcID); err != nil {
		m.log.Warn("move: remove the old copy", "agent", agentID, "node", from, "err", err)
		warnings = append(warnings, fmt.Sprintf("the old copy on the previous node could not be removed (%v); it is replaced if the machine moves back", err))
	}
	if job.WasRunning {
		if err := m.transition(cctx, agentID, []Phase{PhaseStopping}, PhaseStarting); err == nil {
			if err := m.boot(cctx, agentID, newID); err != nil {
				m.log.Warn("move: start on the new node", "agent", agentID, "err", err)
				m.set(agentID, PhaseError, fmt.Sprintf("start failed after moving: %v", err))
				warnings = append(warnings, fmt.Sprintf("the machine did not start on its new node: %v", err))
			}
		} else {
			warnings = append(warnings, fmt.Sprintf("the machine moved but could not enter the starting phase: %v", err))
		}
	} else if err := m.transition(cctx, agentID, []Phase{PhaseStopping}, PhaseSleeping); err != nil {
		warnings = append(warnings, fmt.Sprintf("the machine moved but could not enter the sleeping phase: %v", err))
	}
	m.log.Info("machine moved", "agent", agentID, "from", from, "to", to, "took", time.Since(job.StartedAt).Round(time.Second))
	m.setMove(agentID, func(mv *Move) {
		mv.State, mv.FinishedAt = MoveDone, m.now()
		for i, w := range warnings {
			if i > 0 {
				mv.Warning += "; "
			}
			mv.Warning += w
		}
	})
}

var errStopForMove = errors.New("could not stop the machine to move it")

// copyForMove stops the machine, copies it to the new node and records the
// new placement. Nothing is changed on the old node.
func (m *Manager) copyForMove(ctx context.Context, mover Mover, sb db.Sandbox, place Placement, job *moveJob) (ID, error) {
	agentID, srcID := sb.AgentID, ID(sb.DriverID)
	if err := m.driver.Stop(ctx, srcID); err != nil {
		return "", fmt.Errorf("%w: %w", errStopForMove, err)
	}
	m.disconnect(agentID)
	a, err := m.store.GetAgent(ctx, agentID)
	if err != nil {
		return "", err
	}
	m.setMove(agentID, func(mv *Move) { mv.State = MovePreparing })
	if m.opts.PrepareLayers != nil {
		if err := m.opts.PrepareLayers(ctx, place.NodeID, a); err != nil {
			return "", fmt.Errorf("prepare the image on the new node: %w", err)
		}
	}
	spec := m.spec(a)
	m.setMove(agentID, func(mv *Move) { mv.State, mv.CopyStartedAt = MoveCopying, m.now() })
	newID, err := mover.MoveHome(ctx, srcID, job.FromNode, job.ToNode, spec, func(done, total int64) {
		m.setMove(agentID, func(mv *Move) { mv.DoneBytes, mv.TotalBytes = done, total })
	})
	if err != nil {
		return "", err
	}
	// From here the move cannot be cancelled: it either commits or the copy goes.
	m.moves.mu.Lock()
	if j := m.moves.jobs[agentID]; j != nil {
		j.State = MoveFinishing
	}
	m.moves.mu.Unlock()
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		m.discardMoved(cctx, mover, job.ToNode, newID)
		return "", err
	}
	if err := m.store.SetSandboxPlacement(cctx, db.SetSandboxPlacementParams{
		NodeID: place.NodeID, Driver: place.Driver, DriverID: string(newID), AppliedSpec: SpecJSON(spec), AgentID: agentID,
	}); err != nil {
		m.discardMoved(cctx, mover, job.ToNode, newID)
		return "", fmt.Errorf("record the new node: %w", err)
	}
	return newID, nil
}

func (m *Manager) discardMoved(ctx context.Context, mover Mover, nodeID string, id ID) {
	if err := mover.DestroyOn(ctx, nodeID, id); err != nil {
		m.log.Warn("move: remove the unrecorded copy", "node", nodeID, "sandbox", id, "err", err)
	}
}

// releaseMoved ends the hold of a move that failed: the machine is still on
// its old node, booted again if it was running.
func (m *Manager) releaseMoved(agentID string, srcID ID, wasRunning, stuck bool) {
	ctx, cancel := context.WithTimeout(m.ctx, 5*time.Minute)
	defer cancel()
	switch {
	case stuck:
		m.set(agentID, PhaseError, errStopForMove.Error())
	case !wasRunning:
		if err := m.transition(ctx, agentID, []Phase{PhaseStopping}, PhaseSleeping); err != nil {
			m.log.Warn("restore sleeping phase after failed move", "agent", agentID, "err", err)
		}
	default:
		if err := m.transition(ctx, agentID, []Phase{PhaseStopping}, PhaseStarting); err != nil {
			m.log.Warn("restore starting phase after failed move", "agent", agentID, "err", err)
			return
		}
		if err := m.boot(ctx, agentID, srcID); err != nil && !errors.Is(err, ErrUnreachable) {
			m.log.Warn("start after a failed move", "agent", agentID, "err", err)
			m.set(agentID, PhaseError, fmt.Sprintf("start failed after a failed move: %v", err))
		}
	}
}
