package session

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/store/db"
)

func TestClaudeInitProcClosedAfterInitialize(t *testing.T) {
	t.Parallel()
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	srvClosed := make(chan struct{})
	go func() {
		defer close(srvClosed)
		defer srv.Close()
		br := bufio.NewReader(srv)
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var msg struct {
				Type      string          `json:"type"`
				RequestID string          `json:"request_id"`
				Request   json.RawMessage `json:"request"`
			}
			if json.Unmarshal(line, &msg) != nil || msg.Type != "control_request" {
				continue
			}
			resp, _ := json.Marshal(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": msg.RequestID,
					"response": map[string]any{
						"claude_code_version": "2.1.358",
						"models": []map[string]any{
							{"value": "claude-sonnet-4-6", "displayName": "Sonnet 4.6"},
						},
					},
				},
			})
			_, _ = srv.Write(append(resp, '\n'))
		}
	}()

	p := &claudeProtoClient{
		procs: map[string]*claudeProc{},
		cfg:   map[string]*claudeSessionCfg{},
		done:  make(chan struct{}),
		spawn: func(context.Context, string, []string) (io.ReadWriteCloser, error) {
			return cli, nil
		},
	}
	defer p.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	initResp, opts, _, err := p.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if initResp.AgentInfo == nil || initResp.AgentInfo.Version != "2.1.358" || len(opts) == 0 {
		t.Fatalf("unexpected init result: resp=%+v opts=%+v", initResp, opts)
	}

	// The temporary initialize process must be closed immediately instead of
	// staying resident for the connection's lifetime.
	p.mu.Lock()
	remaining := p.initProc
	p.mu.Unlock()
	if remaining != nil {
		t.Fatalf("initProc was not cleared after Initialize")
	}
	select {
	case <-srvClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("initProc peer was not closed after Initialize")
	}
}

func TestIdleHarnessClosedAndReclaimed(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.script("resume")
	e.ok("hello")

	// Not idle yet: harness stays alive.
	if closed := e.m.closeIdleHarnesses(time.Now(), harnessIdleClose, nil); closed != 0 {
		t.Fatalf("closed %d harnesses while active, want 0", closed)
	}

	// Past idle threshold: harness process is closed to free VM RAM.
	if closed := e.m.closeIdleHarnesses(time.Now().Add(harnessIdleClose+time.Second), harnessIdleClose, nil); closed != 1 {
		t.Fatalf("closed %d idle harnesses, want 1", closed)
	}
	e.m.mu.Lock()
	conns := len(e.m.conns)
	e.m.mu.Unlock()
	if conns != 0 {
		t.Fatalf("remaining conns = %d, want 0", conns)
	}

	// Next prompt restarts the harness transparently and resumes the session.
	if r := e.ok("back again"); len(r.notices) != 0 {
		t.Fatalf("unexpected notices after idle harness restart: %q", r.notices)
	}

	// ReclaimIdleHarnesses honors the agent filter.
	if closed := e.m.ReclaimIdleHarnesses(time.Nanosecond, func(id string) bool { return id != agentID }); closed != 0 {
		t.Fatalf("filtered reclaim closed %d, want 0", closed)
	}
	time.Sleep(time.Millisecond)
	if closed := e.m.ReclaimIdleHarnesses(time.Nanosecond, func(id string) bool { return id == agentID }); closed != 1 {
		t.Fatalf("matching reclaim closed %d, want 1", closed)
	}
}

func TestLogCoalescesStreamingChunks(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	// Emit 25 rapid streaming text deltas followed by a turn_end.
	for i := range 25 {
		chunk := map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "x"},
		}
		if i == 0 {
			chunk["content"].(map[string]any)["text"] = "A"
		}
		if err := e.m.log.append(ctx, e.sid, EventUpdate, "", chunk); err != nil {
			t.Fatalf("append chunk %d: %v", i, err)
		}
	}
	if err := e.m.log.append(ctx, e.sid, EventTurnEnd, "", map[string]any{"stopReason": "end_turn"}); err != nil {
		t.Fatalf("append turn_end: %v", err)
	}

	rows, err := e.st.ListSessionEvents(ctx, db.ListSessionEventsParams{SessionID: e.sid, Seq: 0, Limit: 100})
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	// Leading-edge first chunk ("A") + 1 coalesced row ("xxxx...x") + turn_end = 3 rows
	// instead of 26 rows!
	if len(rows) > 4 {
		t.Fatalf("expected rapid streaming chunks to coalesce, got %d DB rows", len(rows))
	}
	var combined string
	for _, r := range rows {
		if r.Type == EventUpdate {
			if _, text, ok := parseTextChunk(json.RawMessage(r.Data)); ok {
				combined += text
			}
		}
	}
	want := "A" + strings.Repeat("x", 24)
	if combined != want {
		t.Fatalf("combined text = %q, want %q", combined, want)
	}
}
