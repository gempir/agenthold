package api_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/project"
)

// Settled threads' workspaces go once nothing in them would be lost; their
// branches stay, so a thread prompted again works on where it left off.
func TestWorkspaceTidier(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.fakeAgent(alice, "")
	home := e.home(ag.Id)
	url, _ := bareRepo(t)
	var p gen.Project
	expect(t, "create", alice.do("POST", "/projects", map[string]any{
		"name": "Shop", "sources": []map[string]any{{"url": url}, {"name": "notes", "kind": "folder"}},
	}, &p), 201)

	thread := func(title string) (gen.Session, string) {
		var s gen.Session
		expect(t, title, alice.do("POST", "/projects/"+p.Id+"/threads", map[string]any{"agentId": ag.Id, "title": title}, &s), 201)
		return s, filepath.Join(home, "projects/shop/.threads", strings.TrimPrefix(*s.Project.Branch, "agenthold/"))
	}
	done, wsDone := thread("Done")    // committed work, clean: goes
	dirty, wsDirty := thread("Dirty") // an untracked file: stays
	_, wsActive := thread("Busy")     // not settled: stays
	writeCommit(t, filepath.Join(wsDone, "demo"), "README.md", "done\n")
	// Ignored files (dependencies, build output) do not keep a workspace.
	if err := os.WriteFile(filepath.Join(wsDone, "demo", ".git-info-exclude-test"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, filepath.Join(wsDone, "demo"), "config", "core.excludesFile", filepath.Join(wsDone, "demo", ".ignore"))
	if err := os.WriteFile(filepath.Join(wsDone, "demo", ".ignore"), []byte(".git-info-exclude-test\n.ignore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDirty, "notes", "draft.md"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, s := range []gen.Session{done, dirty} {
		expect(t, "settle "+s.Title, alice.do("POST", "/sessions/"+s.Id+"/settle", nil, nil), 200)
	}

	tidier := &project.WorkspaceTidier{Store: e.store, Projects: e.projects, Running: e.sessions.Running}
	ctx := context.Background()
	// Not yet: a thread is settled for a while before its workspace goes.
	if n, err := tidier.Once(ctx, time.Now()); err != nil || n != 0 {
		t.Fatalf("right after settling: %d %v", n, err)
	}
	if n, err := tidier.Once(ctx, time.Now().Add(2*time.Hour)); err != nil || n != 1 {
		t.Fatalf("tidied %d, %v", n, err)
	}
	if _, err := os.Stat(wsDone); !os.IsNotExist(err) {
		t.Fatalf("clean settled workspace still there: %v", err)
	}
	if out := runGit(t, filepath.Join(home, "projects/shop/demo"), "branch", "--list", *done.Project.Branch); out == "" {
		t.Fatal("the branch went with the workspace")
	}
	if _, err := os.Stat(filepath.Join(wsDirty, "notes", "draft.md")); err != nil {
		t.Fatalf("dirty workspace touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsActive, "demo", ".git")); err != nil {
		t.Fatalf("active workspace touched: %v", err)
	}
	if got := runGit(t, filepath.Join(home, "projects/shop/demo"), "worktree", "list"); !strings.Contains(got, wsActive) || strings.Contains(got, wsDone) {
		t.Fatalf("worktrees:\n%s", got)
	}
	// Nothing more to do.
	if n, err := tidier.Once(ctx, time.Now().Add(2*time.Hour)); err != nil || n != 0 {
		t.Fatalf("second pass tidied %d, %v", n, err)
	}

	// Prompted again, the thread is back on its branch with its commit.
	if got := text(e.prompt(alice, done.Id, "cwd")); !strings.Contains(got, "cwd="+wsDone) {
		t.Fatalf("harness cwd: %q", got)
	}
	if b, err := os.ReadFile(filepath.Join(wsDone, "demo", "README.md")); err != nil || string(b) != "done\n" {
		t.Fatalf("README after resume: %q %v", b, err)
	}
	if got := runGit(t, filepath.Join(wsDone, "demo"), "branch", "--show-current"); got != *done.Project.Branch {
		t.Fatalf("resumed on %q", got)
	}
}
