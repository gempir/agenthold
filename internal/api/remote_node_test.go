package api_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/config"
)

// TestRemoteNodeTransport exercises every operation the controller proxies to a
// TLS-joined edge node (lifecycle, files, terminal, harness sessions, preview
// HTTP/WS proxy, cloning, app deploy/services, custom image layer builds, and
// admin overview stats). Together with the offline/move tests in nodes_test.go,
// move_test.go, clone_test.go, and overview_test.go, this covers the full
// remote node protocol in a single `go test ./...` pass.
func TestRemoteNodeTransport(t *testing.T) {
	t.Parallel()

	t.Run("LifecycleFilesAndTerminal", func(t *testing.T) {
		t.Parallel()
		e := newRemoteEnv(t)
		alice := e.login("alice", "Alice", "a@example.com")
		ag := e.fakeAgent(alice, "")
		if ag.NodeName == nil || *ag.NodeName != "edge" {
			t.Fatalf("expected remote edge node, got %+v", ag.NodeName)
		}

		// File write + read across the remote node tunnel.
		expect(t, "write file", alice.rawStatus("PUT", "/agents/"+ag.Id+"/files/content?path=hello.txt", "from-edge"), 204)
		res := alice.raw("GET", "/agents/"+ag.Id+"/files/content?path=hello.txt", nil)
		body := readAll(t, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || body != "from-edge" {
			t.Fatalf("read file: %d %q", res.StatusCode, body)
		}

		// Interactive terminal over WebSocket proxied through the edge node.
		ws := e.dialWS(alice, "/agents/"+ag.Id+"/terminal?cols=80&rows=24")
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if err := ws.Write(ctx, websocket.MessageBinary, []byte("echo edge-pty-ok\n")); err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		for !strings.Contains(out.String(), "edge-pty-ok") {
			typ, msg, err := ws.Read(ctx)
			if err != nil {
				t.Fatalf("terminal read: %v (got %q)", err, out.String())
			}
			if typ == websocket.MessageBinary {
				out.Write(msg)
			}
		}
		_ = ws.Close(websocket.StatusNormalClosure, "")

		// Stop, start, delete lifecycle.
		expect(t, "stop", alice.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), 202)
		e.sandboxes.Wait()
		if st := alice.agent(ag.Id).State; st != gen.SandboxStateSleeping {
			t.Fatalf("state after stop = %s", st)
		}
		expect(t, "start", alice.do("POST", "/agents/"+ag.Id+"/start", nil, nil), 202)
		e.sandboxes.Wait()
		if st := alice.agent(ag.Id).State; st != gen.SandboxStateRunning {
			t.Fatalf("state after start = %s", st)
		}
		expect(t, "delete", alice.do("DELETE", "/agents/"+ag.Id, nil, nil), 202)
		e.sandboxes.Wait()
		expect(t, "deleted", alice.do("GET", "/agents/"+ag.Id, nil, nil), 404)
	})

	t.Run("SessionAndHarness", func(t *testing.T) {
		t.Parallel()
		e := newRemoteEnv(t)
		alice := e.login("alice", "Alice", "a@example.com")
		ag := e.fakeAgent(alice, "")
		var sess gen.Session
		expect(t, "create session", alice.do("POST", "/agents/"+ag.Id+"/sessions", map[string]string{}, &sess), 201)
		st := e.stream(alice, sess.Id, 0)
		target := filepath.Join(e.home(ag.Id), "note.txt")
		expect(t, "prompt", alice.do("POST", "/sessions/"+sess.Id+"/prompt", map[string]string{"text": "write " + target + " remote-ok"}, nil), 202)
		st.until(isType("turn_end"))
		e.sessions.Wait()
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "remote-ok\n" {
			t.Fatalf("written file = %q, %v", got, err)
		}
	})

	t.Run("PreviewProxyHTTPAndWS", func(t *testing.T) {
		t.Parallel()
		e := newRemoteEnv(t)
		alice := e.login("alice", "Alice", "a@example.com")
		ag := e.fakeAgent(alice, "")
		app := startUpstream(t)
		ex := e.expose(alice, ag.Id, app.port, "")

		// Sleep the agent first so preview must wake it over the edge node.
		expect(t, "stop", alice.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), 202)
		e.sandboxes.Wait()

		ab := e.browser(alice, true)
		if r := get(t, ab, ex.Url, nil); r.status != http.StatusOK {
			t.Fatalf("preview HTTP: %d %q", r.status, r.body)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		ws, _, err := websocket.Dial(ctx, strings.Replace(ex.Url, "http", "ws", 1)+"ws", &websocket.DialOptions{HTTPClient: ab})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ws.CloseNow() }()
		if err := ws.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
			t.Fatal(err)
		}
		if _, msg, err := ws.Read(ctx); err != nil || string(msg) != "echo ping" {
			t.Fatalf("preview WS: %q %v", msg, err)
		}
	})

	t.Run("CloneAndTemplate", func(t *testing.T) {
		t.Parallel()
		tm := newRemoteTeam(t)
		e, alice := tm.e, tm.alice
		expect(t, "write", alice.rawStatus("PUT", "/agents/"+tm.agent.Id+"/files/content?path=seed.txt", "cloned-over-tls"), 204)
		dst := e.cloneOf(alice, tm.agent, "edge-clone", false)
		expect(t, "start clone", alice.do("POST", "/agents/"+dst.Id+"/start", nil, nil), 202)
		e.sandboxes.Wait()
		res := alice.raw("GET", "/agents/"+dst.Id+"/files/content?path=seed.txt", nil)
		body := readAll(t, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK || body != "cloned-over-tls" {
			t.Fatalf("clone file: %d %q", res.StatusCode, body)
		}
	})

	t.Run("AppDeployAndServices", func(t *testing.T) {
		t.Parallel()
		tm := newRemoteTeam(t)
		e, alice := tm.e, tm.alice
		ag := tm.agent.Id
		writeSite(t, e.home(ag), "site", "<h1>edge-app</h1>")
		var app gen.App
		expect(t, "create app", alice.do("POST", "/apps", gen.AppInput{Name: "edgeapp"}, &app), 201)
		e.sandboxes.Wait()
		var res gen.DeployResult
		in := gen.DeployInput{SourceAgentId: ag, SourceDir: "site", Command: pyServer, Port: freePort(t)}
		expect(t, "deploy", alice.do("POST", "/apps/"+app.Id+"/deploy", in, &res), 200)
		if !res.Ready || res.Url == nil {
			t.Fatalf("deploy = %+v", res)
		}
		if r := get(t, e.browser(alice, true), *res.Url+"index.html", nil); r.status != http.StatusOK || r.body != "<h1>edge-app</h1>" {
			t.Fatalf("served: %d %q", r.status, r.body)
		}
	})

	t.Run("CustomImageBuild", func(t *testing.T) {
		t.Parallel()
		e := newRemoteEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"ops@example.com"} })
		ops := e.login("ops", "Ops", "ops@example.com")
		var img gen.CustomImage
		expect(t, "create image", ops.do("POST", "/images", gen.ImageInput{
			Name:        "Edge Layer",
			AptPackages: &[]string{"jq"},
			SetupScript: ptr("echo edge-layer"),
		}, &img), 201)
		var started []gen.ImageBuild
		expect(t, "build", ops.do("POST", "/images/"+img.Id+"/builds", nil, &started), 202)
		b := waitImageBuildReady(t, ops, img.Id, started[0].Id)
		if b.Status != gen.ImageBuildDetailStatusReady {
			t.Fatalf("edge image build = %+v", b)
		}
		var ag gen.Agent
		expect(t, "agent with custom image", ops.do("POST", "/agents", gen.AgentInput{
			Name: "edge-custom", Harness: ptr("fake"), ImageId: &img.Id,
		}, &ag), 201)
		e.sandboxes.Wait()
		if got := ops.agent(ag.Id); got.State != gen.SandboxStateRunning {
			t.Fatalf("agent = %+v", got)
		}
	})

	t.Run("OverviewAndCapacity", func(t *testing.T) {
		t.Parallel()
		e, ops, _ := remoteOverviewEnv(t)
		ag := e.fakeAgent(ops, "")
		o := ops.overview()
		if len(o.Nodes) != 1 || !o.Nodes[0].Online || o.Nodes[0].Name != "edge" || o.Nodes[0].Cpus == nil || o.Nodes[0].MemoryTotalBytes == nil || o.Nodes[0].Version == nil {
			t.Fatalf("edge overview nodes = %+v", o.Nodes)
		}
		if m := machineOf(t, o, ag.Id); m.Usage == nil || m.State != gen.SandboxStateRunning {
			t.Fatalf("edge overview machine = %+v", m)
		}
	})
}
