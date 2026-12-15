package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/gempir/agenthold/internal/api/gen"
)

func waitUntil(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (e *env) serviceState(c *client, machineID, name string) string {
	var s gen.Service
	if c.do("GET", "/agents/"+machineID+"/services/"+name, nil, &s) != 200 || s.Status == nil {
		return ""
	}
	return string(s.Status.State)
}

func TestServicesCRUDAndLogs(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	e, alice, bob, dave := tm.e, tm.alice, tm.bob, tm.dave
	ag := tm.agent.Id
	tm.share("bob")
	base := "/agents/" + ag + "/services"

	var list gen.ServiceList
	expect(t, "list empty", alice.do("GET", base, nil, &list), 200)
	if !list.Running || len(list.Services) != 0 {
		t.Fatalf("list = %+v", list)
	}
	in := gen.ServiceInput{Command: "echo hello $WHO; exec sleep 300", Env: &map[string]string{"WHO": "svc"}}
	expect(t, "shared user cannot write", bob.do("PUT", base+"/web", in, nil), 403)
	expect(t, "stranger", dave.do("PUT", base+"/web", in, nil), 404)
	expect(t, "bad name", alice.do("PUT", base+"/Bad_Name", in, nil), 400)
	expect(t, "bad env", alice.do("PUT", base+"/web", gen.ServiceInput{Command: "x", Env: &map[string]string{"1X": "y"}}, nil), 400)
	var s gen.Service
	expect(t, "put", alice.do("PUT", base+"/web", in, &s), 200)
	if !s.Enabled || s.Env["WHO"] != "svc" {
		t.Fatalf("service = %+v", s)
	}
	waitUntil(t, "running", 5*time.Second, func() bool { return e.serviceState(bob, ag, "web") == "running" })

	waitUntil(t, "log line", 5*time.Second, func() bool {
		res := bob.raw("GET", "/agents/"+ag+"/services/web/logs?lines=5", nil)
		body := readAll(t, res.Body)
		_ = res.Body.Close()
		return res.StatusCode == http.StatusOK && strings.Contains(body, "hello svc")
	})
	if _, err := os.Stat(filepath.Join(e.home(ag), ".agenthold/services/web/log")); err != nil {
		t.Fatal("no log file on the home disk")
	}

	// Follow over a WebSocket.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1/agents/" + ag + "/services/web/logs/stream?lines=10"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: bob.http})
	if err != nil {
		t.Fatal(err)
	}
	_, msg, err := ws.Read(ctx)
	if err != nil || !strings.Contains(string(msg), "hello svc") {
		t.Fatalf("stream: %q %v", msg, err)
	}
	// A restart is followed live.
	expect(t, "restart", alice.do("POST", base+"/web/restart", nil, &s), 200)
	var seen strings.Builder
	for !strings.Contains(seen.String(), "restarting") {
		_, msg, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("follow: %v (got %q)", err, seen.String())
		}
		seen.Write(msg)
	}
	_ = ws.Close(websocket.StatusNormalClosure, "")

	expect(t, "stop", alice.do("POST", base+"/web/stop", nil, &s), 200)
	if s.Enabled || s.Status == nil || s.Status.State != gen.ServiceStatusStateStopped {
		t.Fatalf("stopped = %+v", s)
	}
	expect(t, "start", alice.do("POST", base+"/web/start", nil, &s), 200)
	waitUntil(t, "running again", 5*time.Second, func() bool { return e.serviceState(alice, ag, "web") == "running" })

	// Sleep: services are down; waking brings enabled ones back from the boot files.
	expect(t, "stop agent", alice.do("POST", "/agents/"+ag+"/stop", nil, nil), 202)
	e.sandboxes.Wait()
	expect(t, "list asleep", alice.do("GET", base, nil, &list), 200)
	if list.Running || len(list.Services) != 1 || list.Services[0].Status != nil {
		t.Fatalf("asleep list = %+v", list)
	}
	expect(t, "logs asleep", alice.do("GET", base+"/web/logs", nil, nil), 409)
	expect(t, "start agent", alice.do("POST", "/agents/"+ag+"/start", nil, nil), 202)
	e.sandboxes.Wait()
	waitUntil(t, "running after boot", 10*time.Second, func() bool { return e.serviceState(alice, ag, "web") == "running" })

	expect(t, "delete", alice.do("DELETE", base+"/web", nil, nil), 204)
	expect(t, "deleted", alice.do("GET", base+"/web", nil, nil), 404)
	expect(t, "list", alice.do("GET", base, nil, &list), 200)
	if len(list.Services) != 0 {
		t.Fatalf("after delete: %+v", list)
	}
}

func readAll(t *testing.T, res io.Reader) string {
	t.Helper()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := res.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			return b.String()
		}
	}
}

func (e *env) tool(agentID, tool string, args any) (string, error) {
	e.t.Helper()
	b, _ := json.Marshal(args)
	ctx, cancel := context.WithTimeout(e.t.Context(), 2*time.Minute)
	defer cancel()
	out, err := e.platform.Call(ctx, agentID, "", tool, b)
	if err != nil {
		return "", err
	}
	s, _ := out.(string)
	return s, nil
}

func TestServiceTools(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	e := tm.e
	ag := tm.agent.Id
	out, err := e.tool(ag, "start_service", map[string]any{"name": "dev", "command": "echo up; exec sleep 300"})
	if err != nil || !strings.Contains(out, "running") {
		t.Fatalf("start_service: %q %v", out, err)
	}
	out, err = e.tool(ag, "list_services", nil)
	if err != nil || !strings.Contains(out, `"name": "dev"`) {
		t.Fatalf("list_services: %q %v", out, err)
	}
	waitUntil(t, "log", 5*time.Second, func() bool {
		out, _ = e.tool(ag, "service_logs", map[string]any{"name": "dev"})
		return strings.Contains(out, "up")
	})
	if out, err = e.tool(ag, "stop_service", map[string]any{"name": "dev"}); err != nil {
		t.Fatal(err)
	}
	if st := e.serviceState(tm.alice, ag, "dev"); st != "stopped" {
		t.Fatalf("after stop_service: %s", st)
	}
	var tools []map[string]any
	res, _ := e.platform.Call(t.Context(), ag, "", "_list_tools", nil)
	b, _ := json.Marshal(res)
	_ = json.Unmarshal(b, &tools)
	var desc string
	for _, tl := range tools {
		if tl["name"] == "start_service" {
			desc, _ = tl["description"].(string)
		}
	}
	if !strings.Contains(desc, "stopped when your harness ends") || !strings.Contains(desc, "expose_port") {
		t.Fatalf("start_service description: %q", desc)
	}
}
