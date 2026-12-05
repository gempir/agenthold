package memory

import (
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

func TestRepoKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want string
	}{
		{"https://github.com/gempir/agenthold.git", "github.com/gempir/agenthold"},
		{"https://github.com/Gempir/AgentHold/", "github.com/gempir/agenthold"},
		{"git@github.com:gempir/agenthold.git", "github.com/gempir/agenthold"},
		{"ssh://git@github.com:22/gempir/agenthold.git", "github.com/gempir/agenthold"},
		{"https://user:token@github.com:443/gempir/agenthold", "github.com/gempir/agenthold"},
		{"http://gitlab.local:8080/team/sub/repo.git", "gitlab.local:8080/team/sub/repo"},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := RepoKey(tc.in); got != tc.want {
			t.Errorf("RepoKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeTags(t *testing.T) {
	t.Parallel()
	got, err := NormalizeTags([]string{" SQLite, Migrations ", "sqlite", "UI Polish"})
	if err != nil {
		t.Fatal(err)
	}
	if got != "sqlite,migrations,ui-polish" {
		t.Fatalf("got %q", got)
	}
}

func setupMemoryTest(t *testing.T) (*store.Store, *Service) {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := int64(1700000000)
	svc := &Service{Store: st, Now: func() time.Time { now++; return time.Unix(now, 0) }}

	for _, u := range []string{"alice", "bob"} {
		if err := st.CreateUser(ctx, db.CreateUserParams{ID: u, Email: u + "@example.com", Name: u, CreatedAt: 1, UpdatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []struct{ id, owner, name string }{
		{"ag_alice", "alice", "taffy"},
		{"ag_alice2", "alice", "mochi"},
		{"ag_bob", "bob", "creator"},
	} {
		if err := st.CreateAgent(ctx, db.CreateAgentParams{
			ID: a.id, OwnerID: a.owner, Name: a.name, Image: "base", Cpus: 1, MemoryMb: 1024, CreatedAt: 1, UpdatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Alice and Bob each have a project pointing to the same repo via HTTPS vs SSH.
	if err := st.CreateProject(ctx, db.CreateProjectParams{
		ID: "prj_alice", OwnerID: "alice", Name: "agenthold", Slug: "agenthold", CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProjectSource(ctx, db.CreateProjectSourceParams{
		ID: "src_a", ProjectID: "prj_alice", Name: "agenthold", Kind: "repo", Url: "https://github.com/gempir/agenthold.git", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProject(ctx, db.CreateProjectParams{
		ID: "prj_bob", OwnerID: "bob", Name: "agenthold-dev", Slug: "agenthold-dev", CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateProjectSource(ctx, db.CreateProjectSourceParams{
		ID: "src_b", ProjectID: "prj_bob", Name: "agenthold", Kind: "repo", Url: "git@github.com:gempir/agenthold", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	return st, svc
}

func TestCrossUserProjectMemorySharing(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, svc := setupMemoryTest(t)

	// Alice saves a shared project memory (default shared=true) and a private one.
	sharedMem, err := svc.Create(ctx, CreateParams{
		Scope: ScopeProject, ProjectID: "prj_alice",
		Title: "SQLite BIGINT rule", Content: "Use INTEGER in sqlite and BIGINT in postgres.",
		Tags: []string{"sqlc", "migrations"}, Pinned: true,
		CreatedBy: "agent:ag_alice", CreatedByName: "taffy",
	})
	if err != nil {
		t.Fatal(err)
	}
	priv := false
	privMem, err := svc.Create(ctx, CreateParams{
		Scope: ScopeProject, ProjectID: "prj_alice",
		Title: "Alice local note", Content: "Private scratchpad.",
		Shared: &priv, CreatedBy: "alice", CreatedByName: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Bob's project sees Alice's shared memory via normalized repo URL, not the private one.
	bobList, err := svc.ListProject(ctx, "prj_bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(bobList) != 1 || bobList[0].ID != sharedMem.ID {
		t.Fatalf("bobList = %+v, want only %s", bobList, sharedMem.ID)
	}
	ok, err := svc.CanAccessProjectMemory(ctx, "prj_bob", sharedMem)
	if err != nil || !ok {
		t.Fatalf("bob should access shared memory: ok=%v err=%v", ok, err)
	}
	ok, err = svc.CanAccessProjectMemory(ctx, "prj_bob", privMem)
	if err != nil || ok {
		t.Fatalf("bob must not access private memory: ok=%v err=%v", ok, err)
	}

	// Deleting Alice's project preserves the shared repo memory for Bob, removes the private one.
	err = st.Tx(ctx, func(q *db.Queries) error {
		if err := OnProjectDeletedTx(ctx, q, "prj_alice"); err != nil {
			return err
		}
		return q.DeleteProject(ctx, "prj_alice")
	})
	if err != nil {
		t.Fatal(err)
	}
	bobList, err = svc.ListProject(ctx, "prj_bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(bobList) != 1 || bobList[0].ID != sharedMem.ID {
		t.Fatalf("shared memory lost after source project delete: %+v", bobList)
	}
	if _, err := svc.Get(ctx, privMem.ID); err == nil {
		t.Fatalf("private memory should have been deleted")
	}
}

func TestImportAgentMemories(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, svc := setupMemoryTest(t)

	m1, err := svc.Create(ctx, CreateParams{
		Scope: ScopeAgent, AgentID: "ag_alice",
		Title: "Commit style", Content: "Keep subject lines short.", Tags: []string{"git"}, Pinned: true,
		CreatedBy: "alice", CreatedByName: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(ctx, CreateParams{
		Scope: ScopeAgent, AgentID: "ag_alice",
		Title: "Test command", Content: "Run make test before pushing.", Tags: []string{"ci"},
		CreatedBy: "alice", CreatedByName: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Import all into ag_alice2.
	res, err := svc.ImportAgent(ctx, ImportAgentParams{
		TargetAgentID: "ag_alice2", SourceAgentID: "ag_alice",
		Mode: ImportModeSkip, ActorID: "alice", ActorName: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 2 || res.Skipped != 0 || res.Updated != 0 {
		t.Fatalf("unexpected first import: %+v", res)
	}

	// Re-importing with skip is idempotent.
	res2, err := svc.ImportAgent(ctx, ImportAgentParams{
		TargetAgentID: "ag_alice2", SourceAgentID: "ag_alice",
		Mode: ImportModeSkip,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Imported != 0 || res2.Skipped != 2 {
		t.Fatalf("expected 2 skipped: %+v", res2)
	}

	// Update m1 on source and re-import only m1 with overwrite.
	newBody := "Keep subject lines under 60 chars."
	if _, err := svc.Update(ctx, UpdateParams{ID: m1.ID, Content: &newBody}); err != nil {
		t.Fatal(err)
	}
	res3, err := svc.ImportAgent(ctx, ImportAgentParams{
		TargetAgentID: "ag_alice2", SourceAgentID: "ag_alice",
		MemoryIDs: []string{m1.ID}, Mode: ImportModeOverwrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res3.Updated != 1 || res3.Imported != 0 || len(res3.Memories) != 1 || res3.Memories[0].Content != newBody {
		t.Fatalf("unexpected overwrite import: %+v", res3)
	}
}

func TestRenderMarkdown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	_, svc := setupMemoryTest(t)

	pm, err := svc.Create(ctx, CreateParams{
		Scope: ScopeProject, ProjectID: "prj_alice",
		Title: "Flaky KVM lock", Content: "# Lock\nUse flock /tmp/agenthold-kvm.lock before KVM tests.",
		Tags: []string{"kvm"}, Pinned: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	am, err := svc.Create(ctx, CreateParams{
		Scope: ScopeAgent, AgentID: "ag_alice",
		Title: "Theme check", Content: "Verify both light and dark screenshots.",
	})
	if err != nil {
		t.Fatal(err)
	}

	md, err := svc.RenderMarkdown(ctx, "prj_alice", "agenthold", "ag_alice", "taffy")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# Memory",
		"## Project memories (agenthold)",
		"[pinned] `" + pm.ID + "` **Flaky KVM lock** _(tags: kvm)_",
		"## Agent memories (taffy)",
		"`" + am.ID + "` **Theme check**",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("rendered MEMORY.md missing %q:\n%s", want, md)
		}
	}
}
