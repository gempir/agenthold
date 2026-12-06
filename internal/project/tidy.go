package project

import (
	"context"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/memory"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

// SubthreadBranchPrefix starts the branches of isolated sub-thread worktrees.
const SubthreadBranchPrefix = BranchPrefix + "sub-"

// HasManagedWorkspace reports whether sess has a dedicated project workspace
// or isolated sub-thread worktree managed by agenthold.
func HasManagedWorkspace(sess db.AgentSession) bool {
	return sess.ProjectBranch != "" || (sess.GitRepoPath != "" && strings.HasPrefix(sess.GitBranch, SubthreadBranchPrefix))
}

// Tidy removes the workspace of a settled or deleted thread when nothing in
// it would be lost. gone reports whether the workspace no longer exists,
// removed whether this call removed any worktree or directory.
//
// Each worktree is removed without force, so git itself refuses one with
// uncommitted changes or untracked files (ignored files, such as
// node_modules and build output, go with it). The thread's branch stays:
// its commits are kept, and when a project thread is prompted again Prepare
// adds a worktree on the branch, so it picks up where it left off. The
// workspace directory goes too once only agenthold-managed files (AGENTS.md
// and MEMORY.md) are left in it.
func (s *Service) Tidy(ctx context.Context, ts *tunnel.Session, sess db.AgentSession) (gone, removed bool, err error) {
	if sess.ProjectBranch != "" {
		return s.tidyProjectWorkspace(ctx, ts, sess)
	}
	if sess.GitRepoPath != "" && strings.HasPrefix(sess.GitBranch, SubthreadBranchPrefix) {
		return s.tidySubthreadWorktree(ctx, ts, sess)
	}
	return false, false, ErrNoWork
}

func (s *Service) tidyProjectWorkspace(ctx context.Context, ts *tunnel.Session, sess db.AgentSession) (gone, removed bool, err error) {
	p, sources, err := s.Load(ctx, sess.ProjectID)
	if err != nil {
		return false, false, err
	}
	ws := WorkspacePath(p, sess.ProjectBranch)
	list, err := ts.List(ctx, ws)
	if err != nil {
		if isNotExist(err) {
			return true, false, nil
		}
		return false, false, err
	}
	isSource := map[string]bool{}
	for _, src := range sources {
		isSource[src.Name] = true
	}
	kept := false
	removedAny := false
	for _, e := range list.Entries {
		switch {
		case e.Name == "AGENTS.md" || e.Name == memory.FileName:
		case isSource[e.Name] && e.IsDir && !e.IsLink:
			wt := path.Join(ws, e.Name)
			if r, ok := repoAt(ctx, ts, wt); !ok || !r.Repo.IsWorktree {
				kept = true // not a worktree of ours: leave it alone
				continue
			}
			if _, err := gitDo(ctx, ts, tunnel.GitRequest{Action: tunnel.GitWorktreeRemove, Path: wt}); err != nil {
				s.logger().Debug("keep a settled thread's worktree", "session", sess.ID, "path", wt, "err", err)
				kept = true
			} else {
				removedAny = true
			}
		default:
			kept = true // something else was put here: leave it alone
		}
	}
	if kept {
		return false, removedAny, nil
	}
	if err := ts.Remove(ctx, ws, true); err != nil && !isNotExist(err) {
		return false, removedAny, err
	}
	return true, true, nil
}

func (s *Service) tidySubthreadWorktree(ctx context.Context, ts *tunnel.Session, sess db.AgentSession) (gone, removed bool, err error) {
	wt := sess.GitRepoPath
	if _, err := ts.List(ctx, wt); err != nil {
		if isNotExist(err) {
			return true, false, nil
		}
		return false, false, err
	}
	r, ok := repoAt(ctx, ts, wt)
	if !ok || !r.Repo.IsWorktree {
		return false, false, nil // not a linked worktree: leave it alone
	}
	if _, err := gitDo(ctx, ts, tunnel.GitRequest{Action: tunnel.GitWorktreeRemove, Path: wt}); err != nil {
		s.logger().Debug("keep a settled sub-thread's worktree", "session", sess.ID, "path", wt, "err", err)
		return false, false, nil
	}
	return true, true, nil
}

// TidyAsync removes a deleted thread's workspace in the background when its
// agent's machine is running (never waking a sleeping machine). Best effort.
func (s *Service) TidyAsync(ctx context.Context, sess db.AgentSession) {
	if s == nil || s.Machine == nil || !HasManagedWorkspace(sess) {
		return
	}
	go func() {
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		ts, err := s.Machine(bctx, sess.AgentID)
		if err != nil || ts == nil {
			return
		}
		if _, _, err := s.Tidy(bctx, ts, sess); err != nil {
			s.logger().Debug("tidy a deleted thread's workspace", "session", sess.ID, "err", err)
		}
	}()
}

func isNotExist(err error) bool {
	m := err.Error()
	return strings.Contains(m, "no such file") || strings.Contains(m, "not exist")
}

// WorkspaceTidier removes the workspaces of settled threads (see Tidy), so
// that their worktrees do not pile up on agents' disks. It only looks at
// machines that run (it never wakes one) and skips threads with a turn in
// progress.
type WorkspaceTidier struct {
	Store    *store.Store
	Projects *Service
	// Running reports whether a turn of a session is in progress.
	Running func(sessionID string) bool
	Log     *slog.Logger
	// After is how long a thread is settled before its workspace goes
	// (default an hour: settling something by mistake is undone in time).
	After time.Duration
	// Every is how often it looks (default 15 minutes).
	Every time.Duration

	// done holds the settled_at of sessions whose workspace is gone, so they
	// are not looked at again until they are settled anew.
	done map[string]int64
}

// Run tidies shortly after startup and then every Every until ctx ends.
func (w *WorkspaceTidier) Run(ctx context.Context) {
	every := w.Every
	if every <= 0 {
		every = 15 * time.Minute
	}
	// Run a first sweep shortly after startup so running machines reconnect
	// and old settled worktrees are cleared promptly after a deploy.
	initial := min(every, time.Minute)
	select {
	case <-ctx.Done():
		return
	case <-time.After(initial):
	}
	if _, err := w.Once(ctx, time.Now()); err != nil && ctx.Err() == nil {
		w.logger().Warn("tidy settled workspaces", "err", err)
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if _, err := w.Once(ctx, time.Now()); err != nil && ctx.Err() == nil {
			w.logger().Warn("tidy settled workspaces", "err", err)
		}
	}
}

// Once tidies what is due at now and returns how many workspaces it removed.
func (w *WorkspaceTidier) Once(ctx context.Context, now time.Time) (int, error) {
	after := w.After
	if after <= 0 {
		after = time.Hour
	}
	rows, err := w.Store.ListSettledWorkspaceSessions(ctx, now.Add(-after).Unix())
	if err != nil {
		return 0, err
	}
	if w.done == nil {
		w.done = map[string]int64{}
	}
	seen := make(map[string]bool, len(rows))
	machines := map[string]*tunnel.Session{}
	removed := 0
	for _, sess := range rows {
		if !HasManagedWorkspace(sess) {
			continue
		}
		seen[sess.ID] = true
		if w.done[sess.ID] == sess.SettledAt.Int64 {
			continue
		}
		if w.Running != nil && w.Running(sess.ID) {
			continue
		}
		ts, ok := machines[sess.AgentID]
		if !ok {
			ts, _ = w.Projects.Machine(ctx, sess.AgentID)
			machines[sess.AgentID] = ts
		}
		if ts == nil {
			continue
		}
		// Re-read: a prompt since the listing unsettles the thread again.
		if cur, err := w.Store.GetAgentSession(ctx, sess.ID); err != nil || cur.SettledAt != sess.SettledAt {
			continue
		}
		gone, did, err := w.Projects.Tidy(ctx, ts, sess)
		if err != nil {
			w.logger().Debug("tidy a settled thread's workspace", "session", sess.ID, "err", err)
			continue
		}
		if gone {
			w.done[sess.ID] = sess.SettledAt.Int64
		}
		if did {
			removed++
		}
	}
	for id := range w.done {
		if !seen[id] {
			delete(w.done, id) // unsettled (or deleted) since
		}
	}
	if removed > 0 {
		w.logger().Info("removed the workspaces of settled threads", "count", removed)
	}
	return removed, nil
}

func (w *WorkspaceTidier) logger() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.Default()
}
