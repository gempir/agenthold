// Package storage keeps agents' disks in check: it watches how full they are
// (Monitor), removes the workspaces of finished threads (Janitor) and knows
// the caches that can be cleared from a home.
package storage

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/project"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

// DefaultGrace is how long a thread stays settled before the janitor removes
// its workspace: settle hooks run first, and a quick "one more thing" finds
// the workspace as it was.
const DefaultGrace = 30 * time.Minute

// Sessions is what the janitor needs of the session manager.
type Sessions interface {
	// Running reports whether a turn of the session is in progress.
	Running(sessionID string) bool
	HasBackgroundTasks(sessionID string) bool
	// WorkspaceRemoved makes the session prepare its workspace again.
	WorkspaceRemoved(sess db.AgentSession)
}

// Janitor removes the workspaces of finished threads from running machines:
// a thread workspace or sub-thread worktree whose threads are all settled
// (for Grace) or deleted, and whose work is safe elsewhere: no uncommitted
// changes, every commit merged into another branch or pushed. Anything else
// stays; the storage page lists it. Worktrees no thread made are never
// removed automatically. Machines that sleep are not woken.
type Janitor struct {
	Store    *store.Store
	Machine  project.MachineFunc
	Sessions Sessions
	Audit    *audit.Log
	Log      *slog.Logger
	// Every is how often all running machines are cleaned (default an hour).
	Every time.Duration
	// Grace: see DefaultGrace.
	Grace time.Duration
	Now   func() time.Time

	mu   sync.Mutex
	busy map[string]bool // agents being cleaned
}

// Run cleans every Every until ctx ends.
func (j *Janitor) Run(ctx context.Context) {
	every := j.Every
	if every <= 0 {
		every = time.Hour
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			j.Once(ctx)
		}
	}
}

// Once cleans every running machine.
func (j *Janitor) Once(ctx context.Context) {
	sbs, err := j.Store.ListSandboxes(ctx)
	if err != nil {
		j.logger().Warn("janitor: list machines", "err", err)
		return
	}
	for _, sb := range sbs {
		if ctx.Err() != nil {
			return
		}
		if sandbox.Phase(sb.State) != sandbox.PhaseRunning {
			continue
		}
		if _, err := j.Agent(ctx, sb.AgentID); err != nil {
			j.logger().Debug("janitor", "agent", sb.AgentID, "err", err)
		}
	}
}

// Poke cleans one agent's machine in the background (after a thread was
// deleted, or its disk filled up).
func (j *Janitor) Poke(agentID string) {
	if j == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if _, err := j.Agent(ctx, agentID); err != nil {
			j.logger().Debug("janitor", "agent", agentID, "err", err)
		}
	}()
}

// Agent cleans one agent's machine if it runs and returns the paths it
// removed.
func (j *Janitor) Agent(ctx context.Context, agentID string) ([]string, error) {
	j.mu.Lock()
	if j.busy == nil {
		j.busy = map[string]bool{}
	}
	if j.busy[agentID] {
		j.mu.Unlock()
		return nil, nil
	}
	j.busy[agentID] = true
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		delete(j.busy, agentID)
		j.mu.Unlock()
	}()

	ts, err := j.Machine(ctx, agentID)
	if err != nil || ts == nil {
		return nil, err
	}
	wss, err := project.FindWorkspaces(ctx, ts)
	if err != nil {
		return nil, err
	}
	sessions, err := j.Store.ListAgentSessions(ctx, agentID)
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, ws := range wss {
		if ctx.Err() != nil {
			break
		}
		if ws.Kind == project.WorkspaceWorktree {
			continue
		}
		owners := Owners(ws, sessions)
		if InUse(owners, j.Sessions, j.now(), j.grace()) != "" {
			continue
		}
		if err := project.Inspect(ctx, ts, &ws); err != nil {
			j.logger().Debug("janitor: inspect", "agent", agentID, "path", ws.Path, "err", err)
			continue
		}
		if len(ws.Problems()) > 0 {
			continue
		}
		// Inspection crosses the tunnel. A new owner may have attached, or
		// an old one may have resumed and already finished another turn.
		sessions, err = j.Store.ListAgentSessions(ctx, agentID)
		if err != nil {
			return removed, err
		}
		owners = Owners(ws, sessions)
		if InUse(owners, j.Sessions, j.now(), j.grace()) != "" {
			continue
		}
		if err := Remove(ctx, ts, ws, owners, false, j.Sessions); err != nil {
			j.logger().Warn("janitor: remove workspace", "agent", agentID, "path", ws.Path, "err", err)
			continue
		}
		removed = append(removed, ws.Path)
		j.logger().Info("janitor: removed the workspace of finished threads", "agent", agentID, "path", ws.Path)
		if j.Audit != nil {
			j.Audit.Record(ctx, audit.Entry{
				AgentID: agentID, Action: audit.StorageWorkspaceRemove, Target: ws.Path,
				Details: map[string]any{"auto": true, "kind": ws.Kind, "branch": ws.Branch},
			})
		}
	}
	return removed, nil
}

// Remove removes an inspected workspace (see project.RemoveWorkspace) and
// tells the sessions that worked in it.
func Remove(ctx context.Context, ts *tunnel.Session, ws project.Workspace, owners []db.AgentSession, force bool, sessions Sessions) error {
	if err := project.RemoveWorkspace(ctx, ts, ws, force); err != nil {
		return err
	}
	if sessions != nil {
		for _, o := range owners {
			sessions.WorkspaceRemoved(o)
		}
	}
	return nil
}

// Owners are the sessions that work in the workspace: a project thread on
// its branch, or any thread whose working directory is in it.
func Owners(ws project.Workspace, sessions []db.AgentSession) []db.AgentSession {
	var out []db.AgentSession
	for _, s := range sessions {
		if ws.Kind == project.WorkspaceThread && s.ProjectBranch != "" && s.ProjectBranch == ws.Branch || within(s.Cwd, ws.Path) {
			out = append(out, s)
		}
	}
	return out
}

// within reports whether the working directory cwd (relative to the home, or
// absolute) is the directory p (relative to the home) or in it.
func within(cwd, p string) bool {
	if cwd == "" || p == "" {
		return false
	}
	cwd = strings.TrimSuffix(cwd, "/")
	if cwd == p || strings.HasPrefix(cwd, p+"/") {
		return true
	}
	return strings.HasPrefix(cwd, "/") && (strings.HasSuffix(cwd, "/"+p) || strings.Contains(cwd, "/"+p+"/"))
}

// InUse says why the workspace of owners must stay ("" when it need not): a
// turn runs in it, or one of them is active or settled less than grace ago
// (grace 0: settled is enough).
func InUse(owners []db.AgentSession, sessions Sessions, now time.Time, grace time.Duration) string {
	for _, o := range owners {
		switch {
		case sessions != nil && sessions.Running(o.ID):
			return "a turn is running in it"
		case sessions != nil && sessions.HasBackgroundTasks(o.ID):
			return "background tasks are running in it"
		case !o.SettledAt.Valid:
			return "its thread is active"
		case grace > 0 && now.Sub(time.Unix(o.SettledAt.Int64, 0)) < grace:
			return "its thread settled moments ago"
		}
	}
	return ""
}

func (j *Janitor) grace() time.Duration {
	if j.Grace > 0 {
		return j.Grace
	}
	return DefaultGrace
}

func (j *Janitor) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

func (j *Janitor) logger() *slog.Logger {
	if j.Log != nil {
		return j.Log
	}
	return slog.Default()
}
