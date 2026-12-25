package session

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/store/db"
)

func TestClaudeSubagentTranscripts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	conn := &harnessConn{
		m: e.m, agentID: agentID, adapter: &harness.Adapter{ID: "claude-code"},
		sessions: map[string]string{"native": e.sid},
	}
	cp := &claudeProc{
		parent: &claudeProtoClient{conn: conn}, sessionID: "native",
		turnCh: make(chan claudeTurnOutcome, 1),
	}
	handle := func(line string) { cp.handleLine([]byte(line)) }
	handle(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_agent","name":"Agent","input":{"description":"Review parser","prompt":"Look at the parser"}}]}}`)
	// Replaying the same launch does not create a second transcript.
	handle(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_agent","name":"Agent","input":{"description":"Review parser","prompt":"Look at the parser"}}]}}`)
	children, err := e.st.ListChildSessions(ctx, e.sid)
	if err != nil || len(children) != 1 {
		t.Fatalf("children: %+v, %v", children, err)
	}
	child := children[0]
	if child.Title != "Review parser" || child.ParentKind != db.ClaudeSubagent || !e.m.Running(child.ID) {
		t.Fatalf("unexpected child: %+v", child)
	}
	if err := e.m.Prompt(ctx, child.ID, "u_1", "U", "follow up", nil); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("prompting a Claude transcript: %v", err)
	}

	handle(`{"type":"system","subtype":"task_started","task_type":"local_agent","tool_use_id":"toolu_agent","task_id":"a_child","is_backgrounded":true}`)
	handle(`{"type":"user","tool_use_result":{"status":"async_launched","agentId":"a_child"},"message":{"content":[{"type":"tool_result","tool_use_id":"toolu_agent","content":"Agent started"}]}}`)
	handle(`{"type":"result","subtype":"success"}`)
	if !e.m.Running(child.ID) {
		t.Fatal("background child stopped when the parent turn returned")
	}
	handle(`{"type":"assistant","parent_tool_use_id":"toolu_agent","session_id":"not-the-parent","message":{"content":[{"type":"tool_use","id":"toolu_read","name":"Read","input":{"file_path":"parser.go"}},{"type":"text","text":"Parser reviewed."}]}}`)
	handle(`{"type":"user","parent_tool_use_id":"toolu_agent","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_read","content":"source"}]}}`)
	handle(`{"type":"system","subtype":"task_notification","task_id":"a_child","status":"completed","summary":"Review complete"}`)
	if e.m.Running(child.ID) {
		t.Fatal("child still running after notification")
	}

	parentEvents, err := e.st.ListSessionEvents(ctx, db.ListSessionEventsParams{SessionID: e.sid, Limit: 20})
	if err != nil || len(parentEvents) != 2 || parentEvents[0].Type != EventSubthread ||
		!strings.Contains(parentEvents[0].Data, `"status":"running"`) ||
		!strings.Contains(parentEvents[1].Data, `"status":"completed"`) {
		t.Fatalf("parent should contain just the subthread cards: %+v, %v", parentEvents, err)
	}
	events, err := e.st.ListSessionEvents(ctx, db.ListSessionEventsParams{SessionID: child.ID, Limit: 20})
	if err != nil || len(events) != 5 {
		t.Fatalf("child events: %+v, %v", events, err)
	}
	for i, want := range []string{"Look at the parser", "parser.go", "Parser reviewed.", "source", "end_turn"} {
		if !strings.Contains(events[i].Data, want) {
			t.Errorf("child event %d = %s, want %q", i, events[i].Data, want)
		}
	}
}

func TestClaudeForegroundSubagentResult(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	cp := &claudeProc{
		parent: &claudeProtoClient{conn: &harnessConn{
			m: e.m, agentID: agentID, adapter: &harness.Adapter{ID: "claude-code"},
			sessions: map[string]string{"native": e.sid},
		}},
		sessionID: "native", turnCh: make(chan claudeTurnOutcome, 1),
	}
	cp.handleLine([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_agent","name":"Agent","input":{"description":"Explore"}}]}}`))
	cp.handleLine([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_agent","is_error":true,"content":[{"type":"text","text":"Agent unavailable"}]}]}}`))
	children, err := e.st.ListChildSessions(ctx, e.sid)
	if err != nil || len(children) != 1 || !children[0].LastTurnFailed || e.m.Running(children[0].ID) {
		t.Fatalf("failed child: %+v, %v", children, err)
	}
}
