package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/memory"
	"github.com/gempir/agenthold/internal/store/db"
)

func TestMemoryTools(t *testing.T) {
	t.Parallel()
	p, aliceAgent := newExposureService(t, "")
	p.Memories = &memory.Service{Store: p.Store}
	ctx := context.Background()

	// Second user (bob) with his own agent and project pointing to the same repo.
	if err := p.Store.CreateUser(ctx, db.CreateUserParams{ID: "usr_2", Email: "bob@example.com", Name: "Bob", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := p.Store.AddUserRole(ctx, db.AddUserRoleParams{UserID: "usr_2", Source: "config", Role: "user"}); err != nil {
		t.Fatal(err)
	}
	const bobAgent = "agt_bob"
	if err := p.Store.CreateAgent(ctx, db.CreateAgentParams{
		ID: bobAgent, OwnerID: "usr_2", Name: "creator", Image: "x", Harness: "fake", Cpus: 1, MemoryMb: 1024, CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.Store.CreateProject(ctx, db.CreateProjectParams{
		ID: "prj_alice", OwnerID: "usr_1", Name: "agenthold", Slug: "agenthold", CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.Store.CreateProjectSource(ctx, db.CreateProjectSourceParams{
		ID: "src_1", ProjectID: "prj_alice", Name: "agenthold", Kind: "repo", Url: "https://github.com/gempir/agenthold.git", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.Store.CreateProject(ctx, db.CreateProjectParams{
		ID: "prj_bob", OwnerID: "usr_2", Name: "agenthold", Slug: "agenthold", CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := p.Store.CreateProjectSource(ctx, db.CreateProjectSourceParams{
		ID: "src_2", ProjectID: "prj_bob", Name: "agenthold", Kind: "repo", Url: "git@github.com:gempir/agenthold", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// Threads: alice's project thread, bob's project thread, and bob's shared agent working on alice's project.
	for _, s := range []struct{ id, agent, proj string }{
		{"ses_a_proj", aliceAgent, "prj_alice"},
		{"ses_a_home", aliceAgent, ""},
		{"ses_b_proj", bobAgent, "prj_bob"},
		{"ses_b_on_a", bobAgent, "prj_alice"},
	} {
		if err := p.Store.CreateAgentSession(ctx, db.CreateAgentSessionParams{
			ID: s.id, AgentID: s.agent, CreatedBy: "usr_1", Title: s.id, CreatedAt: 1, UpdatedAt: 1,
		}); err != nil {
			t.Fatal(err)
		}
		if s.proj != "" {
			if err := p.Store.SetSessionProject(ctx, db.SetSessionProjectParams{ProjectID: s.proj, ProjectBranch: "agenthold/" + s.id, ID: s.id}); err != nil {
				t.Fatal(err)
			}
		}
	}

	call := func(agent, session, tool string, args map[string]any) (string, error) {
		b, _ := json.Marshal(args)
		out, err := p.Call(ctx, agent, session, tool, b)
		s, _ := out.(string)
		return s, err
	}

	// Tools appear in _list_tools.
	listed, err := p.Call(ctx, aliceAgent, "", "_list_tools", nil)
	if err != nil {
		t.Fatal(err)
	}
	lb, _ := json.Marshal(listed)
	for _, name := range []string{"memory_save", "memory_search", "memory_get", "memory_delete"} {
		if !strings.Contains(string(lb), `"`+name+`"`) {
			t.Fatalf("missing tool %s in %s", name, lb)
		}
	}

	// Alice's agent saves a project memory (defaults to project scope in project thread, shared=true).
	out, err := call(aliceAgent, "ses_a_proj", "memory_save", map[string]any{
		"title":   "Flaky race test",
		"content": "Always run go test -race with CGO_ENABLED=1.",
		"tags":    []string{"go", "ci"},
		"pinned":  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var projMem memoryItem
	if err := json.Unmarshal([]byte(out), &projMem); err != nil {
		t.Fatal(err)
	}
	if projMem.Scope != memory.ScopeProject || !projMem.Shared || !projMem.Pinned {
		t.Fatalf("unexpected project memory: %+v", projMem)
	}

	// Alice's agent saves a private agent memory.
	out, err = call(aliceAgent, "ses_a_home", "memory_save", map[string]any{
		"title":   "My personal workflow",
		"content": "Prefer short PR descriptions.",
	})
	if err != nil {
		t.Fatal(err)
	}
	var agMem memoryItem
	if err := json.Unmarshal([]byte(out), &agMem); err != nil {
		t.Fatal(err)
	}
	if agMem.Scope != memory.ScopeAgent || agMem.Shared {
		t.Fatalf("unexpected agent memory: %+v", agMem)
	}

	// Bob's agent in Bob's project finds Alice's shared project memory via memory_search + memory_get!
	searchOut, err := call(bobAgent, "ses_b_proj", "memory_search", map[string]any{"query": "race"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(searchOut, projMem.ID) {
		t.Fatalf("bob did not find shared project memory: %s", searchOut)
	}
	getOut, err := call(bobAgent, "ses_b_proj", "memory_get", map[string]any{"id": projMem.ID})
	if err != nil || !strings.Contains(getOut, "CGO_ENABLED=1") {
		t.Fatalf("bob memory_get shared failed: %v %s", err, getOut)
	}

	// Bob's agent cannot read or delete Alice's agent memory.
	if _, err := call(bobAgent, "ses_b_proj", "memory_get", map[string]any{"id": agMem.ID}); !errors.Is(err, ErrNoMemory) {
		t.Fatalf("bob read alice agent memory: %v", err)
	}
	if _, err := call(bobAgent, "ses_b_proj", "memory_delete", map[string]any{"id": agMem.ID}); !errors.Is(err, ErrNoMemory) {
		t.Fatalf("bob deleted alice agent memory: %v", err)
	}

	// Bob's shared agent working on Alice's project can update Alice's shared project memory.
	updOut, err := call(bobAgent, "ses_b_on_a", "memory_save", map[string]any{
		"id":      projMem.ID,
		"title":   "Flaky race test (fixed)",
		"content": "Use make test-go.",
	})
	if err != nil || !strings.Contains(updOut, "make test-go") {
		t.Fatalf("update failed: %v %s", err, updOut)
	}

	// Bob's agent can delete the obsolete shared project memory.
	delOut, err := call(bobAgent, "ses_b_proj", "memory_delete", map[string]any{"id": projMem.ID})
	if err != nil || !strings.Contains(delOut, "Deleted memory") {
		t.Fatalf("delete failed: %v %s", err, delOut)
	}
	if _, err := call(aliceAgent, "ses_a_proj", "memory_get", map[string]any{"id": projMem.ID}); !errors.Is(err, ErrNoMemory) {
		t.Fatalf("deleted memory still exists: %v", err)
	}
}
