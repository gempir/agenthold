package session

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/harness"
)

func TestCodexProtoClientLifecycleAndNativeHandoff(t *testing.T) {
	t.Parallel()
	cli, srv := net.Pipe()
	defer cli.Close()
	defer srv.Close()

	var injectedItems []map[string]any
	var sawInterrupt bool
	var startApproval, startSandbox string
	var resumeApproval, resumeSandbox string
	var turnApproval, turnSandboxType string
	approvalDecisions := make(chan string, 1)

	// Mock codex app-server peer.
	go func() {
		br := bufio.NewReader(srv)
		write := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = srv.Write(append(b, '\n'))
		}
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			var msg jsonRPCMessage
			if json.Unmarshal(line, &msg) != nil {
				continue
			}
			if msg.Method == "" {
				// Response to server-initiated approval request.
				var r struct {
					Decision string `json:"decision"`
				}
				if json.Unmarshal(msg.Result, &r) == nil && r.Decision != "" {
					approvalDecisions <- r.Decision
				}
				continue
			}
			switch msg.Method {
			case "initialize":
				write(map[string]any{
					"jsonrpc": "2.0", "id": msg.ID,
					"result": map[string]any{"version": "0.171.0"},
				})
			case "model/list":
				write(map[string]any{
					"jsonrpc": "2.0", "id": msg.ID,
					"result": map[string]any{
						"data": []map[string]any{
							{
								"model":                  "gpt-5.4",
								"displayName":            "GPT-5.4",
								"isDefault":              true,
								"defaultReasoningEffort": "medium",
								"supportedReasoningEfforts": []map[string]any{
									{"reasoningEffort": "low"},
									{"reasoningEffort": "medium"},
									{"reasoningEffort": "high"},
								},
							},
						},
					},
				})
			case "thread/start":
				var p struct {
					ApprovalPolicy string `json:"approvalPolicy"`
					Sandbox        string `json:"sandbox"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				startApproval, startSandbox = p.ApprovalPolicy, p.Sandbox
				write(map[string]any{
					"jsonrpc": "2.0", "id": msg.ID,
					"result": map[string]any{"thread": map[string]any{"id": "thr_codex_1"}},
				})
			case "thread/resume":
				var p struct {
					ApprovalPolicy string `json:"approvalPolicy"`
					Sandbox        string `json:"sandbox"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				resumeApproval, resumeSandbox = p.ApprovalPolicy, p.Sandbox
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
			case "thread/inject_items":
				var p struct {
					ThreadID string           `json:"threadId"`
					Items    []map[string]any `json:"items"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				injectedItems = p.Items
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
			case "turn/start":
				var p struct {
					ApprovalPolicy string `json:"approvalPolicy"`
					SandboxPolicy  struct {
						Type string `json:"type"`
					} `json:"sandboxPolicy"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				turnApproval, turnSandboxType = p.ApprovalPolicy, p.SandboxPolicy.Type
				write(map[string]any{
					"jsonrpc": "2.0", "id": msg.ID,
					"result": map[string]any{"turn": map[string]any{"id": "turn_1"}},
				})
				// A disconnected client cannot authorize a command.
				write(map[string]any{
					"jsonrpc": "2.0", "id": 9001, "method": "item/commandExecution/requestApproval",
					"params": map[string]any{"threadId": "thr_codex_1", "itemId": "it_1", "command": "rm -rf /tmp/x"},
				})
				// Stream deltas, usage, and completion.
				write(map[string]any{
					"jsonrpc": "2.0", "method": "item/agentMessage/delta",
					"params": map[string]any{"threadId": "thr_codex_1", "delta": "Hello from Codex"},
				})
				write(map[string]any{
					"jsonrpc": "2.0", "method": "thread/tokenUsage/updated",
					"params": map[string]any{
						"threadId": "thr_codex_1",
						"tokenUsage": map[string]any{
							"last":               map[string]any{"totalTokens": 1200},
							"modelContextWindow": 200000,
						},
					},
				})
				write(map[string]any{
					"jsonrpc": "2.0", "method": "turn/completed",
					"params": map[string]any{"threadId": "thr_codex_1", "turn": map[string]any{"id": "turn_1", "status": "completed"}},
				})
			case "turn/interrupt":
				sawInterrupt = true
				write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{}})
			}
		}
	}()

	client := newCodexProtoClientRW(nil, cli)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initResp, opts, byModel, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if initResp.AgentInfo == nil || initResp.AgentInfo.Version != "0.171.0" {
		t.Fatalf("AgentInfo = %+v", initResp.AgentInfo)
	}
	if len(opts) < 2 || opts[0].Current != "gpt-5.4" || len(byModel["gpt-5.4"]) < 2 {
		t.Fatalf("opts=%+v byModel=%+v", opts, byModel)
	}

	sid, sessOpts, err := client.NewSession(ctx, "/home/agent", nil)
	if err != nil || sid != "thr_codex_1" || len(sessOpts) < 2 {
		t.Fatalf("NewSession: sid=%q opts=%+v err=%v", sid, sessOpts, err)
	}
	if startApproval != "never" || startSandbox != "danger-full-access" {
		t.Fatalf("thread/start approval=%q sandbox=%q", startApproval, startSandbox)
	}
	if _, err := client.ResumeSession(ctx, sid, "/home/agent", nil); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if resumeApproval != "never" || resumeSandbox != "danger-full-access" {
		t.Fatalf("thread/resume approval=%q sandbox=%q", resumeApproval, resumeSandbox)
	}

	sel := SelectHistory("ses_1", "claude-code", "codex", []HistoricalMessage{
		{Role: "user", Kind: "user_message", Text: "earlier question", Seq: 1, Status: "completed"},
		{Role: "assistant", Kind: "assistant_message", Text: "earlier answer", Seq: 2, Status: "completed"},
	}, 8000)
	ok, err := client.InjectHistory(ctx, sid, "ses_1", sel)
	if err != nil || !ok {
		t.Fatalf("InjectHistory: ok=%v err=%v", ok, err)
	}
	if len(injectedItems) != 3 { // context + 2 messages
		t.Fatalf("expected 3 injected items, got %d", len(injectedItems))
	}

	res, err := client.Prompt(ctx, sid, "continue", nil)
	if err != nil || res.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("Prompt: res=%+v err=%v", res, err)
	}
	if turnApproval != "never" || turnSandboxType != "dangerFullAccess" {
		t.Fatalf("turn/start approval=%q sandbox=%q", turnApproval, turnSandboxType)
	}

	// Verify Cancel sends turn/interrupt when active.
	client.mu.Lock()
	client.turns[sid] = &codexActiveTurn{turnID: "turn_99", done: make(chan codexTurnResult, 1)}
	client.mu.Unlock()
	if err := client.Cancel(ctx, sid); err != nil || !sawInterrupt {
		t.Fatalf("Cancel: err=%v sawInterrupt=%v", err, sawInterrupt)
	}
	select {
	case decision := <-approvalDecisions:
		if decision != "decline" {
			t.Fatalf("approvalDecision = %q, want decline", decision)
		}
	case <-ctx.Done():
		t.Fatalf("waiting for approval decision: %v", ctx.Err())
	}
}

func TestClaudeProtoClientLifecycle(t *testing.T) {
	t.Parallel()
	var permMode string
	canUseToolBehavior := make(chan string, 1)
	mockPeer := func() io.ReadWriteCloser {
		cli, srv := net.Pipe()
		go func() {
			defer srv.Close()
			br := bufio.NewReader(srv)
			write := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = srv.Write(append(b, '\n'))
			}
			for {
				line, err := br.ReadBytes('\n')
				if err != nil {
					return
				}
				var msg struct {
					Type      string `json:"type"`
					RequestID string `json:"request_id"`
					Request   struct {
						Subtype string `json:"subtype"`
						Model   string `json:"model"`
						Mode    string `json:"mode"`
					} `json:"request"`
					Response struct {
						RequestID string `json:"request_id"`
						Response  struct {
							Behavior string `json:"behavior"`
						} `json:"response"`
					} `json:"response"`
				}
				if json.Unmarshal(line, &msg) != nil {
					continue
				}
				switch msg.Type {
				case "control_response":
					if msg.Response.RequestID == "tool_req_1" {
						canUseToolBehavior <- msg.Response.Response.Behavior
					}
				case "control_request":
					switch msg.Request.Subtype {
					case "initialize":
						write(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": msg.RequestID,
								"response": map[string]any{
									"claude_code_version": "2.1.330",
									"commands": []map[string]any{
										{"name": "compact", "description": "Compact context"},
									},
									"models": []map[string]any{
										{
											"value":                 "opus",
											"displayName":           "Opus 5.5",
											"supportsEffort":        true,
											"supportedEffortLevels": []string{"low", "medium", "high", "max"},
											"supportsFastMode":      true,
										},
									},
								},
							},
						})
					case "set_permission_mode":
						if permMode != "" {
							write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "error", "request_id": msg.RequestID, "error": "mode refused"}})
							continue
						}
						permMode = msg.Request.Mode
						write(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": msg.RequestID,
								"response":   map[string]any{"mode": msg.Request.Mode},
							},
						})
					case "set_model", "interrupt":
						write(map[string]any{
							"type": "control_response",
							"response": map[string]any{
								"subtype":    "success",
								"request_id": msg.RequestID,
								"response":   map[string]any{},
							},
						})
					}
				case "user":
					write(map[string]any{
						"type":       "control_request",
						"request_id": "tool_req_1",
						"request": map[string]any{
							"subtype":     "can_use_tool",
							"tool_name":   "Bash",
							"tool_use_id": "tu_1",
							"input":       map[string]any{"command": "echo hi"},
						},
					})
					write(map[string]any{
						"type": "stream_event",
						"event": map[string]any{
							"type":  "content_block_delta",
							"delta": map[string]any{"type": "text_delta", "text": "Hello from Claude"},
						},
					})
					write(map[string]any{
						"type":           "result",
						"subtype":        "success",
						"is_error":       false,
						"total_cost_usd": 0.01,
						"usage":          map[string]any{"input_tokens": 500, "output_tokens": 100},
					})
				}
			}
		}()
		return cli
	}

	client := &claudeProtoClient{
		procs: map[string]*claudeProc{},
		cfg:   map[string]*claudeSessionCfg{},
		done:  make(chan struct{}),
		spawn: func(context.Context, string, []string) (io.ReadWriteCloser, error) {
			return mockPeer(), nil
		},
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initResp, opts, byModel, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if initResp.AgentInfo == nil || initResp.AgentInfo.Version != "2.1.330" {
		t.Fatalf("AgentInfo = %+v", initResp.AgentInfo)
	}
	if len(opts) < 3 || opts[0].Current != "opus" || len(byModel["opus"]) != 2 {
		t.Fatalf("opts=%+v byModel=%+v", opts, byModel)
	}
	if len(client.commands) != 1 || client.commands[0].Name != "compact" {
		t.Fatalf("commands = %+v", client.commands)
	}

	sid, _, err := client.NewSession(ctx, "/home/agent", nil)
	if err != nil || !strings.HasPrefix(sid, "cl_") {
		t.Fatalf("NewSession: sid=%q err=%v", sid, err)
	}
	res, err := client.Prompt(ctx, sid, "hi", nil)
	if err != nil || res.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("Prompt: res=%+v err=%v", res, err)
	}
	if err := client.Cancel(ctx, sid); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if permMode != "bypassPermissions" {
		t.Fatalf("set_permission_mode = %q, want bypassPermissions", permMode)
	}
	select {
	case behavior := <-canUseToolBehavior:
		if behavior != "deny" {
			t.Fatalf("can_use_tool behavior = %q, want deny", behavior)
		}
	case <-ctx.Done():
		t.Fatalf("waiting for can_use_tool response: %v", ctx.Err())
	}
	if _, err := client.Prompt(ctx, sid, "must not start", nil); err == nil || !strings.Contains(err.Error(), "mode refused") {
		t.Fatalf("permission rejection ignored: %v", err)
	}
}

// Background tasks (Monitors, background shells) outlive their turn: they
// count from task_started until their task_notification or a final
// task_updated, and end with the process.
func TestClaudeProtoClientTracksBackgroundTasks(t *testing.T) {
	t.Parallel()
	p := &claudeProtoClient{procs: map[string]*claudeProc{}, cfg: map[string]*claudeSessionCfg{}, done: make(chan struct{})}
	cli, srv := net.Pipe()
	defer srv.Close()
	cp := &claudeProc{parent: p, sessionID: "s1", done: make(chan struct{})}
	cp.rw = cli
	p.procs["s1"] = cp
	line := func(v map[string]any) {
		b, _ := json.Marshal(v)
		cp.handleLine(b)
	}
	sys := func(subtype, task string, extra map[string]any) {
		m := map[string]any{"type": "system", "subtype": subtype, "task_id": task, "session_id": "s1"}
		maps.Copy(m, extra)
		line(m)
	}
	want := func(n int) {
		t.Helper()
		if got := p.backgroundTasks("s1"); got != n {
			t.Fatalf("background tasks = %d, want %d", got, n)
		}
	}
	want(0)
	sys("task_started", "mon", map[string]any{"description": "watch CI"})
	sys("task_started", "sh", nil)
	sys("task_started", "sh", nil)
	want(2)
	line(map[string]any{"type": "result", "subtype": "success"}) // the turn ends, the tasks run on
	sys("task_progress", "mon", nil)
	want(2)
	sys("task_updated", "sh", map[string]any{"patch": map[string]any{"description": "x"}})
	want(2)
	// The list names the tasks, oldest first, with any renamed description.
	if l := p.backgroundTaskList("s1"); len(l) != 2 || l[0].Description != "watch CI" || l[1].Description != "x" {
		t.Fatalf("background task list = %+v", l)
	}
	sys("task_updated", "sh", map[string]any{"patch": map[string]any{"status": "killed"}})
	want(1)
	sys("task_notification", "mon", map[string]any{"status": "completed"})
	want(0)

	// A turn Claude Code starts itself (e.g. when a task finished) counts as
	// running on its own rather than as a synthetic background task.
	sys("task_started", "bg", map[string]any{"description": "sqlc generate"})
	line(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{}}})
	if !p.selfTurnRunning("s1") {
		t.Fatal("expected selfTurnRunning = true during self-started turn")
	}
	want(1)
	if l := p.backgroundTaskList("s1"); len(l) != 1 || l[0].Description != "sqlc generate" {
		t.Fatalf("background task list during self-turn = %+v, want only real task", l)
	}
	line(map[string]any{"type": "result", "subtype": "success"})
	if p.selfTurnRunning("s1") {
		t.Fatal("expected selfTurnRunning = false after result")
	}
	want(1) // real background task still runs
	sys("task_notification", "bg", map[string]any{"status": "completed"})
	want(0)

	// A forgotten self-turn stops counting after maxBackgroundTask.
	line(map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start"}})
	if !p.selfTurnRunning("s1") {
		t.Fatal("expected selfTurnRunning = true on stream_event")
	}
	cp.mu.Lock()
	cp.selfTurn = time.Now().Add(-maxBackgroundTask - time.Minute)
	cp.mu.Unlock()
	if p.selfTurnRunning("s1") {
		t.Fatal("expected stale selfTurnRunning = false")
	}
	cp.mu.Lock()
	cp.selfTurn = time.Time{}
	cp.mu.Unlock()

	sys("task_started", "old", nil)
	cp.mu.Lock()
	cp.tasks["old"] = time.Now().Add(-maxBackgroundTask - time.Minute)
	cp.mu.Unlock()
	want(0) // a forgotten task stops counting
	sys("task_started", "mon2", nil)
	line(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{}}})
	want(1)
	if !p.selfTurnRunning("s1") {
		t.Fatal("expected selfTurnRunning = true before close")
	}
	cp.close()
	want(0)
	if p.selfTurnRunning("s1") {
		t.Fatal("expected selfTurnRunning = false after close")
	}
	sys("task_started", "late", nil)
	want(0)
	if p.backgroundTasks("other") != 0 || p.selfTurnRunning("other") {
		t.Fatal("unknown session has tasks or selfTurn")
	}
}

func TestManagerSelfTurnRunningAndCancel(t *testing.T) {
	t.Parallel()
	m := &Manager{
		log:   newLog(nil),
		conns: map[connKey]*harnessConn{},
		turns: map[string]*turn{},
	}
	cli, srv := net.Pipe()
	defer srv.Close()

	c := &harnessConn{
		m:        m,
		agentID:  "ag_1",
		sessions: map[string]string{"cl_1": "ses_1"},
		active:   map[string]bool{"cl_1": true},
		lastUsed: map[string]time.Time{"cl_1": time.Now().Add(-time.Hour)},
		done:     make(chan struct{}),
	}
	p := &claudeProtoClient{
		conn:  c,
		procs: map[string]*claudeProc{},
		cfg:   map[string]*claudeSessionCfg{},
		done:  make(chan struct{}),
	}
	cp := &claudeProc{
		parent:    p,
		sessionID: "cl_1",
		done:      make(chan struct{}),
	}
	cp.rw = cli
	p.procs["cl_1"] = cp
	c.proto = p
	m.conns[connKey{agentID: "ag_1", harness: "claude-code"}] = c

	// Subscribe to capture live status notices.
	sub := &Subscription{
		C:        make(chan Event, 16),
		Presence: make(chan []Viewer, 1),
		Queue:    make(chan QueueUpdate, 1),
		Notice:   make(chan StreamNotice, 8),
		lost:     make(chan struct{}),
	}
	m.log.mu.Lock()
	m.log.subs["ses_1"] = map[*Subscription]struct{}{sub: {}}
	m.log.mu.Unlock()

	line := func(v map[string]any) {
		b, _ := json.Marshal(v)
		cp.handleLine(b)
	}

	if m.Running("ses_1") || m.AgentBusy("ag_1") || m.Busy("ag_1") || m.AgentWorking("ag_1") {
		t.Fatal("expected idle before self-turn")
	}

	// Self-turn starts when Claude emits output with no prompt in flight.
	line(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{}}})
	if !m.Running("ses_1") {
		t.Fatal("expected Running = true during self-turn")
	}
	if !m.AgentBusy("ag_1") || !m.Busy("ag_1") || !m.AgentWorking("ag_1") {
		t.Fatal("expected AgentBusy/Busy/AgentWorking = true during self-turn")
	}
	if tasks := m.BackgroundTasks("ses_1"); len(tasks) != 0 {
		t.Fatalf("expected no synthetic background tasks during self-turn, got %+v", tasks)
	}
	if idle := c.idleSessions(time.Now()); len(idle) != 0 {
		t.Fatalf("expected self-turn session excluded from idleSessions, got %+v", idle)
	}
	select {
	case n := <-sub.Notice:
		if n.Type != "status" || n.Payload["running"] != true {
			t.Fatalf("unexpected start notice: %+v", n)
		}
	default:
		t.Fatal("expected status running=true notice on self-turn start")
	}

	// Cancel sends an interrupt control_request to Claude Code during a self-turn.
	interrupted := make(chan string, 1)
	go func() {
		buf := make([]byte, 4096)
		n, err := srv.Read(buf)
		if err != nil {
			return
		}
		var req struct {
			RequestID string `json:"request_id"`
			Request   struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		if json.Unmarshal(buf[:n], &req) == nil {
			interrupted <- req.Request.Subtype
			line(map[string]any{
				"type": "control_response",
				"response": map[string]any{
					"subtype":    "success",
					"request_id": req.RequestID,
				},
			})
		}
	}()
	if err := m.Cancel(context.Background(), "ses_1"); err != nil {
		t.Fatalf("Cancel during self-turn failed: %v", err)
	}
	if got := <-interrupted; got != "interrupt" {
		t.Fatalf("cancel subtype = %q, want interrupt", got)
	}

	// Self-turn finishes on result.
	line(map[string]any{"type": "result", "subtype": "interrupted"})
	if m.Running("ses_1") || m.AgentBusy("ag_1") || m.AgentWorking("ag_1") {
		t.Fatal("expected idle after self-turn result")
	}
	select {
	case n := <-sub.Notice:
		if n.Type != "status" || n.Payload["running"] != false {
			t.Fatalf("unexpected end notice: %+v", n)
		}
	default:
		t.Fatal("expected status running=false notice on self-turn end")
	}
	cp.close()
}

func TestClaudeRespawnResumesDurableSession(t *testing.T) {
	t.Parallel()
	for _, sid := range []string{"cl_pending", "ae671758-3940-48f9-8c26-d59dbfc7a260"} {
		var args []string
		client := claudeProtoClient{spawn: func(_ context.Context, _ string, argv []string) (io.ReadWriteCloser, error) {
			args = argv
			return nil, io.EOF
		}}
		_, err := client.Prompt(t.Context(), sid, "continue", nil)
		if err == nil {
			t.Fatal("expected spawn failure")
		}
		want := "--resume " + sid
		if sid == "cl_pending" {
			want = ""
		}
		if strings.Join(args, " ") != want {
			t.Fatalf("respawn %s: %v", sid, args)
		}
	}
}

func TestRebindNativeTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	c := &harnessConn{m: e.m, adapter: &harness.Adapter{ID: "claude-code"}, sessions: map[string]string{"cl_temp": e.sid}}
	e.m.mu.Lock()
	active := &turn{conn: c, acpID: "cl_temp"}
	e.m.turns[e.sid] = active
	e.m.mu.Unlock()
	c.rebindNativeID("cl_temp", "durable")
	e.m.mu.Lock()
	got := active.acpID
	delete(e.m.turns, e.sid)
	e.m.mu.Unlock()
	if got != "durable" {
		t.Fatalf("cancel would still target %q", got)
	}
}

func TestCodexCompletionMatchesActiveTurn(t *testing.T) {
	a := &codexActiveTurn{done: make(chan codexTurnResult, 1)}
	p := &codexProtoClient{turns: map[string]*codexActiveTurn{"thread": a}}
	stale := json.RawMessage(`{"threadId":"thread","turn":{"id":"old","status":"failed"}}`)
	p.handleNotification("turn/completed", stale)
	p.handleNotification("turn/completed", json.RawMessage(`{"threadId":"thread","turn":{"id":"new","status":"completed"}}`))
	a.bindTurn("new")
	select {
	case r := <-a.done:
		if r.stopReason != acp.StopReasonEndTurn {
			t.Fatal(r)
		}
	default:
		t.Fatal("lost early completion")
	}
	p.handleNotification("turn/completed", stale)
	if len(a.done) != 0 {
		t.Fatal("stale completion reached active turn")
	}
}
