package session

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

// claudeSubagent holds the stream routing for one Agent tool invocation.
// Claude owns its process and lifecycle. Agenthold stores only the transcript.
type claudeSubagent struct {
	id, parent, title  string
	background, ended  bool
	hasText, hasPrompt bool
}

type claudeTaskEvent struct {
	Subtype, TaskID, ToolUseID, Status, Summary string
	Background                                  *bool
}

func (cp *claudeProc) startSubagent(parent *claudeSubagent, toolID, description string) *claudeSubagent {
	conn := cp.parent.conn
	if conn == nil {
		return nil
	}
	if child := cp.subagents[toolID]; child != nil {
		return child
	}
	parentID, ok := conn.sessionFor(acp.SessionId(cp.sessionID))
	if !ok {
		return nil
	}
	if parent != nil {
		parentID = parent.id
	}
	m := conn.m
	ctx := context.WithoutCancel(m.ctx)
	child := &claudeSubagent{id: id.New("ses"), parent: parentID, title: strings.TrimSpace(description)}
	if child.title == "" {
		child.title = "Claude subagent"
	}
	if title := []rune(child.title); len(title) > MaxTitleRunes {
		child.title = string(title[:MaxTitleRunes])
	}
	if err := m.store.Tx(ctx, func(q *db.Queries) error {
		parent, err := q.GetAgentSession(ctx, parentID)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if err := q.CreateAgentSession(ctx, db.CreateAgentSessionParams{
			ID: child.id, AgentID: parent.AgentID, Title: child.title,
			CreatedBy: parent.CreatedBy, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			return err
		}
		if err := q.SetSessionParentKind(ctx, db.SetSessionParentKindParams{ID: child.id, ParentKind: db.ClaudeSubagent}); err != nil {
			return err
		}
		if err := q.SetSessionStatus(ctx, db.SetSessionStatusParams{ID: child.id, Status: "running", UpdatedAt: now}); err != nil {
			return err
		}
		if err := q.SetSessionHarness(ctx, db.SetSessionHarnessParams{ID: child.id, Harness: conn.adapter.ID}); err != nil {
			return err
		}
		return q.SetSessionOrigin(ctx, db.SetSessionOriginParams{
			ID: child.id, OriginSessionID: parent.ID, OriginAgentID: parent.AgentID,
		})
	}); err != nil {
		m.lg.Warn("record Claude subagent", "session", parentID, "err", err)
		return nil
	}
	if cp.subagents == nil {
		cp.subagents = make(map[string]*claudeSubagent)
	}
	cp.subagents[toolID] = child
	m.claudeSubagentsRunning.Store(child.id, struct{}{})
	cp.publishSubagent(child, "running")
	return child
}

func (cp *claudeProc) publishSubagent(child *claudeSubagent, status string) {
	conn := cp.parent.conn
	m := conn.m
	if err := m.RecordSubthread(context.WithoutCancel(m.ctx), child.parent, map[string]any{
		"sessionId": child.id, "agentId": conn.agentID, "title": child.title,
		"harness": conn.adapter.ID, "status": status, "parentKind": db.ClaudeSubagent,
	}); err != nil {
		m.lg.Warn("publish Claude subagent", "session", child.id, "err", err)
	}
}

func (cp *claudeProc) finishSubagent(child *claudeSubagent, status, summary string) {
	if child == nil {
		return
	}
	if summary != "" && !child.hasText {
		child.hasText = true
		cp.emitClaudeUpdate(child, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": summary},
		})
	}
	if child.ended {
		return
	}
	child.ended = true
	m := cp.parent.conn.m
	ctx := context.WithoutCancel(m.ctx)
	m.claudeSubagentsRunning.Delete(child.id)
	_ = m.store.SetSessionStatus(ctx, db.SetSessionStatusParams{ID: child.id, Status: "idle", UpdatedAt: time.Now().Unix()})
	stopReason := string(acp.StopReasonEndTurn)
	if status == "failed" {
		stopReason = "error"
		_ = m.store.SetSessionTurnFailed(ctx, db.SetSessionTurnFailedParams{ID: child.id, LastTurnFailed: true})
	}
	_ = m.log.append(ctx, child.id, EventTurnEnd, "", map[string]string{"stopReason": stopReason})
	cp.publishSubagent(child, status)
}

func (cp *claudeProc) handleSubagentTask(event claudeTaskEvent) {
	child := cp.subagents[event.ToolUseID]
	if child == nil {
		child = cp.subagentTasks[event.TaskID]
	}
	if child == nil {
		return
	}
	if event.Subtype == "task_started" {
		if cp.subagentTasks == nil {
			cp.subagentTasks = make(map[string]*claudeSubagent)
		}
		if event.TaskID != "" {
			cp.subagentTasks[event.TaskID] = child
		}
	}
	if event.Background != nil {
		child.background = *event.Background
	}
	switch event.Status {
	case "completed":
		cp.finishSubagent(child, "completed", event.Summary)
	case "failed", "stopped", "killed":
		cp.finishSubagent(child, "failed", event.Summary)
	}
}

func claudeTextResult(raw json.RawMessage) string {
	var content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &content) != nil {
		var text string
		_ = json.Unmarshal(raw, &text)
		return text
	}
	var texts []string
	for _, block := range content {
		if block.Type == "text" {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}

func (cp *claudeProc) emitClaudeUpdate(child *claudeSubagent, update map[string]any) {
	if child == nil {
		cp.emitUpdate(update)
		return
	}
	m := cp.parent.conn.m
	_ = m.log.append(context.WithoutCancel(m.ctx), child.id, EventUpdate, "", update)
}

// withClaudeSubagents returns the session and the subagents below it.
func withClaudeSubagents(ctx context.Context, q *db.Queries, sessionID string) ([]string, error) {
	ids := []string{sessionID}
	children, err := q.ListChildSessions(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for _, child := range children {
		if child.ParentKind == db.ClaudeSubagent {
			below, err := withClaudeSubagents(ctx, q, child.ID)
			if err != nil {
				return nil, err
			}
			ids = append(ids, below...)
		}
	}
	return ids, nil
}
