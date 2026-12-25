package api_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/gempir/agenthold/internal/api/gen"
)

func (e *env) agentFor(c *client, name string) gen.Agent {
	e.t.Helper()
	var ag gen.Agent
	expect(e.t, "create agent", c.do("POST", "/agents", gen.AgentInput{Name: name}, &ag), 201)
	e.sandboxes.Wait()
	got := c.agent(ag.Id)
	if got.State != gen.SandboxStateRunning {
		e.t.Fatalf("agent state %s: %s", got.State, got.StateError)
	}
	return got
}

func (c *client) raw(method, path string, body io.Reader) *http.Response {
	c.t.Helper()
	req, _ := http.NewRequestWithContext(c.t.Context(), method, c.base+"/api/v1"+path, body)
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	return res
}

func TestTerminalWakesAgent(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.agentFor(alice, "term")
	expect(t, "stop", alice.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), 202)
	e.sandboxes.Wait()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1/agents/" + ag.Id + "/terminal?cols=80&rows=24"
	hdr := http.Header{"Origin": {e.srv.URL}}
	ws, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: alice.http, HTTPHeader: hdr})
	if res != nil && res.Body != nil {
		res.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.CloseNow() }()

	var out bytes.Buffer
	sentCmd := false
	var exit struct {
		Type    string `json:"type"`
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	for exit.Type != "exit" {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v (output %q)", err, out.String())
		}
		if typ == websocket.MessageBinary {
			out.Write(data)
			if !sentCmd {
				sentCmd = true
				_ = wsjson.Write(ctx, ws, map[string]any{"type": "resize", "cols": 100, "rows": 30})
				_ = ws.Write(ctx, websocket.MessageBinary, []byte("echo term-$((40+2)); for i in $(seq 1 150); do [ \"$(stty size)\" = \"30 100\" ] && break; sleep 0.02; done; stty size; exit 7\n"))
			}
			continue
		}
		if err := jsonUnmarshalTest(data, &exit); err != nil {
			t.Fatal(err)
		}
		if exit.Type == "error" {
			t.Fatalf("terminal error: %s", exit.Message)
		}
		if exit.Type == "status" && !sentCmd {
			continue
		}
	}
	if !strings.Contains(out.String(), "term-42") || !strings.Contains(out.String(), "30 100") || exit.Code != 7 {
		t.Fatalf("output %q exit %d", out.String(), exit.Code)
	}
	if got := alice.agent(ag.Id); got.State != gen.SandboxStateRunning {
		t.Fatalf("agent not woken: %s", got.State)
	}
}
