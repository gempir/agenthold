package platform

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/trigger"
)

var workflowTools = []map[string]any{
	workflowTool("list_workflows", "List your schedules and webhooks with their IDs, thread IDs and run status. Use get_workflow to read the prompts."),
	workflowTool("get_workflow", "Read a workflow of yours, including the first prompt and ordered follow-ups. Secrets are never returned."),
	workflowTool("create_workflow", "Create a recurring schedule or inbound webhook for yourself. Each run uses the workflow's own thread. For manual-only runs set enabled=false on a schedule. The secret webhook delivery URL is returned once. Keep it private."),
	workflowTool("update_workflow", "Edit a workflow of yours. Omit fields to keep them. Set enabled=false to pause it or steps=[] to clear follow-ups. The trigger type and thread stay the same."),
	workflowTool("run_workflow", "Start a scheduled workflow now, even when disabled. Follow the returned thread_id with read_thread. Webhooks run on delivery only."),
	workflowTool("delete_workflow", "Delete a workflow of yours. Its thread and any run already in progress remain."),
}

func workflowTool(name, description string) map[string]any {
	props := map[string]any{}
	schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	switch name {
	case "list_workflows":
	case "create_workflow":
		schema["required"] = []string{"name", "trigger", "prompt"}
		props["trigger"] = map[string]any{"type": "string", "enum": []string{"schedule", "webhook"}}
	default:
		schema["required"] = []string{"workflow_id"}
		props["workflow_id"] = map[string]any{"type": "string", "description": "Workflow ID from list_workflows."}
	}
	if name == "create_workflow" || name == "update_workflow" {
		props["name"] = map[string]any{"type": "string", "minLength": 1, "maxLength": 100}
		props["prompt"] = map[string]any{"type": "string", "description": "Step 1. In a webhook, {{payload}} marks the untrusted request body, otherwise appended."}
		props["steps"] = map[string]any{
			"type": "array", "maxItems": 49, "items": map[string]any{"type": "string", "minLength": 1, "maxLength": 16000},
			"description": "Follow-up prompts starting at step 2. Use {{steps.1.output}} etc. for earlier replies in this run.",
		}
		props["enabled"] = map[string]any{"type": "boolean", "description": "Enable automatic runs (default true on creation)."}
		props["cron"] = map[string]any{"type": "string", "description": "Required for schedules. Five fields (minute hour day month weekday) or e.g. @daily."}
		props["timezone"] = map[string]any{"type": "string", "description": "Schedule IANA time zone, default UTC."}
		props["signing_secret"] = map[string]any{"type": "string", "description": "Webhook HMAC-SHA256 key. Empty string removes signature verification. Tool inputs may appear in thread history."}
		props["signature_header"] = map[string]any{"type": "string", "description": "Webhook signature header, default X-Hub-Signature-256."}
	}
	return map[string]any{"name": name, "description": description, "inputSchema": schema}
}

var errNoWorkflow = errors.New("no workflow of yours with that id")

type workflowArgs struct {
	trigger.WorkflowInput
	ID      string `json:"workflow_id"`
	Trigger string `json:"trigger"`
}

func (p *Service) workflowCall(ctx context.Context, caller db.Agent, sessionID, tool string, raw json.RawMessage) (any, error) {
	if caller.IsTemplate == 1 {
		return nil, sandbox.ErrTemplate
	}
	// A shared user can prompt the agent, but cannot configure persistent
	// triggers as its owner. Take the actor from the live turn on this agent.
	if _, err := p.ownThread(ctx, caller, "", sessionID); err != nil {
		return nil, err
	}
	userID := p.Sessions.TurnUser(sessionID)
	if userID == "" {
		return nil, errors.New("workflow tools require an active turn")
	}
	chk := authz.Checker{Q: p.Store.Queries}
	if ok, err := chk.Active(ctx, userID); err != nil {
		return nil, err
	} else if !ok {
		return nil, authz.ErrForbidden
	}
	role, err := chk.RoleOf(ctx, userID, caller)
	if err != nil {
		return nil, err
	}
	if !authz.Can(role, authz.AgentConfigure) {
		return nil, authz.ErrForbidden
	}

	var in workflowArgs
	if len(raw) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	if tool == "list_workflows" {
		return p.listWorkflows(ctx, caller.ID)
	}
	create := tool == "create_workflow"
	var s db.Schedule
	var w db.Webhook
	if create {
		if in.ID != "" {
			return nil, errors.New("use update_workflow to edit an existing workflow")
		}
		switch in.Trigger {
		case "schedule":
			s = db.Schedule{AgentID: caller.ID, CreatedBy: userID}
		case "webhook":
			w = db.Webhook{AgentID: caller.ID, CreatedBy: userID}
		default:
			return nil, errors.New("trigger must be schedule or webhook")
		}
	} else {
		if in.Trigger != "" {
			return nil, errors.New("the trigger type cannot be changed")
		}
		switch {
		case in.ID == "":
			return nil, errors.New("workflow_id is required")
		case strings.HasPrefix(in.ID, "sch_"):
			s, err = p.Store.GetSchedule(ctx, in.ID)
		case strings.HasPrefix(in.ID, "whk_"):
			w, err = p.Store.GetWebhook(ctx, in.ID)
		default:
			return nil, errNoWorkflow
		}
		if errors.Is(err, sql.ErrNoRows) || (err == nil && s.AgentID != caller.ID && w.AgentID != caller.ID) {
			return nil, errNoWorkflow
		}
		if err != nil {
			return nil, err
		}
	}
	schedule := s.AgentID != ""
	switch tool {
	case "get_workflow":
		if schedule {
			return scheduleInfo(s, true), nil
		}
		return webhookInfo(w, true), nil
	case "run_workflow":
		if !schedule {
			return nil, errors.New("webhooks run only on POST to their delivery URL")
		}
		if err := p.Triggers.RunSchedule(ctx, s, userID); err != nil {
			return nil, err
		}
		return map[string]any{"workflow_id": s.ID, "thread_id": s.SessionID, "started": true}, nil
	case "delete_workflow":
		if schedule {
			err = p.Store.DeleteSchedule(ctx, s.ID)
		} else {
			err = p.Store.DeleteWebhook(ctx, w.ID)
		}
		if err != nil {
			return nil, err
		}
		p.agentAudit(ctx, caller, caller.ID, audit.WorkflowDelete, in.ID, nil)
		return "Deleted workflow " + in.ID, nil
	}

	var out map[string]any
	if schedule {
		if in.SigningSecret != nil || in.SignatureHeader != nil {
			return nil, errors.New("signing_secret and signature_header are only for webhooks")
		}
		s, err = p.Triggers.SaveSchedule(ctx, s, in.WorkflowInput, p.now())
		if err != nil {
			return nil, err
		}
		out = scheduleInfo(s, false)
	} else {
		if in.Cron != nil || in.Timezone != nil {
			return nil, errors.New("cron and timezone are only for schedules")
		}
		var url string
		w, url, err = p.Triggers.SaveWebhook(ctx, w, in.WorkflowInput, p.now())
		if err != nil {
			return nil, err
		}
		out = webhookInfo(w, false)
		if url != "" {
			out["url"] = url
		}
	}
	action := audit.WorkflowUpdate
	if create {
		action = audit.WorkflowCreate
	}
	p.agentAudit(ctx, caller, caller.ID, action, out["workflow_id"].(string), map[string]any{"trigger": out["trigger"], "enabled": out["enabled"]})
	return out, nil
}

func (p *Service) listWorkflows(ctx context.Context, agentID string) ([]map[string]any, error) {
	schedules, err := p.Store.ListAgentSchedules(ctx, agentID)
	if err != nil {
		return nil, err
	}
	hooks, err := p.Store.ListAgentWebhooks(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(schedules)+len(hooks))
	for _, s := range schedules {
		out = append(out, scheduleInfo(s, false))
	}
	for _, w := range hooks {
		out = append(out, webhookInfo(w, false))
	}
	return out, nil
}

func scheduleInfo(s db.Schedule, full bool) map[string]any {
	out := map[string]any{
		"workflow_id": s.ID, "thread_id": s.SessionID, "name": s.Name, "trigger": "schedule",
		"cron": s.Cron, "timezone": s.Timezone, "enabled": s.Enabled == 1, "last_error": s.LastError,
	}
	if s.Enabled == 1 {
		out["next_run_at"] = rfc3339(s.NextRunAt)
	}
	if s.LastRunAt.Valid {
		out["last_run_at"] = rfc3339(s.LastRunAt.Int64)
	}
	if full {
		out["prompt"], out["steps"] = s.Prompt, trigger.Steps(s.StepsJson)
	}
	return out
}

func webhookInfo(w db.Webhook, full bool) map[string]any {
	out := map[string]any{
		"workflow_id": w.ID, "thread_id": w.SessionID, "name": w.Name, "trigger": "webhook",
		"signed": len(w.SigningSecret) > 0, "signature_header": w.SignatureHeader, "enabled": w.Enabled == 1, "last_error": w.LastError,
	}
	if w.LastDeliveryAt.Valid {
		out["last_delivery_at"] = rfc3339(w.LastDeliveryAt.Int64)
	}
	if full {
		out["prompt"], out["steps"] = w.PromptTemplate, trigger.Steps(w.StepsJson)
	}
	return out
}
