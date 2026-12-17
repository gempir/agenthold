package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
)

// Exercise the actual stdio MCP server and sandbox tunnel during a live turn.
func (e *env) workflowTool(c *client, sessionID, tool string, args map[string]any) string {
	e.t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		e.t.Fatal(err)
	}
	out, _ := e.turnText(c, sessionID, "workflow "+tool+" "+string(b))
	result, ok := strings.CutPrefix(out, tool+" -> ")
	if !ok {
		e.t.Fatalf("%s: %q", tool, out)
	}
	return result
}

func TestAgentWorkflowSchedule(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.fakeAgent(alice, "")
	var s gen.Session
	expect(t, "session", alice.do("POST", "/agents/"+ag.Id+"/sessions", map[string]string{}, &s), 201)
	tools, err := e.platform.Call(t.Context(), ag.Id, s.Id, "_list_tools", nil)
	if err != nil {
		t.Fatal(err)
	}
	listed, _ := json.Marshal(tools)
	for _, name := range []string{"list_workflows", "get_workflow", "create_workflow", "update_workflow", "run_workflow", "delete_workflow"} {
		if !bytes.Contains(listed, []byte(`"name":"`+name+`"`)) {
			t.Fatalf("missing %s", name)
		}
	}

	create := map[string]any{
		"name": "Briefing", "trigger": "schedule", "cron": "0 9 * * 1-5", "timezone": "Europe/Berlin",
		"prompt": "Find open PRs", "steps": []string{"Review {{steps.1.output}}"}, "enabled": false,
	}
	out := e.workflowTool(alice, s.Id, "create_workflow", create)
	var list []gen.Schedule
	schedules := "/agents/" + ag.Id + "/schedules"
	expect(t, "visible in UI", alice.do("GET", schedules, nil, &list), 200)
	if len(list) != 1 || !strings.Contains(out, list[0].Id) || !strings.Contains(out, list[0].SessionId) {
		t.Fatalf("create %s, schedules %+v", out, list)
	}
	sc := list[0]
	if sc.Enabled || sc.Timezone != "Europe/Berlin" || sc.SessionId == s.Id || sc.CreatedBy.Id != alice.me().Id {
		t.Fatalf("schedule %+v", sc)
	}
	ref := map[string]any{"workflow_id": sc.Id}
	if got := e.workflowTool(alice, s.Id, "list_workflows", map[string]any{}); !strings.Contains(got, sc.Id) {
		t.Fatalf("list %s", got)
	}
	if got := e.workflowTool(alice, s.Id, "get_workflow", ref); !strings.Contains(got, "Review {{steps.1.output}}") {
		t.Fatalf("get %s", got)
	}
	if got := e.workflowTool(alice, s.Id, "run_workflow", ref); !strings.Contains(got, sc.SessionId) {
		t.Fatalf("run %s", got)
	}
	e.sessions.Wait()
	var events []gen.SessionEvent
	expect(t, "manual run", alice.do("GET", "/sessions/"+sc.SessionId+"/events", nil, &events), 200)
	if got := text(events); !strings.Contains(got, "echo: Review") || strings.Count(got, "echo: Find open PRs") != 2 {
		t.Fatalf("missing prior response in follow-up: %q", got)
	}

	got := e.workflowTool(alice, s.Id, "update_workflow", map[string]any{"workflow_id": sc.Id, "enabled": true})
	if !strings.Contains(got, "next_run_at") {
		t.Fatalf("update %s", got)
	}
	e.clock.Advance(sc.NextRunAt.Sub(e.clock.Now()) + time.Second)
	// A prompt edit just before the scheduler tick must not skip the due run.
	e.workflowTool(alice, s.Id, "update_workflow", map[string]any{"workflow_id": sc.Id, "prompt": "Find new PRs"})
	e.scheduler.Tick(t.Context())
	e.sessions.Wait()
	expect(t, "scheduled run", alice.do("GET", "/sessions/"+sc.SessionId+"/events", nil, &events), 200)
	if got := text(events); !strings.Contains(got, "echo: Find new PRs") || strings.Count(got, "echo: Review") != 2 {
		t.Fatalf("scheduled run after partial edit: %q", got)
	}
	e.workflowTool(alice, s.Id, "delete_workflow", ref)
	expect(t, "after deletion", alice.do("GET", schedules, nil, &list), 200)
	if len(list) != 0 {
		t.Fatalf("schedule survived deletion: %+v", list)
	}
}

func TestAgentWorkflowWebhook(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.fakeAgent(alice, "")
	var s gen.Session
	expect(t, "session", alice.do("POST", "/agents/"+ag.Id+"/sessions", map[string]string{}, &s), 201)
	out := e.workflowTool(alice, s.Id, "create_workflow", map[string]any{
		"name": "Issues", "trigger": "webhook", "prompt": "Process {{payload}}", "steps": []string{"Triage"},
		"signing_secret": "hmac-key", "signature_header": "X-Verify",
	})
	var hook struct {
		ID       string `json:"workflow_id"`
		ThreadID string `json:"thread_id"`
		URL      string `json:"url"`
		Signed   bool   `json:"signed"`
	}
	if err := json.Unmarshal([]byte(out), &hook); err != nil || !hook.Signed || !strings.HasPrefix(hook.URL, e.srv.URL+"/api/v1/hooks/") || strings.Contains(out, "hmac-key") {
		t.Fatalf("create webhook %q %v", out, err)
	}
	ref := map[string]any{"workflow_id": hook.ID}
	for tool, args := range map[string]map[string]any{
		"list_workflows":  {},
		"get_workflow":    ref,
		"update_workflow": {"workflow_id": hook.ID, "name": "Bugs"},
	} {
		got := e.workflowTool(alice, s.Id, tool, args)
		if !strings.Contains(got, hook.ID) || strings.Contains(got, "hmac-key") || strings.Contains(got, "/hooks/") || strings.Contains(got, "token") {
			t.Fatalf("%s: %s", tool, got)
		}
	}
	body := []byte("bug report")
	post := func(signature string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, hook.URL, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Verify", signature)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	expect(t, "unsigned", post(""), 401)
	sig := sign([]byte("hmac-key"), body)
	expect(t, "signed", post(sig), 202)
	e.sessions.Wait()
	var events []gen.SessionEvent
	expect(t, "webhook run", alice.do("GET", "/sessions/"+hook.ThreadID+"/events", nil, &events), 200)
	if got := text(events); !strings.Contains(got, "BEGIN UNTRUSTED WEBHOOK PAYLOAD") || !strings.Contains(got, "echo: Triage") {
		t.Fatalf("webhook workflow %q", got)
	}
	e.workflowTool(alice, s.Id, "delete_workflow", ref)
	expect(t, "deleted", post(sig), 404)
}

func TestAgentWorkflowAccessAndValidation(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	tm.share("bob")
	e, alice, agentID := tm.e, tm.alice, tm.agent.Id
	var s gen.Session
	expect(t, "session", alice.do("POST", "/agents/"+agentID+"/sessions", map[string]string{}, &s), 201)
	// Even in an owner-created thread it is the current prompter that counts.
	args := map[string]any{"name": "test", "trigger": "schedule", "prompt": "go", "cron": "@hourly"}
	if got := e.workflowTool(tm.bob, s.Id, "create_workflow", args); !strings.Contains(got, "forbidden") {
		t.Fatalf("shared user could configure workflows: %s", got)
	}
	raw, _ := json.Marshal(args)
	if _, err := e.platform.Call(t.Context(), agentID, s.Id, "create_workflow", raw); err == nil {
		t.Fatal("idle thread allowed workflow creation")
	}
	for key, bad := range map[string]any{
		"cron": "never", "timezone": "Mars/Base", "steps": []string{"{{steps.2.output}}"},
		"signing_secret": "invalid on schedule", "agent_id": agentID, "prompt": " ",
	} {
		prev, had := args[key]
		args[key] = bad
		if got := e.workflowTool(alice, s.Id, "create_workflow", args); !strings.Contains(got, "tool error") {
			t.Fatalf("accepted invalid %s: %s", key, got)
		}
		if had {
			args[key] = prev
		} else {
			delete(args, key)
		}
	}
	var sessions []gen.Session
	expect(t, "sessions", alice.do("GET", "/agents/"+agentID+"/sessions", nil, &sessions), 200)
	if len(sessions) != 1 {
		t.Fatalf("invalid input created workflow threads: %+v", sessions)
	}

	// Another agent of the same owner is still a different MCP caller.
	other := tm.newAgent(alice, "other")
	var sc gen.Schedule
	var wh gen.CreatedWebhook
	expect(t, "schedule", alice.do("POST", "/agents/"+other.Id+"/schedules", gen.ScheduleInput{Name: "private", Cron: "@daily", Prompt: "go"}, &sc), 201)
	expect(t, "hook", alice.do("POST", "/agents/"+other.Id+"/webhooks", gen.WebhookInput{Name: "private", PromptTemplate: "go"}, &wh), 201)
	if got := e.workflowTool(alice, s.Id, "list_workflows", map[string]any{}); got != "[]" {
		t.Fatalf("foreign workflow listed: %s", got)
	}
	for _, id := range []string{sc.Id, wh.Id} {
		for _, tool := range []string{"get_workflow", "run_workflow", "update_workflow", "delete_workflow"} {
			ref := map[string]any{"workflow_id": id}
			if tool == "update_workflow" {
				ref["enabled"] = false
			}
			if got := e.workflowTool(alice, s.Id, tool, ref); !strings.Contains(got, "no workflow of yours") {
				t.Fatalf("%s %s: %s", tool, id, got)
			}
		}
	}
}
