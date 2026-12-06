package project

import (
	"context"
	"fmt"
	"github.com/gempir/agenthold/internal/memory"
	"path"
	"sort"
	"strings"

	"github.com/gempir/agenthold/internal/tunnel"
)

// Workspace kinds: the linked worktrees that pile up in a home.
const (
	// WorkspaceThread is a project thread's workspace,
	// projects/<slug>/.threads/<key>: a worktree of each source.
	WorkspaceThread = "thread"
	// WorkspaceSubthread is the worktree of a sub-thread that asked for
	// isolation: .worktrees/<repo>/<branch> on an agenthold/sub-* branch.
	WorkspaceSubthread = "subthread"
	// WorkspaceWorktree is any other worktree under .worktrees (one added
	// from the UI, for example).
	WorkspaceWorktree = "worktree"
)

// WorktreesDir is where sandboxd adds worktrees that name no path.
const WorktreesDir = ".worktrees"

// SubthreadBranchPrefix starts the branches of sub-thread worktrees.
const SubthreadBranchPrefix = BranchPrefix + "sub-"

// Workspace is a directory of linked worktrees in an agent's home.
type Workspace struct {
	Kind string
	// Path is relative to the home.
	Path string
	// Slug is the project directory a thread workspace is in.
	Slug string
	// Branch is the branch its worktrees are on (for a thread, the one its
	// name implies; else, after Inspect, the worktree's).
	Branch string
	// Worktrees and Extra are filled by Inspect.
	Worktrees []WorktreeState
	// Extra are entries of a thread workspace that belong to none of its
	// repositories (besides its AGENTS.md and MEMORY.md and dot entries such as a
	// harness's settings): work that removing it loses.
	Extra []string
}

// WorktreeState is what a worktree holds that its repository does not.
type WorktreeState struct {
	Path   string // relative to the home
	Main   string // the main checkout's path
	Branch string
	Dirty  bool
	// Commits since the branch forked from the main checkout's branch.
	Commits int
	// Unique: commits no other branch and no remote holds (nil: unknown).
	Unique *int
	Error  string
}

// Problem says what removing the worktree would lose ("" when nothing).
func (w WorktreeState) Problem() string {
	switch {
	case w.Error != "":
		return w.Error
	case w.Dirty:
		return "uncommitted changes"
	case w.Unique != nil && *w.Unique > 0:
		return fmt.Sprintf("%d commits that are not merged or pushed", *w.Unique)
	case w.Unique == nil && w.Commits > 0:
		return fmt.Sprintf("%d commits that are not merged", w.Commits)
	}
	return ""
}

// Problems lists what removing the workspace would lose; none means it is
// safe to remove: all its work is merged into a branch or pushed.
func (ws Workspace) Problems() []string {
	var out []string
	for _, w := range ws.Worktrees {
		if p := w.Problem(); p != "" {
			out = append(out, path.Base(w.Path)+" has "+p)
		}
	}
	if len(ws.Extra) > 0 {
		out = append(out, "files outside its repositories: "+strings.Join(ws.Extra, ", "))
	}
	return out
}

func notExist(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "not exist"))
}

// listDirs lists the subdirectories of dir; a missing dir has none.
func listDirs(ctx context.Context, ts *tunnel.Session, dir string) ([]string, error) {
	r, err := ts.List(ctx, dir)
	if notExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range r.Entries {
		if e.IsDir && !e.IsLink {
			out = append(out, e.Name)
		}
	}
	sort.Strings(out)
	return out, nil
}

// FindWorkspaces lists the thread workspaces of every project in the home and
// the worktrees under .worktrees. It does not look into them (see Inspect).
func FindWorkspaces(ctx context.Context, ts *tunnel.Session) ([]Workspace, error) {
	var out []Workspace
	slugs, err := listDirs(ctx, ts, Dir)
	if err != nil {
		return nil, err
	}
	for _, slug := range slugs {
		keys, err := listDirs(ctx, ts, path.Join(Dir, slug, ".threads"))
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			out = append(out, Workspace{Kind: WorkspaceThread, Path: path.Join(Dir, slug, ".threads", k), Slug: slug, Branch: BranchPrefix + k})
		}
	}
	repos, err := listDirs(ctx, ts, WorktreesDir)
	if err != nil {
		return nil, err
	}
	for _, repo := range repos {
		names, err := listDirs(ctx, ts, path.Join(WorktreesDir, repo))
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			kind := WorkspaceWorktree
			if strings.HasPrefix(n, strings.ReplaceAll(SubthreadBranchPrefix, "/", "-")) {
				kind = WorkspaceSubthread
			}
			out = append(out, Workspace{Kind: kind, Path: path.Join(WorktreesDir, repo, n)})
		}
	}
	return out, nil
}

// Inspect fills what the workspace's worktrees hold.
func Inspect(ctx context.Context, ts *tunnel.Session, ws *Workspace) error {
	ws.Worktrees, ws.Extra = nil, nil
	if ws.Kind != WorkspaceThread {
		w := inspectWorktree(ctx, ts, ws.Path)
		ws.Worktrees = []WorktreeState{w}
		if w.Branch != "" {
			ws.Branch = w.Branch
		}
		return nil
	}
	r, err := ts.List(ctx, ws.Path)
	if notExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	for _, e := range r.Entries {
		switch {
		case e.Name == "AGENTS.md" || e.Name == memory.FileName || strings.HasPrefix(e.Name, "."):
		case e.IsDir && !e.IsLink:
			ws.Worktrees = append(ws.Worktrees, inspectWorktree(ctx, ts, path.Join(ws.Path, e.Name)))
		default:
			ws.Extra = append(ws.Extra, e.Name)
		}
	}
	sort.Strings(ws.Extra)
	return nil
}

func inspectWorktree(ctx context.Context, ts *tunnel.Session, p string) WorktreeState {
	w := WorktreeState{Path: p}
	r, ok := repoAt(ctx, ts, p)
	if !ok || !r.Repo.IsWorktree || r.Repo.MainPath == "" {
		w.Error = "not a git worktree"
		return w
	}
	w.Main, w.Branch = r.Repo.MainPath, r.Repo.Branch
	base := "HEAD"
	if m, ok := repoAt(ctx, ts, w.Main); ok && m.Repo.Branch != "" && m.Repo.Branch != w.Branch {
		base = m.Repo.Branch
	}
	c, err := gitDo(ctx, ts, tunnel.GitRequest{Action: tunnel.GitChanges, Path: p, FromRef: base})
	switch {
	case err != nil:
		w.Error = err.Error()
	case c.Changes == nil:
		w.Error = "the machine did not report the worktree's changes"
	default:
		w.Dirty, w.Commits, w.Unique = c.Changes.Dirty, c.Changes.Commits, c.Changes.Unique
	}
	return w
}

// RemoveWorkspace removes an inspected workspace: its worktrees, their
// branches and its directory. Without force it refuses when that would lose
// work (see Problems); with force, the work goes.
func RemoveWorkspace(ctx context.Context, ts *tunnel.Session, ws Workspace, force bool) error {
	if !force {
		if p := ws.Problems(); len(p) > 0 {
			return fmt.Errorf("%w: %s; merge or push it, or discard it to remove anyway", ErrInvalid, strings.Join(p, ", "))
		}
	}
	for _, w := range ws.Worktrees {
		if w.Main == "" {
			continue
		}
		if _, err := gitDo(ctx, ts, tunnel.GitRequest{Action: tunnel.GitWorktreeRemove, Path: w.Path, Force: true}); err != nil && !notExist(err) {
			return fmt.Errorf("%s: %w", path.Base(w.Path), err)
		}
		if w.Branch == "" {
			continue
		}
		// Checked above: without force, nothing is on this branch alone.
		if _, err := gitDo(ctx, ts, tunnel.GitRequest{Action: tunnel.GitBranchDelete, Path: w.Main, Branch: w.Branch, Force: true}); err != nil && !strings.Contains(err.Error(), "not found") {
			return fmt.Errorf("%s: %w", path.Base(w.Path), err)
		}
	}
	if err := ts.Remove(ctx, ws.Path, true); err != nil && !notExist(err) {
		return err
	}
	return nil
}
