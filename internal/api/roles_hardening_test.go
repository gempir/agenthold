package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/auth/authtest"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/store/db"
)

func (e *env) disable(userID string) {
	e.t.Helper()
	if err := e.store.SetUserDisabled(e.t.Context(), db.SetUserDisabledParams{Disabled: 1, UpdatedAt: 1, ID: userID}); err != nil {
		e.t.Fatal(err)
	}
}

// closedForPolicy reads ws until it fails and checks that the server closed
// it for a policy violation, within the recheck interval plus slack.
func closedForPolicy(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	for {
		_, _, err := ws.Read(ctx)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			t.Fatal("the connection outlived the downgrade")
		}
		if got := websocket.CloseStatus(err); got != websocket.StatusPolicyViolation {
			t.Fatalf("closed with %v (%v), want a policy violation", got, err)
		}
		return
	}
}

func (e *env) dialWS(c *client, path string) *websocket.Conn {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 10*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1" + path
	ws, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: c.http, HTTPHeader: http.Header{"Origin": {e.srv.URL}}})
	if res != nil && res.Body != nil {
		_ = res.Body.Close()
	}
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = ws.CloseNow() })
	return ws
}

func TestDisabledClosesLiveConnections(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	e, alice := tm.e, tm.alice
	ag := tm.agent.Id

	// 1. Terminal WebSocket.
	termWS := e.dialWS(alice, "/agents/"+ag+"/terminal?cols=80&rows=24")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for { // wait until the shell prints
		typ, _, err := termWS.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if typ == websocket.MessageBinary {
			break
		}
	}

	// 2. Session event stream WebSocket.
	var sess gen.Session
	expect(t, "session", alice.do("POST", "/agents/"+ag+"/sessions", map[string]string{}, &sess), 201)
	sessStream := e.stream(alice, sess.Id, 0)

	// 3. Service log stream WebSocket.
	expect(t, "put", alice.do("PUT", "/agents/"+ag+"/services/web", gen.ServiceInput{Command: "echo up; exec sleep 300"}, nil), 200)
	waitUntil(t, "running", 5*time.Second, func() bool { return e.serviceState(alice, ag, "web") == "running" })
	logWS := e.dialWS(alice, "/agents/"+ag+"/services/web/logs/stream?lines=10")

	// 4. Proxied preview WebSocket.
	app := startUpstream(t)
	ex := e.expose(alice, ag, app.port, "")
	ab := e.browser(alice, true)
	if r := get(t, ab, ex.Url, nil); r.status != 200 {
		t.Fatalf("owner: %d", r.status)
	}
	previewWS, _, err := websocket.Dial(ctx, strings.Replace(ex.Url, "http", "ws", 1)+"ws", &websocket.DialOptions{HTTPClient: ab})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = previewWS.CloseNow() }()
	if err := previewWS.Write(ctx, websocket.MessageText, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if _, b, err := previewWS.Read(ctx); err != nil || string(b) != "echo one" {
		t.Fatalf("echo %q %v", b, err)
	}

	// Disabling the user closes all four live streams.
	e.disable(tm.ids["alice"])
	closedForPolicy(t, termWS)
	closedForPolicy(t, sessStream.ws)
	closedForPolicy(t, logWS)

	rctx, rcancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer rcancel()
	for {
		if _, _, err := previewWS.Read(rctx); err != nil {
			if rctx.Err() != nil {
				t.Fatal("the proxied WebSocket outlived the downgrade")
			}
			return
		}
	}
}

func TestSessionMaxAge(t *testing.T) {
	t.Parallel()
	e := roleEnv(t, func(c *config.Config) {
		c.Auth.DefaultRole = config.RoleUser
		c.Auth.SessionMaxAge = 48 * time.Hour
	})
	now := time.Now()
	e.auth.SetClock(func() time.Time { return now })
	alice := e.login("alice", "Alice", "a@example.com")
	// Used every day, the session still ends at the cap.
	for range 3 {
		expect(t, "me", alice.do("GET", "/me", nil, nil), 200)
		now = now.Add(20 * time.Hour)
	}
	expect(t, "me after the cap", alice.do("GET", "/me", nil, nil), 401)

	// A session from before the cap, with a later expiry, ends at the cap too.
	bob := e.login("bob", "Bob", "b@example.com")
	if _, err := e.store.DB.Exec("UPDATE sessions SET created_at = created_at - 3*86400, expires_at = expires_at + 30*86400"); err != nil {
		t.Fatal(err)
	}
	expect(t, "old long session", bob.do("GET", "/me", nil, nil), 401)
}

func TestRoleMappingChangeSignsOut(t *testing.T) {
	t.Parallel()
	e := roleEnv(t, func(c *config.Config) {
		c.Auth.Providers[0].RoleAttributePath = "contains(roles[*], 'x') && 'Admin'"
		c.Auth.Providers[0].DefaultRole = config.RoleUser
	})
	alice, _ := e.oidcLogin(authtest.User{Subject: "a", Name: "A", Claims: map[string]any{"roles": []string{"x"}}})
	if !isOnly(alice.meFull(), "admin") {
		t.Fatal("not admin before")
	}
	restart := func(path string) error {
		cfg := &config.Config{PublicURL: e.srv.URL, Auth: config.Auth{Providers: []config.Provider{
			{ID: "oidc", Type: config.ProviderOIDC, Issuer: e.idp.URL, ClientID: e.idp.ClientID, RoleAttributePath: path, DefaultRole: config.RoleUser},
			{ID: "github", Type: config.ProviderGitHub, ClientID: e.github.ClientID},
		}}}
		config.ApplyDefaults(cfg)
		svc, err := auth.NewService(e.store, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return svc.ReconcileRoles(t.Context())
	}
	// The same mapping: the stored result stands, the session too.
	if err := restart("contains(roles[*], 'x') && 'Admin'"); err != nil {
		t.Fatal(err)
	}
	if !isOnly(alice.meFull(), "admin") {
		t.Fatal("an unchanged mapping changed the role")
	}
	// Another mapping: the old result is void and the user signs in again.
	const next = "contains(roles[*], 'y') && 'Admin'"
	if _, err := e.store.DB.Exec("CREATE TRIGGER fail_signout BEFORE DELETE ON sessions BEGIN SELECT RAISE(ABORT,'sign-out failed'); END"); err != nil {
		t.Fatal(err)
	}
	if err := restart(next); err == nil {
		t.Fatal("expected sign-out failure")
	}
	if _, err := e.store.DB.Exec("DROP TRIGGER fail_signout"); err != nil {
		t.Fatal(err)
	}
	if err := restart(next); err != nil {
		t.Fatal(err)
	}
	expect(t, "me after the mapping changed", alice.do("GET", "/me", nil, nil), 401)
	// Until then the old result no longer counts: the user has the default.
	var role string
	if err := e.store.DB.QueryRow("SELECT role FROM user_roles WHERE source = 'config'").Scan(&role); err != nil || role != "user" {
		t.Fatalf("stored role after the mapping changed = %q, %v", role, err)
	}
}
