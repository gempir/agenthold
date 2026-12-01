package session

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/store/db"
)

// updates are the session's logged updates of the given sessionUpdate kind.
func (e *env) updates(kind string) []map[string]any {
	e.t.Helper()
	rows, err := e.st.ListSessionEvents(context.Background(), db.ListSessionEventsParams{SessionID: e.sid, Limit: 1000})
	if err != nil {
		e.t.Fatal(err)
	}
	var out []map[string]any
	for _, r := range rows {
		if r.Type != EventUpdate {
			continue
		}
		var u map[string]any
		if json.Unmarshal([]byte(r.Data), &u) == nil && u["sessionUpdate"] == kind {
			out = append(out, u)
		}
	}
	return out
}

func TestPublishCommandsOncePerChange(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	conn := newHarnessConn(e.m, agentID, &harness.Adapter{ID: "claude-code"}, nil)
	cmds := []SlashCommand{{Name: "compact", Description: "Compact", InputHint: "focus"}}

	// Advertised before the session is bound: logged on bind.
	conn.setCommands("native-1", cmds)
	if got := e.updates("available_commands_update"); len(got) != 0 {
		t.Fatalf("logged before bind: %v", got)
	}
	conn.bind("native-1", e.sid)
	conn.setCommands("native-1", cmds) // unchanged: not logged again
	got := e.updates("available_commands_update")
	if len(got) != 1 || got[0]["harness"] != "claude-code" {
		t.Fatalf("updates %v", got)
	}
	list := got[0]["availableCommands"].([]any)
	c := list[0].(map[string]any)
	if c["name"] != "compact" || c["input"].(map[string]any)["hint"] != "focus" {
		t.Fatalf("command %v", c)
	}

	conn.setCommands("native-1", append(cmds, SlashCommand{Name: "context"}))
	if got := e.updates("available_commands_update"); len(got) != 2 {
		t.Fatalf("changed list not logged: %d", len(got))
	}
}

func TestClaudeCompactionAndContextUsage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	conn := newHarnessConn(e.m, agentID, &harness.Adapter{ID: "claude-code"}, nil)
	conn.bind("cl_1", e.sid)
	cp := &claudeProc{parent: &claudeProtoClient{conn: conn}, sessionID: "cl_1", done: make(chan struct{})}

	lines := []string{
		// Two model calls in one turn: the context is the last one's.
		`{"type":"assistant","message":{"model":"claude","usage":{"input_tokens":10,"cache_read_input_tokens":1000,"output_tokens":50},"content":[]}}`,
		`{"type":"assistant","message":{"model":"claude","usage":{"input_tokens":20,"cache_read_input_tokens":1100,"output_tokens":30},"content":[]}}`,
		`{"type":"result","subtype":"success","usage":{"input_tokens":30,"cache_read_input_tokens":2100,"output_tokens":80},"modelUsage":{"claude":{"contextWindow":200000}}}`,
		`{"type":"system","subtype":"status","status":"compacting"}`,
		`{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"manual","pre_tokens":1150,"post_tokens":300}}`,
		`{"type":"system","subtype":"status","status":null,"compact_result":"success"}`,
		`{"type":"system","subtype":"status","status":"compacting"}`,
		`{"type":"system","subtype":"status","status":null,"compact_result":"failed","compact_error":"Not enough messages to compact."}`,
	}
	for _, l := range lines {
		cp.handleLine([]byte(l))
	}

	usage := e.updates("usage_update")
	if len(usage) != 1 || usage[0]["used"] != float64(1150) || usage[0]["size"] != float64(200000) {
		t.Fatalf("usage %v", usage)
	}
	comp := e.updates("context_compaction")
	if len(comp) != 4 {
		t.Fatalf("compaction updates %v", comp)
	}
	if comp[0]["status"] != "in_progress" ||
		comp[1]["status"] != "completed" || comp[1]["trigger"] != "manual" || comp[1]["preTokens"] != float64(1150) || comp[1]["postTokens"] != float64(300) ||
		comp[2]["status"] != "in_progress" ||
		comp[3]["status"] != "failed" || comp[3]["error"] != "Not enough messages to compact." {
		t.Fatalf("compaction updates %v", comp)
	}
}

func TestParseCompact(t *testing.T) {
	for in, want := range map[string]struct {
		focus string
		ok    bool
	}{
		"/compact":                 {"", true},
		"  /compact keep the plan": {"keep the plan", true},
		"/compactor":               {"", false},
		"please /compact":          {"", false},
	} {
		focus, ok := parseCompact(in)
		if ok != want.ok || focus != want.focus {
			t.Errorf("parseCompact(%q) = %q, %v", in, focus, ok)
		}
	}
}

func TestCodexCompact(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	conn := newHarnessConn(e.m, agentID, &harness.Adapter{ID: "codex"}, nil)
	cli, srv := net.Pipe()
	defer srv.Close()
	methods := make(chan string, 8)
	go func() {
		br := bufio.NewReader(srv)
		write := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srv.Write(append(b, '\n'))
		}
		note := func(method string, params map[string]any) {
			write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
		}
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var msg jsonRPCMessage
			if json.Unmarshal(line, &msg) != nil || msg.Method == "" {
				continue
			}
			methods <- msg.Method
			switch msg.Method {
			case "thread/start":
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"thread": map[string]any{"id": "thr_1"}}})
			case "thread/compact/start":
				// As codex 0.171 reports it: a turn of its own.
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
				note("turn/started", map[string]any{"threadId": "thr_1", "turn": map[string]any{"id": "turn_c"}})
				note("item/started", map[string]any{"threadId": "thr_1", "item": map[string]any{"type": "contextCompaction", "id": "it_c"}})
				note("thread/tokenUsage/updated", map[string]any{"threadId": "thr_1", "tokenUsage": map[string]any{
					"last": map[string]any{"totalTokens": 20640}, "modelContextWindow": 475000,
				}})
				note("item/completed", map[string]any{"threadId": "thr_1", "item": map[string]any{"type": "contextCompaction", "id": "it_c"}, "contentTokenCount": nil})
				note("turn/completed", map[string]any{"threadId": "thr_1", "turn": map[string]any{"id": "turn_c", "status": "completed"}})
			}
		}
	}()
	client := newCodexProtoClientRW(conn, cli)
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sid, _, err := client.NewSession(ctx, "/home/agent", nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.bind(sid, e.sid)
	cmds := e.updates("available_commands_update")
	if len(cmds) != 1 || cmds[0]["harness"] != "codex" {
		t.Fatalf("commands %v", cmds)
	}

	res, err := client.Prompt(ctx, sid, "/compact keep the plan", nil)
	if err != nil || res.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("Prompt: %+v %v", res, err)
	}
	if m := []string{<-methods, <-methods}; m[1] != "thread/compact/start" {
		t.Fatalf("methods %v", m)
	}
	comp := e.updates("context_compaction")
	if len(comp) != 2 || comp[0]["status"] != "in_progress" || comp[1]["status"] != "completed" || comp[1]["trigger"] != "manual" {
		t.Fatalf("compaction %v", comp)
	}
	if u := e.updates("usage_update"); len(u) != 1 || u[0]["used"] != float64(20640) {
		t.Fatalf("usage %v", u)
	}
}
