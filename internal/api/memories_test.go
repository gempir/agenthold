package api_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/api/gen"
)

func TestProjectAndAgentMemoriesAPI(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "alice@example.com")
	bob := e.login("bob", "Bob", "bob@example.com")

	// Alice and Bob each create a project referencing the same repo (HTTPS vs SSH).
	var aliceProj, bobProj gen.Project
	expect(t, "alice proj", alice.do("POST", "/projects", map[string]any{
		"name": "agenthold",
		"sources": []map[string]any{
			{"name": "agenthold", "kind": "repo", "url": "https://github.com/gempir/agenthold.git"},
		},
	}, &aliceProj), 201)
	expect(t, "bob proj", bob.do("POST", "/projects", map[string]any{
		"name": "agenthold-bob",
		"sources": []map[string]any{
			{"name": "agenthold", "kind": "repo", "url": "git@github.com:gempir/agenthold"},
		},
	}, &bobProj), 201)

	// Alice creates a shared project memory (default shared=true) and a private one.
	var sharedMem, privMem gen.Memory
	expect(t, "create shared", alice.do("POST", "/projects/"+aliceProj.Id+"/memories", map[string]any{
		"title":   "Use BIGINT in postgres migrations",
		"content": "SQLite INTEGER maps to int64, so Postgres migrations must use BIGINT.",
		"tags":    []string{"sqlc", "migrations"},
		"pinned":  true,
	}, &sharedMem), 201)
	if !sharedMem.Shared || !sharedMem.Pinned {
		t.Fatalf("expected shared+pinned memory: %+v", sharedMem)
	}
	expect(t, "create private", alice.do("POST", "/projects/"+aliceProj.Id+"/memories", map[string]any{
		"title":   "Alice private note",
		"content": "Only Alice sees this.",
		"shared":  false,
	}, &privMem), 201)
	if privMem.Shared {
		t.Fatalf("expected private memory")
	}

	// Bob sees Alice's shared memory on Bob's own project, and does NOT see Alice's private memory.
	var bobList []gen.Memory
	expect(t, "bob list", bob.do("GET", "/projects/"+bobProj.Id+"/memories", nil, &bobList), 200)
	if len(bobList) != 1 || bobList[0].Id != sharedMem.Id {
		t.Fatalf("bobList = %+v, want only %s", bobList, sharedMem.Id)
	}

	// Bob can update the shared memory from his project; Alice sees the update immediately.
	var updated gen.Memory
	expect(t, "bob update shared", bob.do("PATCH", "/projects/"+bobProj.Id+"/memories/"+sharedMem.Id, map[string]any{
		"content": "SQLite INTEGER + Postgres BIGINT keeps sqlc adaptergen happy.",
	}, &updated), 200)
	if !strings.Contains(updated.Content, "adaptergen") {
		t.Fatalf("unexpected updated content: %q", updated.Content)
	}

	// Bob cannot update or delete Alice's private memory.
	expect(t, "bob patch private", bob.do("PATCH", "/projects/"+bobProj.Id+"/memories/"+privMem.Id, map[string]any{
		"title": "hacked",
	}, nil), 404)
	expect(t, "bob delete private", bob.do("DELETE", "/projects/"+bobProj.Id+"/memories/"+privMem.Id, nil, nil), 404)

	// Agent memories + import from another user's shared agent.
	aliceAg1 := e.fakeAgent(alice, "")
	aliceAg2 := e.fakeAgent(alice, "")
	bobAg := e.fakeAgent(bob, "")

	// Bob creates memories on creator, then shares creator with Alice.
	var bobMem1, bobMem2 gen.Memory
	expect(t, "bob ag mem1", bob.do("POST", "/agents/"+bobAg.Id+"/memories", map[string]any{
		"title":   "Always run bun run lint",
		"content": "ESLint catches unused vars before CI.",
		"tags":    []string{"web"},
		"pinned":  true,
	}, &bobMem1), 201)
	expect(t, "bob ag mem2", bob.do("POST", "/agents/"+bobAg.Id+"/memories", map[string]any{
		"title":   "Keep PR titles short",
		"content": "Under 70 characters.",
	}, &bobMem2), 201)

	// Alice cannot see bobAg memories before sharing.
	expect(t, "alice list unshared", alice.do("GET", "/agents/"+bobAg.Id+"/memories", nil, nil), 404)
	// Bob shares bobAg with Alice.
	expect(t, "share bobAg", bob.do("POST", "/agents/"+bobAg.Id+"/shares", map[string]any{"email": "alice@example.com"}, nil), 200)
	// Alice can read bobAg memories (for import), but cannot create/delete on bobAg.
	var bobAgMems []gen.Memory
	expect(t, "alice list shared", alice.do("GET", "/agents/"+bobAg.Id+"/memories", nil, &bobAgMems), 200)
	if len(bobAgMems) != 2 {
		t.Fatalf("expected 2 memories from shared agent, got %d", len(bobAgMems))
	}
	expect(t, "alice cannot mutate shared", alice.do("POST", "/agents/"+bobAg.Id+"/memories", map[string]any{
		"title": "nope", "content": "forbidden",
	}, nil), 403)

	// Alice imports memories from Bob's shared agent into aliceAg1!
	var imp gen.MemoryImportResult
	expect(t, "import from shared", alice.do("POST", "/agents/"+aliceAg1.Id+"/memories/import", map[string]any{
		"sourceAgentId": bobAg.Id,
		"mode":          "skip",
	}, &imp), 200)
	if imp.Imported != 2 || imp.Skipped != 0 {
		t.Fatalf("import result = %+v", imp)
	}

	// Alice imports only one selected memory from aliceAg1 into aliceAg2.
	var aliceAg1Mems []gen.Memory
	expect(t, "list ag1", alice.do("GET", "/agents/"+aliceAg1.Id+"/memories", nil, &aliceAg1Mems), 200)
	var imp2 gen.MemoryImportResult
	expect(t, "import selected", alice.do("POST", "/agents/"+aliceAg2.Id+"/memories/import", map[string]any{
		"sourceAgentId": aliceAg1.Id,
		"memoryIds":     []string{aliceAg1Mems[0].Id},
	}, &imp2), 200)
	if imp2.Imported != 1 || len(imp2.Memories) != 1 {
		t.Fatalf("selective import = %+v", imp2)
	}

	// End-to-end @MEMORY.md check in a home thread on aliceAg1.
	var sess gen.Session
	expect(t, "create session", alice.do("POST", "/agents/"+aliceAg1.Id+"/sessions", map[string]string{}, &sess), 201)
	e.prompt(alice, sess.Id, "hello")
	home := e.home(aliceAg1.Id)
	agentsMD, err := os.ReadFile(filepath.Join(home, "AGENTS.md"))
	if err != nil || !strings.Contains(string(agentsMD), "@MEMORY.md") {
		t.Fatalf("home AGENTS.md missing @MEMORY.md: %v\n%s", err, agentsMD)
	}
	memoryMD, err := os.ReadFile(filepath.Join(home, "MEMORY.md"))
	if err != nil || !strings.Contains(string(memoryMD), "Always run bun run lint") {
		t.Fatalf("home MEMORY.md missing imported memory: %v\n%s", err, memoryMD)
	}
}

func TestImportMemoriesWhenCreatingAgent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "alice@example.com")
	bob := e.login("bob", "Bob", "bob@example.com")
	source := e.fakeAgent(bob, "")
	template := e.fakeAgent(alice, "")
	var sourceMemory gen.Memory
	expect(t, "save source memory", bob.do("POST", "/agents/"+source.Id+"/memories", gen.MemoryInput{
		Title: "Build notes", Content: "Run the checks.", Tags: ptr([]string{"ci"}), Pinned: ptr(true),
	}, &sourceMemory), 201)
	expect(t, "save template memory", alice.do("POST", "/agents/"+template.Id+"/memories", gen.MemoryInput{
		Title: "Build notes", Content: "Use the bundled toolchain.",
	}, nil), 201)
	expect(t, "mark template", alice.do("PATCH", "/agents/"+template.Id, gen.AgentPatch{IsTemplate: ptr(true)}, nil), 200)
	e.sandboxes.Wait()

	create := gen.AgentInput{Name: "new", Harness: ptr("fake"), MemorySourceAgentId: &source.Id}
	clone := gen.CloneInput{Name: "from template", MemorySourceAgentId: &source.Id}
	clonePath := "/agents/" + template.Id + "/clone"
	expect(t, "cannot import from an unshared source on create", alice.do("POST", "/agents", create, nil), 404)
	expect(t, "cannot import from an unshared source on clone", alice.do("POST", clonePath, clone, nil), 404)
	var agents []gen.Agent
	expect(t, "list after rejected creates", alice.do("GET", "/agents?template=all", nil, &agents), 200)
	if len(agents) != 1 || agents[0].Id != template.Id {
		t.Fatalf("rejected creates changed the agent list: %+v", agents)
	}

	expect(t, "share source", bob.do("POST", "/agents/"+source.Id+"/shares", map[string]string{"email": "alice@example.com"}, nil), 200)
	for _, tt := range []struct {
		path string
		body any
		want int
	}{
		{"/agents", create, 1},
		{clonePath, clone, 2},
	} {
		var target gen.Agent
		expect(t, "create with memories", alice.do("POST", tt.path, tt.body, &target), 201)
		var memories []gen.Memory
		expect(t, "list copied memories", alice.do("GET", "/agents/"+target.Id+"/memories", nil, &memories), 200)
		if len(memories) != tt.want {
			t.Fatalf("%s copied %d memories, want %d", tt.path, len(memories), tt.want)
		}
		copied := memories[0] // the imported memory is pinned
		if copied.Id == sourceMemory.Id || copied.Title != sourceMemory.Title || copied.Content != sourceMemory.Content ||
			!slices.Equal(copied.Tags, sourceMemory.Tags) || !copied.Pinned || copied.Shared {
			t.Fatalf("invalid memory copy: %+v", copied)
		}
		if tt.want == 2 && memories[1].Content != "Use the bundled toolchain." {
			t.Fatalf("missing inherited template memory: %+v", memories)
		}
	}
}
