package api_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/storage"
)

func workspaceAt(t *testing.T, st gen.AgentStorage, p string) gen.StorageWorkspace {
	t.Helper()
	for _, w := range st.Workspaces {
		if w.Path == p {
			return w
		}
	}
	t.Fatalf("no workspace %s in %+v", p, st.Workspaces)
	return gen.StorageWorkspace{}
}

func TestStorage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	bob := e.login("bob", "Bob", "b@example.com")
	ag := e.fakeAgent(alice, "")
	home := e.home(ag.Id)
	url, _ := bareRepo(t)
	var p gen.Project
	expect(t, "project", alice.do("POST", "/projects", map[string]any{"name": "Shop", "sources": []map[string]any{{"url": url}}}, &p), 201)
	thread := func(title string) (gen.Session, string) {
		var s gen.Session
		expect(t, "thread "+title, alice.do("POST", "/projects/"+p.Id+"/threads", map[string]any{"agentId": ag.Id, "title": title}, &s), 201)
		return s, *s.Cwd
	}
	done, donePath := thread("Done")       // nothing to lose
	held, heldPath := thread("Held")       // an unmerged commit
	_, activePath := thread("Active")      // still going
	pushed, pushedPath := thread("Pushed") // its commit is pushed
	writeCommit(t, filepath.Join(home, heldPath, "demo"), "held.txt", "held\n")
	writeCommit(t, filepath.Join(home, pushedPath, "demo"), "pushed.txt", "pushed\n")
	runGit(t, filepath.Join(home, pushedPath, "demo"), "push", "-q", "origin", *pushed.Project.Branch)
	for _, s := range []gen.Session{done, held, pushed} {
		expect(t, "settle", alice.do("POST", "/sessions/"+s.Id+"/settle", nil, nil), 200)
	}
	// A cache.
	if err := os.MkdirAll(filepath.Join(home, ".cache/go-build/ab"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".cache/go-build/ab/obj"), make([]byte, 64<<10), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(home, ".cache/go-build/ab"), 0o555); err != nil {
		t.Fatal(err)
	}

	expect(t, "stranger", bob.do("GET", "/agents/"+ag.Id+"/storage", nil, nil), 404)
	var st gen.AgentStorage
	expect(t, "storage", alice.do("GET", "/agents/"+ag.Id+"/storage", nil, &st), 200)
	if !st.Running || len(st.Workspaces) != 4 {
		t.Fatalf("storage %+v", st)
	}
	if w := workspaceAt(t, st, donePath); !w.Removable || w.Kind != gen.StorageWorkspaceKindThread || w.ProjectName == nil || *w.ProjectName != "Shop" ||
		len(w.Threads) != 1 || w.Threads[0].Id != done.Id || !w.Threads[0].Settled || w.SizeBytes == nil || *w.SizeBytes <= 0 {
		t.Fatalf("done %+v", w)
	}
	if w := workspaceAt(t, st, heldPath); w.Removable || len(w.Problems) != 1 || !strings.Contains(w.Problems[0], "1 commits that are not merged or pushed") {
		t.Fatalf("held %+v", w)
	}
	if w := workspaceAt(t, st, activePath); w.Removable || w.InUse == nil {
		t.Fatalf("active %+v", w)
	}
	if w := workspaceAt(t, st, pushedPath); !w.Removable {
		t.Fatalf("pushed %+v", w)
	}
	if len(st.Caches) != 1 || st.Caches[0].Id != "go-build" || st.Caches[0].SizeBytes < 64<<10 {
		t.Fatalf("caches %+v", st.Caches)
	}

	// Removing: work is kept unless forced, active threads keep theirs.
	expect(t, "remove held", alice.do("POST", "/agents/"+ag.Id+"/storage/workspaces/remove", map[string]any{"path": heldPath}, nil), 400)
	expect(t, "remove active", alice.do("POST", "/agents/"+ag.Id+"/storage/workspaces/remove", map[string]any{"path": activePath, "force": true}, nil), 409)
	expect(t, "remove nothing", alice.do("POST", "/agents/"+ag.Id+"/storage/workspaces/remove", map[string]any{"path": "projects/shop/.threads/nope"}, nil), 404)
	expect(t, "remove outside", alice.do("POST", "/agents/"+ag.Id+"/storage/workspaces/remove", map[string]any{"path": "../x"}, nil), 400)
	expect(t, "discard held", alice.do("POST", "/agents/"+ag.Id+"/storage/workspaces/remove", map[string]any{"path": heldPath, "force": true}, nil), 204)
	if _, err := os.Stat(filepath.Join(home, heldPath)); !os.IsNotExist(err) {
		t.Fatalf("held still there: %v", err)
	}
	if out := runGit(t, filepath.Join(home, "projects/shop/demo"), "branch", "--list", *held.Project.Branch); out != "" {
		t.Fatalf("held branch kept: %q", out)
	}
	var cleaned struct{ Removed []string }
	expect(t, "cleanup", alice.do("POST", "/agents/"+ag.Id+"/storage/workspaces/cleanup", nil, &cleaned), 200)
	slices.Sort(cleaned.Removed)
	want := []string{donePath, pushedPath}
	slices.Sort(want)
	if !slices.Equal(cleaned.Removed, want) {
		t.Fatalf("cleanup removed %v, want %v", cleaned.Removed, want)
	}
	if _, err := os.Stat(filepath.Join(home, activePath, "demo")); err != nil {
		t.Fatalf("active workspace gone: %v", err)
	}

	// A thread whose workspace went continues on its pushed branch.
	if got := text(e.prompt(alice, pushed.Id, "cwd")); !strings.Contains(got, "cwd="+filepath.Join(home, pushedPath)) {
		t.Fatalf("cwd after removal: %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, pushedPath, "demo", "pushed.txt")); err != nil {
		t.Fatalf("pushed work not back: %v", err)
	}

	// Caches.
	expect(t, "clear unknown", alice.do("POST", "/agents/"+ag.Id+"/storage/caches/clear", map[string]any{"ids": []string{"nope"}}, nil), 400)
	expect(t, "clear", alice.do("POST", "/agents/"+ag.Id+"/storage/caches/clear", map[string]any{"ids": []string{"go-build"}}, nil), 204)
	if _, err := os.Stat(filepath.Join(home, ".cache/go-build")); !os.IsNotExist(err) {
		t.Fatalf("cache still there: %v", err)
	}
}

func TestJanitor(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.fakeAgent(alice, "")
	home := e.home(ag.Id)
	url, _ := bareRepo(t)
	var p gen.Project
	expect(t, "project", alice.do("POST", "/projects", map[string]any{"name": "Shop", "sources": []map[string]any{{"url": url}}}, &p), 201)
	var done, held, active gen.Session
	expect(t, "done", alice.do("POST", "/projects/"+p.Id+"/threads", map[string]any{"agentId": ag.Id}, &done), 201)
	expect(t, "held", alice.do("POST", "/projects/"+p.Id+"/threads", map[string]any{"agentId": ag.Id}, &held), 201)
	expect(t, "active", alice.do("POST", "/projects/"+p.Id+"/threads", map[string]any{"agentId": ag.Id}, &active), 201)
	if err := os.WriteFile(filepath.Join(home, *held.Cwd, "notes.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, s := range []gen.Session{done, held} {
		expect(t, "settle", alice.do("POST", "/sessions/"+s.Id+"/settle", nil, nil), 200)
	}
	now := time.Now()
	j := &storage.Janitor{Store: e.store, Machine: e.projects.Machine, Sessions: e.sessions, Now: func() time.Time { return now }}
	// Within the grace period nothing goes.
	if removed, err := j.Agent(t.Context(), ag.Id); err != nil || len(removed) != 0 {
		t.Fatalf("within grace: %v %v", removed, err)
	}
	now = now.Add(storage.DefaultGrace + time.Minute)
	removed, err := j.Agent(t.Context(), ag.Id)
	if err != nil || !slices.Equal(removed, []string{*done.Cwd}) {
		t.Fatalf("removed %v %v", removed, err)
	}
	for p, want := range map[string]bool{*done.Cwd: false, *held.Cwd: true, *active.Cwd: true} {
		if _, err := os.Stat(filepath.Join(home, p)); (err == nil) != want {
			t.Fatalf("%s exists=%v, want %v", p, err == nil, want)
		}
	}
	// A deleted thread's workspace goes too, once its work is safe.
	if err := os.Remove(filepath.Join(home, *held.Cwd, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	expect(t, "delete held", alice.do("DELETE", "/sessions/"+held.Id, nil, nil), 204)
	if removed, err := j.Agent(t.Context(), ag.Id); err != nil || !slices.Equal(removed, []string{*held.Cwd}) {
		t.Fatalf("after delete: %v %v", removed, err)
	}
}
