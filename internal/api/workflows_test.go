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

func TestWorkflowsAPIAndWebhookLifecycle(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice-sub", "Alice", "alice@example.com")
	bob := e.login("bob-sub", "Bob", "bob@example.com")

	// Create an agent for Alice so workflow steps can target it.
	var ag gen.Agent
	expect(t, "create agent", alice.do("POST", "/agents", gen.AgentInput{
		Name: "wf-worker", Harness: ptr("fake"),
	}, &ag), 201)
	e.sandboxes.Wait()

	// Create a multi-stage workflow with shell + ask + agent + webhook.
	createBody := map[string]any{
		"name":        "Deploy pipeline",
		"description": "Verify, approve, and announce",
		"enabled":     true,
		"definition": map[string]any{
			"webhookEnabled":   true,
			"concurrencyLimit": 2,
			"steps": []map[string]any{
				{"name": "check", "kind": "shell", "agentId": ag.Id, "command": "echo build-{{input.tag}}"},
				{"name": "gate", "kind": "ask", "askTitle": "Approve {{steps.check.output}}?", "askChoices": []string{"Approve", "Reject"}, "continueOnChoices": []string{"Approve"}},
				{"name": "announce", "kind": "agent", "agentId": ag.Id, "prompt": "Shipped {{steps.check.output}} ({{steps.gate.output}})"},
			},
		},
	}
	var wf gen.Workflow
	expect(t, "create workflow", alice.do("POST", "/workflows", createBody, &wf), 201)
	if !wf.HasWebhook || wf.WebhookUrl == nil || !strings.Contains(*wf.WebhookUrl, "/api/v1/workflow-hooks/") {
		t.Fatalf("expected webhookUrl on create, got %+v", wf)
	}

	// Bob cannot see or start Alice's workflow.
	expect(t, "bob start alice workflow", bob.do("POST", "/workflows/"+wf.Id+"/run", nil, nil), 404)

	// Trigger via public webhook URL (no auth cookie).
	whReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, *wf.WebhookUrl, bytes.NewBufferString(`{"tag":"v1.0"}`))
	if err != nil {
		t.Fatal(err)
	}
	whReq.Header.Set("Content-Type", "application/json")
	whResp, err := http.DefaultClient.Do(whReq)
	if err != nil {
		t.Fatal(err)
	}
	defer whResp.Body.Close()
	if whResp.StatusCode != http.StatusAccepted {
		t.Fatalf("webhook trigger status=%d, want 202", whResp.StatusCode)
	}
	var whPayload struct {
		RunID string `json:"runId"`
	}
	if err := json.NewDecoder(whResp.Body).Decode(&whPayload); err != nil {
		t.Fatal(err)
	}

	// Wait until run pauses at the human approval gate (needs_input).
	var run gen.WorkflowRun
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if alice.do("GET", "/workflow-runs/"+whPayload.RunID, nil, &run) == 200 {
			if run.Status == gen.WorkflowRunStatusNeedsInput || run.Status == gen.WorkflowRunStatusFailed {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if run.Status != gen.WorkflowRunStatusNeedsInput {
		t.Fatalf("expected needs_input, got %s (err=%v)", run.Status, run.Error)
	}

	// Filter GET /workflow-runs?status=needs_input returns this run.
	var needs []gen.WorkflowRun
	expect(t, "list needs_input runs", alice.do("GET", "/workflow-runs?status=needs_input", nil, &needs), 200)
	if len(needs) != 1 || needs[0].Id != run.Id {
		t.Fatalf("needs_input list = %+v", needs)
	}

	// Answer the approval gate and wait for agent step to complete.
	gateStep := run.Steps[1]
	expect(t, "answer step", alice.do("POST", "/workflow-runs/"+run.Id+"/steps/"+gateStep.Id+"/answer", map[string]any{
		"choice": "Approve", "reason": "green CI",
	}, &run), 200)

	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		alice.do("GET", "/workflow-runs/"+run.Id, nil, &run)
		if run.Status == gen.WorkflowRunStatusCompleted || run.Status == gen.WorkflowRunStatusFailed {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if run.Status != gen.WorkflowRunStatusCompleted {
		t.Fatalf("expected completed run, got %s (err=%v)", run.Status, run.Error)
	}
	if run.Steps[2].SessionId == nil || *run.Steps[2].SessionId == "" {
		t.Fatalf("expected agent step sessionId to be populated: %+v", run.Steps[2])
	}

	// Delete workflow.
	expect(t, "delete workflow", alice.do("DELETE", "/workflows/"+wf.Id, nil, nil), 204)
}
