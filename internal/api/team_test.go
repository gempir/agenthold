package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/store/db"
)

// team: alice owns an agent; bob, carol and dave have signed in.
type team struct {
	e                       *env
	alice, bob, carol, dave *client
	ids, emails             map[string]string // name -> user id, email
	agent                   gen.Agent
}

func newTeam(t *testing.T) *team {
	t.Helper()
	return newTeamOn(t, newEnv(t))
}

func newRemoteTeam(t *testing.T) *team {
	t.Helper()
	return newTeamOn(t, newRemoteEnv(t))
}

func newTeamOn(t *testing.T, e *env) *team {
	t.Helper()
	tm := &team{e: e, ids: map[string]string{}, emails: map[string]string{}}
	tm.alice = e.login("alice", "Alice", "a@example.com")
	tm.bob = e.login("bob", "Bob", "b@example.com")
	tm.carol = e.login("carol", "Carol", "c@example.com")
	tm.dave = e.login("dave", "Dave", "d@example.com")
	for name, c := range map[string]*client{"alice": tm.alice, "bob": tm.bob, "carol": tm.carol, "dave": tm.dave} {
		u := c.me()
		tm.ids[name], tm.emails[name] = u.Id, u.Email
	}
	expect(t, "agent", tm.alice.do("POST", "/agents", gen.AgentInput{Name: "shared", Harness: ptr("fake")}, &tm.agent), 201)
	e.sandboxes.Wait()
	return tm
}

// join gives a user access to an agent the only way there is: the agent
// becomes a team agent (of a team of its own) and the user a member of that
// team.
func (e *env) join(agentID, userID string) {
	e.t.Helper()
	team, role := "tm_"+agentID, "r-"+agentID
	for _, q := range []struct {
		query string
		args  []any
	}{
		{`INSERT OR IGNORE INTO roles (name, description, builtin, created_at, updated_at) VALUES (?, '', 0, 0, 0)`, []any{role}},
		{`INSERT OR IGNORE INTO teams (id, name, description, created_at, updated_at) VALUES (?, ?, '', 0, 0)`, []any{team, team}},
		{`INSERT OR IGNORE INTO team_roles (team_id, role, access) VALUES (?, ?, 'member')`, []any{team, role}},
		{`INSERT OR IGNORE INTO user_roles (user_id, source, role) VALUES (?, 'manual', ?)`, []any{userID, role}},
		{`UPDATE agents SET kind = 'team', team_id = ?, login_user_id = '' WHERE id = ?`, []any{team, agentID}},
	} {
		if _, err := e.store.DB.ExecContext(e.t.Context(), q.query, q.args...); err != nil {
			e.t.Fatal(err)
		}
	}
}

// leave takes a user out of an agent's team again.
func (e *env) leave(agentID, userID string) {
	e.t.Helper()
	if _, err := e.store.DB.ExecContext(e.t.Context(), `DELETE FROM user_roles WHERE user_id = ? AND role = ?`, userID, "r-"+agentID); err != nil {
		e.t.Fatal(err)
	}
}

// join makes who a member of alice's agent's team.
func (tm *team) join(who string) {
	tm.e.t.Helper()
	tm.e.join(tm.agent.Id, tm.ids[who])
}

// leave takes who out of the team again.
func (tm *team) leave(who string) {
	tm.e.t.Helper()
	tm.e.leave(tm.agent.Id, tm.ids[who])
}

// TestAccessMatrix checks the agent endpoints for the owner, a team member
// and a stranger, server-side.
func TestAccessMatrix(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	tm.join("bob")
	ag := tm.agent.Id
	var sess gen.Session
	tm.alice.do("POST", "/agents/"+ag+"/sessions", map[string]string{}, &sess)

	type call struct {
		name, method, path string
		body               any
		owner              bool // owner only; otherwise team members may too
	}
	calls := []call{
		{"get agent", "GET", "/agents/" + ag, nil, false},
		{"list sessions", "GET", "/agents/" + ag + "/sessions", nil, false},
		{"get session", "GET", "/sessions/" + sess.Id, nil, false},
		{"session events", "GET", "/sessions/" + sess.Id + "/events", nil, false},
		{"list files", "GET", "/agents/" + ag + "/files", nil, false},
		{"harness state", "GET", "/agents/" + ag + "/harness", nil, false},
		{"schedules", "GET", "/agents/" + ag + "/schedules", nil, false},
		{"create session", "POST", "/agents/" + ag + "/sessions", map[string]string{}, false},
		{"prompt", "POST", "/sessions/" + sess.Id + "/prompt", map[string]string{"text": "hi"}, false},
		{"upload", "PUT", "/agents/" + ag + "/files/content?path=x.txt", "data", false},
		{"mkdir", "POST", "/agents/" + ag + "/files/mkdir", map[string]string{"path": "d"}, false},
		{"patch agent", "PATCH", "/agents/" + ag, gen.AgentPatch{IdleMinutes: ptr(20)}, true},
		{"audit", "GET", "/agents/" + ag + "/audit", nil, true},
		{"webhook", "POST", "/agents/" + ag + "/webhooks", gen.WebhookInput{Name: "h", PromptTemplate: "go"}, true},
		{"clone", "POST", "/agents/" + ag + "/clone", gen.CloneInput{Name: "copy"}, true},
	}
	users := []struct {
		name   string
		c      *client
		access string // none, member, owner
	}{{"dave (stranger)", tm.dave, "none"}, {"bob (member)", tm.bob, "member"}, {"alice (owner)", tm.alice, "owner"}}

	for _, u := range users {
		for _, c := range calls {
			t.Run(u.name+"/"+c.name, func(t *testing.T) {
				var status int
				if s, ok := c.body.(string); ok {
					res := u.c.raw(c.method, c.path, strings.NewReader(s))
					res.Body.Close()
					status = res.StatusCode
				} else {
					status = u.c.do(c.method, c.path, c.body, nil)
				}
				tm.e.sessions.Wait()
				tm.e.sandboxes.Wait()
				allowed := u.access == "owner" || (u.access == "member" && !c.owner)
				switch {
				case allowed && status >= 400:
					t.Fatalf("status %d, want success", status)
				case !allowed && u.access == "none" && status != http.StatusNotFound:
					t.Fatalf("status %d, want 404 for someone without access", status)
				case !allowed && u.access == "member" && status != http.StatusForbidden:
					t.Fatalf("status %d, want 403", status)
				}
			})
		}
	}

	// State-changing calls, checked once each.
	expect(t, "stranger stops", tm.dave.do("POST", "/agents/"+ag+"/stop", nil, nil), 404)
	expect(t, "member stops", tm.bob.do("POST", "/agents/"+ag+"/stop", nil, nil), 202)
	tm.e.sandboxes.Wait()
	expect(t, "member starts", tm.bob.do("POST", "/agents/"+ag+"/start", nil, nil), 202)
	tm.e.sandboxes.Wait()
	expect(t, "member resets", tm.bob.do("POST", "/agents/"+ag+"/rebuild", nil, nil), 403)
	expect(t, "member deletes", tm.bob.do("DELETE", "/agents/"+ag, nil, nil), 403)
	expect(t, "stranger deletes", tm.dave.do("DELETE", "/agents/"+ag, nil, nil), 404)
	for _, tc := range []struct {
		name, path string
		c          *client
		want       int
	}{
		{"stranger terminal", "", tm.dave, http.StatusNotFound},
		{"member harness login", "?auth=x", tm.bob, http.StatusForbidden},
	} {
		r := tc.c.raw("GET", "/agents/"+ag+"/terminal"+tc.path, nil)
		r.Body.Close()
		expect(t, tc.name, r.StatusCode, tc.want)
	}
	// The member's terminal is not refused (a plain GET is not a WebSocket upgrade).
	r := tm.bob.raw("GET", "/agents/"+ag+"/terminal", nil)
	r.Body.Close()
	if r.StatusCode == http.StatusForbidden || r.StatusCode == http.StatusNotFound {
		t.Fatalf("member terminal: %d", r.StatusCode)
	}
	expect(t, "owner resets", tm.alice.do("POST", "/agents/"+ag+"/rebuild", nil, nil), 202)
	tm.e.sandboxes.Wait()
	expect(t, "owner deletes", tm.alice.do("DELETE", "/agents/"+ag, nil, nil), 202)
	tm.e.sandboxes.Wait()
	expect(t, "deleted", tm.bob.do("GET", "/agents/"+ag, nil, nil), 404)
}

func TestTeamMemberWatchesLiveSession(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	tm.join("bob")
	tm.join("carol")
	e := tm.e
	var sess gen.Session
	expect(t, "member creates session", tm.carol.do("POST", "/agents/"+tm.agent.Id+"/sessions", map[string]string{}, &sess), 201)

	watcher := e.stream(tm.bob, sess.Id, 0)
	op := e.stream(tm.carol, sess.Id, 0)
	expect(t, "stranger prompts", tm.dave.do("POST", "/sessions/"+sess.Id+"/prompt", map[string]string{"text": "hi"}, nil), 404)
	expect(t, "member prompts", tm.carol.do("POST", "/sessions/"+sess.Id+"/prompt", map[string]string{"text": "slow 5"}, nil), 202)

	got := watcher.until(isType("turn_end"))
	op.until(isType("turn_end"))
	if !strings.Contains(text(got), "chunk 5") || got[0].Data["user"].(map[string]any)["name"] != "Carol" {
		t.Fatalf("watcher saw %q (prompt by %v)", text(got), got[0].Data["user"])
	}

	// Presence: everyone watching is listed with their role.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1/sessions/" + sess.Id + "/stream?after=999999"
	ws, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: tm.alice.http, HTTPHeader: http.Header{"Origin": {e.srv.URL}}})
	if res != nil && res.Body != nil {
		res.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.CloseNow() }()
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			Type    string `json:"type"`
			Viewers []struct {
				Name, Role string
			} `json:"viewers"`
		}
		_ = json.Unmarshal(data, &m)
		if m.Type != "presence" {
			continue
		}
		names := []string{}
		for _, v := range m.Viewers {
			names = append(names, v.Name+":"+v.Role)
		}
		if strings.Join(names, ",") == "Alice:owner,Bob:member,Carol:member" {
			break
		}
	}

	// The audit log records who prompted what.
	var entries []gen.AuditEntry
	expect(t, "audit", tm.alice.do("GET", "/agents/"+tm.agent.Id+"/audit", nil, &entries), 200)
	found := false
	for _, en := range entries {
		if en.Action == "session.prompt" && en.User.Name == "Carol" && en.Details["text"] == "slow 5" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no prompt entry for Carol: %+v", entries)
	}

	// Leaving the team ends a live view.
	tm.leave("bob")
	rctx, rcancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer rcancel()
	for {
		if _, _, err := watcher.ws.Read(rctx); err != nil {
			if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Fatalf("stream ended with %v, want policy violation", err)
			}
			break
		}
	}
}

func TestAdminCanAccessOtherUsersAgent(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(c *config.Config) {
		c.Auth.Admins = []string{"ops@example.com"}
	})
	ops := e.login("ops", "Ops", "ops@example.com")
	alice := e.login("alice", "Alice", "alice@example.com")
	dave := e.login("dave", "Dave", "dave@example.com")

	var ag gen.Agent
	expect(t, "alice creates agent", alice.do("POST", "/agents", gen.AgentInput{
		Name:         "alice-box",
		Harness:      ptr("fake"),
		Instructions: ptr("owner note"),
	}, &ag), 201)
	e.sandboxes.Wait()

	var sess gen.Session
	expect(t, "alice creates session", alice.do("POST", "/agents/"+ag.Id+"/sessions", map[string]string{"title": "Alice thread"}, &sess), 201)

	// GET /agents stays scoped to the admin's own + team agents.
	var adminAgents []gen.Agent
	expect(t, "admin list agents", ops.do("GET", "/agents", nil, &adminAgents), 200)
	if len(adminAgents) != 0 {
		t.Fatalf("expected 0 listed agents for admin, got %d", len(adminAgents))
	}

	// Non-admin stranger still gets 404.
	expect(t, "stranger get agent", dave.do("GET", "/agents/"+ag.Id, nil, nil), 404)
	expect(t, "stranger list sessions", dave.do("GET", "/agents/"+ag.Id+"/sessions", nil, nil), 404)

	// Admin can inspect and manage another user's agent with owner-level role.
	var got gen.Agent
	expect(t, "admin get agent", ops.do("GET", "/agents/"+ag.Id, nil, &got), 200)
	if got.Role != gen.AgentRoleOwner || got.Owner.Email != "alice@example.com" || got.Instructions == nil || *got.Instructions != "owner note" {
		t.Fatalf("admin got agent = %+v", got)
	}

	var sessions []gen.Session
	expect(t, "admin list sessions", ops.do("GET", "/agents/"+ag.Id+"/sessions", nil, &sessions), 200)
	if len(sessions) != 1 || sessions[0].Id != sess.Id {
		t.Fatalf("admin sessions = %+v", sessions)
	}
	expect(t, "admin get session", ops.do("GET", "/sessions/"+sess.Id, nil, nil), 200)
	expect(t, "admin session events", ops.do("GET", "/sessions/"+sess.Id+"/events", nil, nil), 200)
	expect(t, "admin list files", ops.do("GET", "/agents/"+ag.Id+"/files", nil, nil), 200)
	expect(t, "admin audit log", ops.do("GET", "/agents/"+ag.Id+"/audit", nil, nil), 200)
	expect(t, "admin patch agent", ops.do("PATCH", "/agents/"+ag.Id, gen.AgentPatch{IdleMinutes: ptr(30)}, nil), 200)

	// Admin terminal is not refused.
	r := ops.raw("GET", "/agents/"+ag.Id+"/terminal", nil)
	r.Body.Close()
	if r.StatusCode == http.StatusForbidden || r.StatusCode == http.StatusNotFound {
		t.Fatalf("admin terminal status = %d", r.StatusCode)
	}

	// Admin can prompt and control lifecycle.
	expect(t, "admin prompt", ops.do("POST", "/sessions/"+sess.Id+"/prompt", map[string]string{"text": "hi"}, nil), 202)
	e.sessions.Wait()
	expect(t, "admin stop", ops.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), 202)
	e.sandboxes.Wait()
	expect(t, "admin start", ops.do("POST", "/agents/"+ag.Id+"/start", nil, nil), 202)
	e.sandboxes.Wait()

	// Admin cloning another user's agent does not copy the owner's account login.
	var cloned gen.Agent
	expect(t, "admin clone", ops.do("POST", "/agents/"+ag.Id+"/clone", gen.CloneInput{Name: "ops-copy"}, &cloned), 201)
	e.sandboxes.Wait()
	if cloned.Owner.Email != "ops@example.com" || cloned.Login.User != nil {
		t.Fatalf("cloned agent = %+v", cloned)
	}

	// If ops is in the agent's team, GET /agents returns owner role consistently.
	e.join(ag.Id, ops.me().Id)
	expect(t, "admin list agents with membership", ops.do("GET", "/agents", nil, &adminAgents), 200)
	var teamFound *gen.Agent
	for i := range adminAgents {
		if adminAgents[i].Id == ag.Id {
			teamFound = &adminAgents[i]
		}
	}
	if teamFound == nil || teamFound.Role != gen.AgentRoleOwner || teamFound.Owner.Email != "alice@example.com" {
		t.Fatalf("team agent in admin list = %+v", teamFound)
	}
	e.leave(ag.Id, ops.me().Id)

	// Demoting the admin cuts live stream and revokes access immediately.
	watcher := e.stream(ops, sess.Id, 0)
	opsID := ops.me().Id
	if err := e.store.Tx(t.Context(), func(q *db.Queries) error {
		if err := q.ClearUserRoles(t.Context(), db.ClearUserRolesParams{UserID: opsID, Source: "config"}); err != nil {
			return err
		}
		return q.AddUserRole(t.Context(), db.AddUserRoleParams{UserID: opsID, Source: "config", Role: "user"})
	}); err != nil {
		t.Fatal(err)
	}
	rctx, rcancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer rcancel()
	for {
		if _, _, err := watcher.ws.Read(rctx); err != nil {
			if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Fatalf("demoted admin stream ended with %v, want policy violation", err)
			}
			break
		}
	}
	expect(t, "demoted admin get agent", ops.do("GET", "/agents/"+ag.Id, nil, nil), 404)

	// Re-promoting restores access, including delete.
	if err := e.store.AddUserRole(t.Context(), db.AddUserRoleParams{UserID: opsID, Source: "manual", Role: "admin"}); err != nil {
		t.Fatal(err)
	}
	expect(t, "admin delete agent", ops.do("DELETE", "/agents/"+ag.Id, nil, nil), 202)
	e.sandboxes.Wait()
}
