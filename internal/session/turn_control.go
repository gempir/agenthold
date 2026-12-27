package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/store/db"
)

// Only the final message after tools and retries is an answer.
func foldAnswer(answer *strings.Builder, ev Event) {
	switch ev.Type {
	case EventUpdate:
		var u struct {
			Kind    string `json:"sessionUpdate"`
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(ev.Data, &u) != nil {
			return
		}
		switch u.Kind {
		case "agent_message_chunk":
			answer.WriteString(u.Content.Text)
		case "tool_call":
			answer.Reset() // keep the final answer, not the narration before tools
		}
	case EventRetry:
		var r retryEvent
		if json.Unmarshal(ev.Data, &r) == nil && (r.Status == "waiting" || r.Status == "retrying") {
			answer.Reset()
		}
	case EventPause:
		var p pauseEvent
		if json.Unmarshal(ev.Data, &p) == nil && (p.Status == "paused" || p.Status == "resumed") {
			answer.Reset()
		}
	}
}

// TurnAnswer reads a specific completed turn, even if a new prompt has arrived.
func (m *Manager) TurnAnswer(ctx context.Context, sessionID string, promptSeq int64) (string, error) {
	var answer strings.Builder
	for {
		rows, err := m.store.ListSessionEvents(ctx, db.ListSessionEventsParams{SessionID: sessionID, Seq: promptSeq, Limit: 500})
		if err != nil {
			return "", err
		}
		for _, row := range rows {
			switch row.Type {
			case EventTurnEnd:
				return strings.TrimSpace(answer.String()), nil
			case EventPrompt:
				return "", errors.New("another prompt interrupted the workflow response")
			case EventUpdate, EventRetry, EventPause:
				foldAnswer(&answer, eventFromRow(row))
			}
			promptSeq = row.Seq
		}
		if len(rows) < 500 {
			return "", errors.New("workflow response is incomplete")
		}
	}
}

// Ask prompts a session and waits for the turn to end. It returns the
// agent's final message (the text after its last tool call).
func (m *Manager) Ask(ctx context.Context, sessionID, userID, userName, text string, opts PromptOpts) (string, error) {
	seq, err := m.store.MaxSessionSeq(ctx, sessionID)
	if err != nil {
		return "", err
	}
	_, sub, err := m.log.subscribe(ctx, sessionID, seq, nil)
	if err != nil {
		return "", err
	}
	defer sub.Close()
	if err := m.PromptWith(ctx, sessionID, userID, userName, text, nil, opts); err != nil {
		return "", err
	}
	var answer strings.Builder
	for {
		select {
		case ev := <-sub.C:
			switch ev.Type {
			case EventUpdate, EventRetry, EventPause:
				foldAnswer(&answer, ev)
			case EventError:
				var e struct {
					Message string `json:"message"`
				}
				_ = json.Unmarshal(ev.Data, &e)
				return answer.String(), errors.New(e.Message)
			case EventTurnEnd:
				var e struct {
					StopReason string `json:"stopReason"`
				}
				_ = json.Unmarshal(ev.Data, &e)
				if e.StopReason != "end_turn" && e.StopReason != "" {
					return answer.String(), fmt.Errorf("the turn ended: %s", e.StopReason)
				}
				return strings.TrimSpace(answer.String()), nil
			}
		case <-sub.Lost():
			return "", errors.New("lost the target session's events")
		case <-ctx.Done():
			_ = m.Cancel(context.WithoutCancel(ctx), sessionID)
			return "", ctx.Err()
		}
	}
}

// WaitTurn waits for sessionID's current turn (if any) to end and returns the
// final answer of its latest turn. If the session is already idle, it returns
// the final answer of the most recent completed turn immediately.
func (m *Manager) WaitTurn(ctx context.Context, sessionID string) (string, error) {
	backlog, sub, err := m.log.subscribe(ctx, sessionID, 0, nil)
	if err != nil {
		return "", err
	}
	defer sub.Close()
	var answer strings.Builder
	var lastErr string
	lastPromptSeq := int64(0)
	lastEndSeq := int64(0)
	var lastStop string
	fold := func(ev Event) {
		switch ev.Type {
		case EventPrompt:
			lastPromptSeq = ev.Seq
			answer.Reset()
			lastErr = ""
			lastStop = ""
		case EventUpdate, EventRetry, EventPause:
			foldAnswer(&answer, ev)
		case EventError:
			var e struct {
				Message string `json:"message"`
			}
			_ = json.Unmarshal(ev.Data, &e)
			lastErr = e.Message
		case EventTurnEnd:
			var e struct {
				StopReason string `json:"stopReason"`
			}
			_ = json.Unmarshal(ev.Data, &e)
			lastEndSeq = ev.Seq
			lastStop = e.StopReason
		}
	}
	for _, ev := range backlog {
		fold(ev)
	}
	done := func() (string, bool, error) {
		if lastPromptSeq == 0 {
			return "", true, nil
		}
		if lastEndSeq > lastPromptSeq {
			if lastErr != "" {
				return strings.TrimSpace(answer.String()), true, errors.New(lastErr)
			}
			if lastStop != "end_turn" && lastStop != "" {
				return strings.TrimSpace(answer.String()), true, fmt.Errorf("the turn ended: %s", lastStop)
			}
			return strings.TrimSpace(answer.String()), true, nil
		}
		return "", false, nil
	}
	// The turn releases its running slot before publishing turn_end. An
	// incomplete backlog still needs the live event even if the slot is free.
	if ans, ok, err := done(); ok {
		return ans, err
	}
	for {
		select {
		case ev := <-sub.C:
			fold(ev)
			if ans, ok, err := done(); ok {
				return ans, err
			}
		case <-sub.Lost():
			return "", errors.New("lost the sub-thread's events")
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// Cancel stops the running turn. Before the prompt reached the harness the
// turn simply ends; afterwards the harness is asked to stop (session/cancel),
// and if it has not ended the turn after cancelGrace, the turn ends without
// it (see cancelExpired).
func (m *Manager) Cancel(ctx context.Context, sessionID string) error {
	m.mu.Lock()
	t, ok := m.turns[sessionID]
	if !ok || t.finished {
		m.mu.Unlock()
		if c, acpID := m.selfTurnConn(sessionID); c != nil {
			return c.proto.Cancel(ctx, acpID)
		}
		return ErrNoTurn
	}
	again := t.cancelled
	t.cancelled = true
	t.cancelPermissions()
	conn, acpID, prompting, stopSetup := t.conn, t.acpID, t.prompting, t.stopSetup
	if prompting && !again && t.killTimer == nil {
		m.armCancelTimer(t)
	}
	m.mu.Unlock()
	if !prompting {
		if stopSetup != nil {
			stopSetup()
		}
		return nil
	}
	return conn.proto.Cancel(ctx, acpID)
}

// armCancelTimer runs under m.mu. A stopped callback can already be waiting
// for the lock when a retry replaces the prompt and its connection.
func (m *Manager) armCancelTimer(t *turn) {
	t.cancelGeneration++
	generation := t.cancelGeneration
	t.killTimer = time.AfterFunc(m.cancelGraceDur(), func() { m.cancelExpired(t, generation) })
}

// cancelExpired ends a cancelled turn whose harness did not stop it. The
// harness is stopped if no other turn uses it, and restarted once none does
// otherwise.
func (m *Manager) cancelExpired(t *turn, generation uint64) {
	m.mu.Lock()
	if t.finished || t.killTimer == nil || t.cancelGeneration != generation || t.conn == nil || !t.prompting {
		m.mu.Unlock()
		return
	}
	conn, stopPrompt := t.conn, t.stopPrompt
	others := m.othersOn(conn, t)
	if others {
		conn.stale = true
		conn.staleWhy = conn.name + " did not stop a cancelled turn and was restarted once no conversation used it"
	}
	m.mu.Unlock()
	why := fmt.Sprintf("%s did not stop within %s after the turn was cancelled", conn.name, m.cancelGraceDur())
	if others {
		stopPrompt(&stoppedError{msg: why + "; the turn was ended, and the harness restarts once the agent's other conversations are done", retryable: false})
		return
	}
	conn.closePermanent(why + ", so it was stopped")
}

// cancelPermissions answers pending permission requests with "cancelled"
// (Manager.mu held).
func (t *turn) cancelPermissions() {
	for id, ch := range t.perms {
		close(ch)
		delete(t.perms, id)
	}
}

// AnswerPermission resolves a pending permission request.
func (m *Manager) AnswerPermission(ctx context.Context, sessionID, requestID, optionID, userID string) error {
	m.mu.Lock()
	t, ok := m.turns[sessionID]
	var ch chan acp.PermissionOptionId
	if ok {
		ch = t.perms[requestID]
		delete(t.perms, requestID)
	}
	m.mu.Unlock()
	if ch == nil {
		return ErrUnknownPermission
	}
	ch <- acp.PermissionOptionId(optionID)
	close(ch)
	err := m.log.append(ctx, sessionID, EventPermissionResolved, userID, map[string]string{"requestId": requestID, "optionId": optionID, "by": userID})
	return err
}
