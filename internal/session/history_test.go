package session

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

func makeChunk(seq int64, kind, text string) Event {
	b, _ := json.Marshal(map[string]any{
		"sessionUpdate": kind,
		"content":       map[string]any{"type": "text", "text": text},
	})
	return Event{Seq: seq, At: time.Unix(1700000000+seq, 0).UTC(), Type: EventUpdate, Data: b}
}

func TestCompactEvents(t *testing.T) {
	in := []Event{
		{Seq: 1, Type: EventPrompt, Data: json.RawMessage(`{"text":"hi"}`)},
		makeChunk(2, "agent_thought_chunk", "let "),
		makeChunk(3, "agent_thought_chunk", "me think"),
		makeChunk(4, "agent_message_chunk", "Hel"),
		makeChunk(5, "agent_message_chunk", "lo "),
		makeChunk(6, "agent_message_chunk", "world"),
		{Seq: 7, Type: EventTurnEnd, Data: json.RawMessage(`{"stopReason":"end_turn"}`)},
	}

	got := CompactEvents(in)
	if len(got) != 4 {
		t.Fatalf("len(got) = %d, want 4: %+v", len(got), got)
	}
	if got[0].Seq != 1 || got[0].Type != EventPrompt {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if got[1].Seq != 3 {
		t.Fatalf("thought seq = %d, want 3", got[1].Seq)
	}
	kind, text, ok := parseTextChunk(got[1].Data)
	if !ok || kind != "agent_thought_chunk" || text != "let me think" {
		t.Fatalf("thought chunk = (%q, %q, %v)", kind, text, ok)
	}
	if got[2].Seq != 6 {
		t.Fatalf("agent seq = %d, want 6", got[2].Seq)
	}
	kind, text, ok = parseTextChunk(got[2].Data)
	if !ok || kind != "agent_message_chunk" || text != "Hello world" {
		t.Fatalf("agent chunk = (%q, %q, %v)", kind, text, ok)
	}
	if got[3].Seq != 7 || got[3].Type != EventTurnEnd {
		t.Fatalf("got[3] = %+v", got[3])
	}
}

func seedTestSession(t *testing.T, st *store.Store) string {
	t.Helper()
	ctx := context.Background()
	now := time.Now().Unix()
	if err := st.CreateUser(ctx, db.CreateUserParams{
		ID: "u1", Email: "a@example.com", Name: "Alice", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAgent(ctx, db.CreateAgentParams{
		ID: "a1", OwnerID: "u1", Name: "bot", Image: "base", Harness: "fake", Cpus: 1, MemoryMb: 1024,
		IdleMinutes: 15, PermissionPolicy: PolicyAutoApprove, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAgentSession(ctx, db.CreateAgentSessionParams{
		ID: "s1", AgentID: "a1", Title: "long thread", CreatedBy: "u1", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return "s1"
}

func TestHistoryPagePaginationAndMetaEvents(t *testing.T) {
	t.Parallel()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sid := seedTestSession(t, st)
	l := newLog(st)
	ctx := context.Background()

	// Seed an initial available_commands_update at seq 1.
	if err := l.append(ctx, sid, EventUpdate, "", map[string]any{
		"sessionUpdate":     "available_commands_update",
		"harness":           "claude-code",
		"availableCommands": []map[string]any{{"name": "compact", "description": "Compact"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Seed 25 turns, each with prompt + 8 streamed chunks + tool_call + turn_end.
	const turns = 25
	for i := 1; i <= turns; i++ {
		if err := l.append(ctx, sid, EventPrompt, "u1", map[string]any{
			"text": fmt.Sprintf("prompt %d", i),
		}); err != nil {
			t.Fatal(err)
		}
		for c := 1; c <= 8; c++ {
			if err := l.append(ctx, sid, EventUpdate, "", map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": fmt.Sprintf("t%d-%d ", i, c)},
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := l.append(ctx, sid, EventUpdate, "", map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    fmt.Sprintf("tc-%d", i),
			"title":         fmt.Sprintf("Run %d", i),
			"status":        "completed",
		}); err != nil {
			t.Fatal(err)
		}
		if err := l.append(ctx, sid, EventTurnEnd, "", map[string]any{
			"stopReason": "end_turn",
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Initial tail page should be truncated, start on a prompt boundary, and carry metaEvents.
	tail, err := l.historyPage(ctx, sid, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !tail.HasMore {
		t.Fatalf("expected HasMore=true on initial tail")
	}
	if len(tail.Events) == 0 || tail.Events[0].Type != EventPrompt {
		t.Fatalf("expected tail to start cleanly on prompt boundary, got %+v", tail.Events[0])
	}
	if len(tail.MetaEvents) != 1 || !isAvailableCommandsUpdate(tail.MetaEvents[0]) {
		t.Fatalf("expected available_commands_update in MetaEvents, got %+v", tail.MetaEvents)
	}

	// Walk backwards through all pages until HasMore is false.
	var all [][]Event
	all = append(all, tail.Events)
	cursor := tail.OldestSeq
	hasMore := tail.HasMore
	for hasMore {
		p, err := l.historyPage(ctx, sid, cursor, 20)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Events) == 0 {
			t.Fatalf("empty page while hasMore=true at cursor=%d", cursor)
		}
		if p.LastSeq >= cursor {
			t.Fatalf("overlap: page LastSeq=%d >= cursor=%d", p.LastSeq, cursor)
		}
		all = append(all, p.Events)
		cursor = p.OldestSeq
		hasMore = p.HasMore
	}

	// Flatten oldest-to-newest and verify all 25 prompts are present in strict order.
	var flat []Event
	for i := len(all) - 1; i >= 0; i-- {
		flat = append(flat, all[i]...)
	}
	var prevSeq int64
	prompts := 0
	for _, ev := range flat {
		if ev.Seq <= prevSeq {
			t.Fatalf("non-increasing seq %d after %d", ev.Seq, prevSeq)
		}
		prevSeq = ev.Seq
		if ev.Type == EventPrompt {
			prompts++
		}
	}
	if prompts != turns {
		t.Fatalf("reconstructed %d prompts, want %d", prompts, turns)
	}
	if prevSeq != tail.LastSeq {
		t.Fatalf("final seq = %d, want %d", prevSeq, tail.LastSeq)
	}
}

func TestSubscribeTailReceivesLiveEventsWithoutGap(t *testing.T) {
	t.Parallel()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sid := seedTestSession(t, st)
	l := newLog(st)
	ctx := context.Background()

	for i := 1; i <= 10; i++ {
		if err := l.append(ctx, sid, EventPrompt, "u1", map[string]any{"text": fmt.Sprintf("p%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	page, sub, err := l.subscribeTail(ctx, sid, 4, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if !page.HasMore || page.LastSeq != 10 {
		t.Fatalf("unexpected tail page: %+v", page)
	}
	if err := l.append(ctx, sid, EventPrompt, "u1", map[string]any{"text": "live"}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.C:
		if ev.Seq != 11 {
			t.Fatalf("live ev seq = %d, want 11", ev.Seq)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live event")
	}
}

func TestHistoryTailMidTurnCarriesPrompt(t *testing.T) {
	t.Parallel()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sid := seedTestSession(t, st)
	l := newLog(st)
	ctx := context.Background()

	if err := l.append(ctx, sid, EventPrompt, "u1", map[string]any{"text": "long task"}); err != nil {
		t.Fatal(err)
	}
	// A turn far longer than the page: the tail starts mid-turn.
	for i := 1; i <= 60; i++ {
		if err := l.append(ctx, sid, EventUpdate, "", map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": fmt.Sprintf("tc-%d", i), "status": "completed",
		}); err != nil {
			t.Fatal(err)
		}
	}
	tail, err := l.historyPage(ctx, sid, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !tail.HasMore || tail.Events[0].Type == EventPrompt {
		t.Fatalf("expected a truncated tail starting mid-turn, got %+v", tail.Events[0])
	}
	if len(tail.MetaEvents) != 1 || tail.MetaEvents[0].Type != EventPrompt || tail.MetaEvents[0].Seq != 1 {
		t.Fatalf("expected the turn's prompt in MetaEvents, got %+v", tail.MetaEvents)
	}

	// Once the turn ended inside the page, no prompt is carried.
	if err := l.append(ctx, sid, EventTurnEnd, "", map[string]any{"stopReason": "end_turn"}); err != nil {
		t.Fatal(err)
	}
	tail, err = l.historyPage(ctx, sid, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range tail.MetaEvents {
		if ev.Type == EventPrompt {
			t.Fatalf("unexpected prompt in MetaEvents after turn_end: %+v", tail.MetaEvents)
		}
	}
}
