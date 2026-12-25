package api_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/node"
)

func makeTestSkillTarball(t *testing.T, root string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for rel, content := range files {
		hdr := &tar.Header{
			Name: root + "/" + rel,
			Mode: 0o644,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAgentScopedSkillsCRUDInstallAuthzAndDelivery(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"admin@example.com"} })
	admin := e.login("admin", "Admin", "admin@example.com")
	alice := e.login("alice", "Alice", "alice@example.com")
	bob := e.login("bob", "Bob", "bob@example.com")

	mockNet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/skills/archive/HEAD.tar.gz":
			tb := makeTestSkillTarball(t, "skills-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", map[string]string{
				"skills/perf-tuning/SKILL.md":          "---\nname: perf-tuning\ndescription: Tune Go services\n---\n\n# Perf Tuning\nProfile first.\n",
				"skills/perf-tuning/references/cpu.md": "# CPU\nUse pprof.\n",
			})
			w.Header().Set("Content-Type", "application/gzip")
			_, _ = w.Write(tb)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockNet.Close()
	e.skills.HTTP = mockNet.Client()
	e.skills.CatalogBaseURL = mockNet.URL
	e.skills.GitHubBaseURL = mockNet.URL

	// Admin creates one global skill.
	var globalSk gen.Skill
	expect(t, "admin create global skill", admin.do("POST", "/skills", map[string]any{
		"slug":        "shared-guide",
		"name":        "Shared Guide",
		"description": "Org-wide conventions",
		"content":     "# Shared Guide (Global)\n",
	}, &globalSk), 201)

	// Alice creates two agents: ag1 (will get agent skills) and ag2 (should not receive ag1's skills).
	var ag1, ag2 gen.Agent
	expect(t, "alice create ag1", alice.do("POST", "/agents", map[string]any{"name": "agent-one", "harness": "fake"}, &ag1), 201)
	expect(t, "alice create ag2", alice.do("POST", "/agents", map[string]any{"name": "agent-two", "harness": "fake"}, &ag2), 201)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var c1, c2 gen.Agent
		if alice.do("GET", "/agents/"+ag1.Id, nil, &c1) == 200 && string(c1.State) == "running" &&
			alice.do("GET", "/agents/"+ag2.Id, nil, &c2) == 200 && string(c2.State) == "running" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Non-owner Bob cannot read or mutate Alice's agent skills (404).
	expect(t, "bob cannot list ag1 skills", bob.do("GET", "/agents/"+ag1.Id+"/skills", nil, nil), 404)
	expect(t, "bob cannot install ag1 skill", bob.do("POST", "/agents/"+ag1.Id+"/skills/install", map[string]any{"source": "acme/skills", "skillId": "perf-tuning"}, nil), 404)

	// Alice (non-admin owner) installs a skill from GitHub/skills.sh directly onto ag1 and creates a manual override skill.
	var installed gen.Skill
	expect(t, "alice install skill onto ag1", alice.do("POST", "/agents/"+ag1.Id+"/skills/install", map[string]any{
		"source": "acme/skills", "skillId": "perf-tuning",
	}, &installed), 201)
	if installed.Slug != "perf-tuning" || installed.AgentId == nil || *installed.AgentId != ag1.Id || len(installed.Files) != 1 {
		t.Fatalf("unexpected agent installed skill: %+v", installed)
	}

	var override gen.Skill
	expect(t, "alice create override skill on ag1", alice.do("POST", "/agents/"+ag1.Id+"/skills", map[string]any{
		"slug":        "shared-guide",
		"name":        "Agent Shared Guide Override",
		"description": "Custom override for ag1",
		"content":     "# Shared Guide (Agent Override)\n",
	}, &override), 201)

	// ListAgentSkills returns ag1's own skills plus inherited globalSkills.
	var listed gen.AgentSkillsList
	expect(t, "alice list ag1 skills", alice.do("GET", "/agents/"+ag1.Id+"/skills", nil, &listed), 200)
	if len(listed.Skills) != 2 || len(listed.GlobalSkills) != 1 || listed.GlobalSkills[0].Slug != "shared-guide" {
		t.Fatalf("unexpected agent skills list: %+v", listed)
	}

	// Share ag1 with Bob (can_use): Bob can view enabled skills, but cannot create/edit/delete/install.
	expect(t, "alice shares ag1 with bob", alice.do("POST", "/agents/"+ag1.Id+"/shares", map[string]any{"email": "bob@example.com"}, nil), 200)
	var bobList gen.AgentSkillsList
	expect(t, "bob shared can list ag1 skills", bob.do("GET", "/agents/"+ag1.Id+"/skills", nil, &bobList), 200)
	if len(bobList.Skills) != 2 {
		t.Fatalf("expected bob to see 2 enabled skills, got %d", len(bobList.Skills))
	}
	expect(t, "bob shared cannot create ag1 skill", bob.do("POST", "/agents/"+ag1.Id+"/skills", map[string]any{"slug": "nope", "content": "# Nope"}, nil), 403)
	expect(t, "bob shared cannot delete ag1 skill", bob.do("DELETE", "/agents/"+ag1.Id+"/skills/"+installed.Id, nil, nil), 403)

	// Materialize into ag1 and ag2 sandboxes:
	// - ag1 gets perf-tuning (+ companion file) AND the agent override of shared-guide
	// - ag2 gets ONLY the global shared-guide (NOT perf-tuning!)
	ag1Row, err := e.store.GetAgent(t.Context(), ag1.Id)
	if err != nil {
		t.Fatal(err)
	}
	ag2Row, err := e.store.GetAgent(t.Context(), ag2.Id)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.skills.Prepare(t.Context(), ag1Row, node.Client(e.api.Node, ag1.Id)); err != nil {
		t.Fatalf("prepare ag1: %v", err)
	}
	if err := e.skills.Prepare(t.Context(), ag2Row, node.Client(e.api.Node, ag2.Id)); err != nil {
		t.Fatalf("prepare ag2: %v", err)
	}

	gotOverride, err := e.readHome(ag1.Id, ".agents/skills/shared-guide/SKILL.md")
	if err != nil || !strings.Contains(gotOverride, "Agent Override") {
		t.Fatalf("expected ag1 to get agent override of shared-guide, got err=%v data=%q", err, gotOverride)
	}
	if _, err := e.readHome(ag1.Id, ".fakeagent/skills/perf-tuning/references/cpu.md"); err != nil {
		t.Fatalf("expected ag1 to have perf-tuning companion file via harness symlink: %v", err)
	}
	gotGlobal, err := e.readHome(ag2.Id, ".agents/skills/shared-guide/SKILL.md")
	if err != nil || !strings.Contains(gotGlobal, "Global") {
		t.Fatalf("expected ag2 to get global shared-guide, got err=%v data=%q", err, gotGlobal)
	}
	if _, err := e.readHome(ag2.Id, ".agents/skills/perf-tuning/SKILL.md"); err == nil {
		t.Fatal("expected ag2 NOT to receive ag1's perf-tuning skill")
	}

	// Owner can refresh, disable, and delete agent skills.
	expect(t, "alice refresh perf-tuning", alice.do("POST", "/agents/"+ag1.Id+"/skills/"+installed.Id+"/refresh", nil, nil), 200)
	expect(t, "alice delete perf-tuning", alice.do("DELETE", "/agents/"+ag1.Id+"/skills/"+installed.Id, nil, nil), 204)
	if err := e.skills.Prepare(t.Context(), ag1Row, node.Client(e.api.Node, ag1.Id)); err != nil {
		t.Fatalf("prepare ag1 after delete: %v", err)
	}
	if _, err := e.readHome(ag1.Id, ".agents/skills/perf-tuning/SKILL.md"); err == nil {
		t.Fatal("expected deleted agent skill perf-tuning to be removed from sandbox")
	}
}
