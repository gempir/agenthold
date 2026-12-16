package api_test

import (
	"net/http"
	"slices"
	"testing"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/auth/authtest"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/store/db"
)

// roleEnv is an environment with the shipped defaults: no role, a quota of
// 2, and a user role that may not create agents.
func roleEnv(t *testing.T, configure func(*config.Config)) *env {
	t.Helper()
	e := newEnvWith(t, func(c *config.Config) {
		c.Auth.DefaultRole = ""
		c.Auth.UserMaxAgents = nil
		if configure != nil {
			configure(c)
		}
	})
	if err := e.store.ClearRolePermissions(t.Context(), "user"); err != nil {
		t.Fatal(err)
	}
	if err := e.store.AddRolePermission(t.Context(), db.AddRolePermissionParams{Role: "user", Permission: "access"}); err != nil {
		t.Fatal(err)
	}
	return e
}

// githubLogin signs in u through the fake GitHub; ok is false when the
// sign-in was refused (the browser lands on /login?error=...).
func (e *env) githubLogin(u authtest.GitHubUser) (*client, bool) {
	e.t.Helper()
	e.github.SignInAs(u)
	c := e.anon()
	res, err := c.http.Get(c.base + "/api/v1/auth/login/github")
	if err != nil {
		e.t.Fatal(err)
	}
	_ = res.Body.Close()
	return c, res.Request.URL.Path != "/login"
}

// oidcLogin signs in u through the fake OIDC provider; ok as for githubLogin.
func (e *env) oidcLogin(u authtest.User) (*client, bool) {
	e.t.Helper()
	e.idp.SignInAs(u)
	c := e.anon()
	res, err := c.http.Get(c.base + "/api/v1/auth/login/oidc")
	if err != nil {
		e.t.Fatal(err)
	}
	_ = res.Body.Close()
	return c, res.Request.URL.Path != "/login"
}

// isOnly reports whether m holds exactly roles.
func isOnly(m gen.Me, roles ...string) bool { return slices.Equal(m.Roles, roles) }

func (c *client) meFull() gen.Me {
	c.t.Helper()
	var m gen.Me
	expect(c.t, "me", c.do("GET", "/me", nil, &m), 200)
	return m
}

func TestGitHubRoles(t *testing.T) {
	t.Parallel()
	e := roleEnv(t, func(c *config.Config) {
		c.Auth.Admins = []string{"boss@example.com"}
		gh := &c.Auth.Providers[1]
		gh.GitHubAllowedIDs = []string{"100", "101"}
		gh.GitHubRoles = map[config.Role][]string{config.RoleAdmin: {"9765622"}, config.RoleDisabled: {"300"}}
	})
	admin, ok := e.githubLogin(authtest.GitHubUser{ID: 9765622, Login: "gempir"})
	if !ok {
		t.Fatal("admin refused")
	}
	if m := admin.meFull(); !slices.Contains(m.Roles, "admin") || !m.Admin || m.Agents.Max != nil || len(m.Permissions) != 5 {
		t.Fatalf("admin me = %+v", m)
	}
	expect(t, "overview", admin.do("GET", "/admin/overview", nil, nil), 200)
	expect(t, "nodes", admin.do("GET", "/nodes", nil, nil), 200)

	user, ok := e.githubLogin(authtest.GitHubUser{ID: 100, Login: "allowed"})
	if !ok {
		t.Fatal("allowed id refused")
	}
	if m := user.meFull(); !isOnly(m, "user") || m.Admin || !m.Active || m.Agents.Max == nil || *m.Agents.Max != 0 || slices.Contains(m.Permissions, gen.PermissionAgentsCreate) {
		t.Fatalf("user me = %+v", m)
	}
	expect(t, "overview as user", user.do("GET", "/admin/overview", nil, nil), 403)
	expect(t, "nodes as user", user.do("GET", "/nodes", nil, nil), 403)
	expect(t, "users as user", user.do("GET", "/admin/users", nil, nil), 403)
	expect(t, "pin a node as user", user.do("POST", "/agents", gen.AgentInput{Name: "x", Harness: ptr("fake"), NodeId: ptr("local")}, nil), 403)
	expect(t, "create an agent as user", user.do("POST", "/agents", gen.AgentInput{Name: "x", Harness: ptr("fake")}, nil), 403)

	// Listed as disabled: may sign in (roles count even beside allowed ids), sees nothing.
	disabled, ok := e.githubLogin(authtest.GitHubUser{ID: 300, Login: "blocked"})
	if !ok {
		t.Fatal("a listed disabled id is refused instead of signed in")
	}
	if m := disabled.meFull(); m.Active {
		t.Fatalf("disabled me = %+v", m)
	}
	// Not listed anywhere while github_allowed_ids is set: refused even with an auth.admins e-mail.
	if _, ok := e.githubLogin(authtest.GitHubUser{ID: 400, Login: "stranger", PrimaryEmail: "boss@example.com", EmailVerified: true}); ok {
		t.Fatal("stranger or auth.admins e-mail got past github_allowed_ids")
	}
	// An allowed id with an auth.admins e-mail is upgraded to Admin.
	boss, ok := e.githubLogin(authtest.GitHubUser{ID: 101, Login: "boss1", PrimaryEmail: "boss@example.com", EmailVerified: true})
	if !ok || !slices.Contains(boss.meFull().Roles, "admin") {
		t.Fatal("an allowed id with an admin e-mail is not Admin")
	}
}

func TestOIDCRoleAttributePath(t *testing.T) {
	t.Parallel()
	e := roleEnv(t, func(c *config.Config) {
		c.Auth.Providers[0].RoleAttributePath = "contains(resource_access.agenthold.roles[*], 'admin') && 'Admin' || contains(roles[*], 'member') && 'User'"
		c.Auth.Providers[0].DefaultRole = config.RoleUser
	})
	admin, _ := e.oidcLogin(authtest.User{Subject: "a", Name: "A", Claims: map[string]any{
		"resource_access": map[string]any{"agenthold": map[string]any{"roles": []string{"admin"}}},
	}})
	if m := admin.meFull(); !slices.Contains(m.Roles, "admin") {
		t.Fatalf("client role admin: %v", m.Roles)
	}
	// Only the userinfo response carries the roles.
	member, _ := e.oidcLogin(authtest.User{Subject: "m", Name: "M", UserInfo: map[string]any{"roles": []string{"member"}}})
	if m := member.meFull(); !isOnly(m, "user") {
		t.Fatalf("userinfo role: %v", m.Roles)
	}
	// No match: the provider's default_role.
	other, _ := e.oidcLogin(authtest.User{Subject: "o", Name: "O"})
	if m := other.meFull(); !isOnly(m, "user") {
		t.Fatalf("default: %v", m.Roles)
	}
	// The role is evaluated at every sign-in: a removed role is gone.
	again, _ := e.oidcLogin(authtest.User{Subject: "a", Name: "A"})
	if m := again.meFull(); !isOnly(m, "user") {
		t.Fatalf("after losing the client role: %v", m.Roles)
	}
	// ... and the older session sees it at once, too.
	if m := admin.meFull(); !isOnly(m, "user") {
		t.Fatalf("old session after downgrade: %v", m.Roles)
	}
}

func TestOIDCRoleAttributeStrict(t *testing.T) {
	t.Parallel()
	e := roleEnv(t, func(c *config.Config) {
		c.Auth.Admins = []string{"ops@example.com"}
		c.Auth.Providers[0].RoleAttributePath = "contains(roles[*], 'agenthold') && 'User'"
		c.Auth.Providers[0].RoleAttributeStrict = true
	})
	if _, ok := e.oidcLogin(authtest.User{Subject: "x", Name: "X"}); ok {
		t.Fatal("strict let a user without a role in")
	}
	// A user the IdP takes the role away from is refused at the next
	// sign-in, and the sessions it still has lose access with it.
	old, _ := e.oidcLogin(authtest.User{Subject: "z", Name: "Z", Claims: map[string]any{"roles": []string{"agenthold"}}})
	expect(t, "before", old.do("GET", "/agents", nil, nil), 200)
	if _, ok := e.oidcLogin(authtest.User{Subject: "z", Name: "Z"}); ok {
		t.Fatal("strict let z in without the role")
	}
	expect(t, "old session after the refusal", old.do("GET", "/agents", nil, nil), 403)
	if err := e.auth.ReconcileRoles(t.Context()); err != nil {
		t.Fatal(err)
	}
	expect(t, "refused role stays revoked after restart", old.do("GET", "/agents", nil, nil), 403)
	if _, err := e.store.DB.Exec("DELETE FROM users WHERE name = 'Z'"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.store.DB.QueryRow("SELECT COUNT(*) FROM users").Scan(&n); err != nil || n != 0 {
		t.Fatalf("a refused sign-in created a user (%d, %v)", n, err)
	}
	ok1, ok := e.oidcLogin(authtest.User{Subject: "y", Name: "Y", Claims: map[string]any{"roles": []string{"agenthold"}}})
	if !ok || !isOnly(ok1.meFull(), "user") {
		t.Fatal("strict refused a user with a role")
	}
	// auth.admins does not open the provider's gate ...
	if _, ok := e.oidcLogin(authtest.User{Subject: "ops", Name: "Ops", Email: "ops@example.com", EmailVerified: true}); ok {
		t.Fatal("an auth.admins e-mail got past role_attribute_strict")
	}
	// ... it upgrades a user who passed it.
	ops, ok := e.oidcLogin(authtest.User{Subject: "ops", Name: "Ops", Email: "ops@example.com", EmailVerified: true, Claims: map[string]any{"roles": []string{"agenthold"}}})
	if !ok || !slices.Contains(ops.meFull().Roles, "admin") {
		t.Fatal("auth.admins did not upgrade a user strict let in")
	}
	// A role an admin gave lets the user in although configuration would refuse.
	y := ok1.meFull().User.Id
	expect(t, "give a role", ops.do("PUT", "/admin/users/"+y+"/roles", gen.UserRolesInput{Roles: []string{"user"}}, nil), 200)
	if c, ok := e.oidcLogin(authtest.User{Subject: "y", Name: "Y"}); !ok || !isOnly(c.meFull(), "user") {
		t.Fatal("an admin's role did not win over strict")
	}
}

func TestDisabledUserIsBlocked(t *testing.T) {
	t.Parallel()
	e := roleEnv(t, nil)
	c, ok := e.oidcLogin(authtest.User{Subject: "d", Name: "D", Email: "d@example.com", EmailVerified: true})
	if !ok {
		t.Fatal("a Disabled user must still be able to sign in")
	}
	m := c.meFull()
	if m.Active || m.Admin {
		t.Fatalf("me = %+v", m)
	}
	for _, r := range []struct{ method, path string }{
		{"GET", "/agents"},
		{"POST", "/agents"},
		{"GET", "/me/tokens"},
		{"GET", "/me/git"},
		{"GET", "/harnesses"},
		{"GET", "/admin/overview"},
		{"GET", "/sessions/x/stream"},
		{"GET", "/agents/x/terminal"},
	} {
		var body any
		if r.method == "POST" {
			body = gen.AgentInput{Name: "x", Harness: ptr("fake")}
		}
		expect(t, r.method+" "+r.path, c.do(r.method, r.path, body, nil), http.StatusForbidden)
	}
	expect(t, "version", c.do("GET", "/version", nil, nil), 200)
	expect(t, "providers", c.do("GET", "/auth/providers", nil, nil), 200)
	expect(t, "logout", c.do("POST", "/auth/logout", nil, nil), 204)
	expect(t, "me after logout", c.do("GET", "/me", nil, nil), 401)
}

func TestDowngradeCutsAccessAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t) // default role user
	alice := e.login("alice", "Alice", "alice@example.com")
	var tok gen.CreatedAPIToken
	expect(t, "token", alice.do("POST", "/me/tokens", gen.CreateTokenJSONBody{Name: "ci"}, &tok), 201)
	ag := e.fakeAgent(alice, "")
	id := alice.me().Id
	if err := e.store.SetUserDisabled(t.Context(), db.SetUserDisabledParams{Disabled: 1, UpdatedAt: 1, ID: id}); err != nil {
		t.Fatal(err)
	}
	expect(t, "agent by session", alice.do("GET", "/agents/"+ag.Id, nil, nil), 403)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, e.srv.URL+"/api/v1/agents", nil)
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	expect(t, "agents by token", res.StatusCode, 403)
}

func TestAgentQuota(t *testing.T) {
	t.Parallel()
	e := roleEnv(t, func(c *config.Config) {
		c.Auth.DefaultRole = config.RoleUser
		c.Auth.Admins = []string{"ops@example.com"}
	})
	alice := e.login("alice", "Alice", "alice@example.com")
	ops := e.login("ops", "Ops", "ops@example.com")
	// The shipped user role does not create agents ...
	if m := alice.meFull(); m.Agents.Max == nil || *m.Agents.Max != 0 {
		t.Fatalf("quota without agents.create = %+v", m.Agents)
	}
	expect(t, "create without agents.create", alice.do("POST", "/agents", gen.AgentInput{Name: "one", Harness: ptr("fake")}, nil), 403)
	// ... until an admin gives it the permission.
	expect(t, "grant agents.create", ops.do("PUT", "/admin/roles/user", gen.RolePatch{Permissions: []gen.Permission{gen.PermissionAccess, gen.PermissionAgentsCreate}}, nil), 200)
	first := e.fakeAgent(alice, "")
	e.fakeAgent(alice, "")
	if m := alice.meFull(); m.Agents.Used != 2 || m.Agents.Max == nil || *m.Agents.Max != 2 {
		t.Fatalf("quota = %+v", m.Agents)
	}
	expect(t, "third agent", alice.do("POST", "/agents", gen.AgentInput{Name: "three", Harness: ptr("fake")}, nil), 403)
	expect(t, "clone past the quota", alice.do("POST", "/agents/"+first.Id+"/clone", gen.CloneInput{Name: "copy"}, nil), 403)
	expect(t, "template past the quota", alice.do("POST", "/agents/"+first.Id+"/clone", gen.CloneInput{Name: "tpl", AsTemplate: ptr(true)}, nil), 403)
	expect(t, "delete", alice.do("DELETE", "/agents/"+first.Id, nil, nil), 202)
	e.sandboxes.Wait()
	expect(t, "after deleting one", alice.do("POST", "/agents", gen.AgentInput{Name: "three", Harness: ptr("fake")}, nil), 201)
	e.sandboxes.Wait()

	for i := range 3 {
		expect(t, "admin agent", ops.do("POST", "/agents", gen.AgentInput{Name: "a" + string(rune('0'+i)), Harness: ptr("fake")}, nil), 201)
		e.sandboxes.Wait()
	}
	if m := ops.meFull(); m.Agents.Max != nil || m.Agents.Used != 3 {
		t.Fatalf("admin quota = %+v", m.Agents)
	}
}

func TestAdminUsersAndRoles(t *testing.T) {
	t.Parallel()
	e := localEnv(t, "root", "pw pw pw")
	root, status := e.localLogin("root", "pw pw pw")
	expect(t, "local login", status, 204)
	if m := root.meFull(); !isOnly(m, "admin") {
		t.Fatalf("local admin roles = %v", m.Roles)
	}
	bob := e.login("bob", "Bob", "bob@example.com")
	bobID := bob.me().Id

	var users []gen.AdminUser
	expect(t, "users", root.do("GET", "/admin/users", nil, &users), 200)
	if len(users) != 2 || !users[0].Local || users[0].Provider != "local" || !slices.Equal(users[1].ConfigRoles, []string{"user"}) || len(users[1].ManualRoles) != 0 || !users[1].Active {
		t.Fatalf("users = %+v", users)
	}
	var out gen.AdminUser
	expect(t, "make bob admin", root.do("PUT", "/admin/users/"+bobID+"/roles", gen.UserRolesInput{Roles: []string{"Admin"}}, &out), 200)
	if !slices.Equal(out.Roles, []string{"admin", "user"}) || !slices.Equal(out.ConfigRoles, []string{"user"}) || !slices.Equal(out.ManualRoles, []string{"admin"}) {
		t.Fatalf("after giving admin: %+v", out)
	}
	expect(t, "bob sees the overview", bob.do("GET", "/admin/overview", nil, nil), 200)
	expect(t, "bob changes himself", bob.do("PUT", "/admin/users/"+bobID+"/roles", gen.UserRolesInput{Disabled: true}, nil), 409)
	expect(t, "bob disables the local admin", bob.do("PUT", "/admin/users/"+root.me().Id+"/roles", gen.UserRolesInput{Disabled: true}, nil), 409)
	expect(t, "undefined role", root.do("PUT", "/admin/users/"+bobID+"/roles", gen.UserRolesInput{Roles: []string{"viewer"}}, nil), 400)
	expect(t, "invalid role", root.do("PUT", "/admin/users/"+bobID+"/roles", gen.UserRolesInput{Roles: []string{"a b"}}, nil), 400)
	expect(t, "unknown user", root.do("PUT", "/admin/users/nope/roles", gen.UserRolesInput{}, nil), 404)
	expect(t, "disable bob", root.do("PUT", "/admin/users/"+bobID+"/roles", gen.UserRolesInput{Roles: []string{"admin"}, Disabled: true}, nil), 200)
	expect(t, "bob is out", bob.do("GET", "/agents", nil, nil), 403)
	if m := bob.meFull(); m.Active || m.Admin || len(m.Permissions) != 0 {
		t.Fatalf("disabled bob = %+v", m)
	}
	out = gen.AdminUser{}
	expect(t, "enable bob, no admin", root.do("PUT", "/admin/users/"+bobID+"/roles", gen.UserRolesInput{}, &out), 200)
	if !slices.Equal(out.Roles, []string{"user"}) || out.Disabled || !out.Active {
		t.Fatalf("after clearing: %+v", out)
	}
	expect(t, "bob is back", bob.do("GET", "/agents", nil, nil), 200)
	expect(t, "bob is no admin", bob.do("GET", "/admin/overview", nil, nil), 403)
}

func TestCustomRolesAndPermissions(t *testing.T) {
	t.Parallel()
	e := localEnv(t, "root", "pw pw pw")
	root, _ := e.localLogin("root", "pw pw pw")
	bob := e.login("bob", "Bob", "bob@example.com")
	carol := e.login("carol", "Carol", "carol@example.com")
	bobID, carolID := bob.me().Id, carol.me().Id

	var list gen.RoleList
	expect(t, "roles", root.do("GET", "/admin/roles", nil, &list), 200)
	if len(list.Roles) != 2 || list.Roles[0].Name != "admin" || len(list.Roles[0].Permissions) != len(list.Permissions) || list.Roles[1].Name != "user" || !list.Roles[1].Builtin {
		t.Fatalf("roles = %+v", list)
	}
	expect(t, "admin keeps every permission", root.do("PUT", "/admin/roles/admin", gen.RolePatch{Permissions: []gen.Permission{gen.PermissionAccess}}, nil), 409)
	expect(t, "builtin cannot be deleted", root.do("DELETE", "/admin/roles/user", nil, nil), 409)
	expect(t, "invalid name", root.do("POST", "/admin/roles", gen.RoleInput{Name: "Not OK"}, nil), 400)
	expect(t, "disabled is no role", root.do("POST", "/admin/roles", gen.RoleInput{Name: "disabled"}, nil), 400)
	expect(t, "unknown permission", root.do("POST", "/admin/roles", gen.RoleInput{Name: "x", Permissions: &[]gen.Permission{"nope"}}, nil), 400)

	// A user manager may manage users but hand out nothing it lacks.
	var mgr gen.RoleInfo
	expect(t, "create user-manager", root.do("POST", "/admin/roles", gen.RoleInput{Name: "user-manager", Permissions: &[]gen.Permission{gen.PermissionAccess, gen.PermissionUsersManage}}, &mgr), 201)
	if mgr.Builtin || len(mgr.Permissions) != 2 {
		t.Fatalf("role = %+v", mgr)
	}
	expect(t, "duplicate", root.do("POST", "/admin/roles", gen.RoleInput{Name: "user-manager"}, nil), 409)
	expect(t, "bob manages users", root.do("PUT", "/admin/users/"+bobID+"/roles", gen.UserRolesInput{Roles: []string{"user-manager"}}, nil), 200)
	if m := bob.meFull(); m.Admin || !slices.Contains(m.Permissions, gen.PermissionUsersManage) {
		t.Fatalf("bob = %+v", m)
	}
	expect(t, "bob lists users", bob.do("GET", "/admin/users", nil, nil), 200)
	expect(t, "bob is no installation admin", bob.do("GET", "/admin/overview", nil, nil), 403)
	expect(t, "bob cannot make carol admin", bob.do("PUT", "/admin/users/"+carolID+"/roles", gen.UserRolesInput{Roles: []string{"admin"}}, nil), 403)
	expect(t, "bob cannot grant installation.manage", bob.do("PUT", "/admin/roles/user", gen.RolePatch{Permissions: []gen.Permission{gen.PermissionAccess, gen.PermissionAgentsCreate, gen.PermissionInstallationManage}}, nil), 403)
	expect(t, "bob gives carol user-manager", bob.do("PUT", "/admin/users/"+carolID+"/roles", gen.UserRolesInput{Roles: []string{"user-manager"}}, nil), 200)

	expect(t, "admin for carol", root.do("PUT", "/admin/users/"+carolID+"/roles", gen.UserRolesInput{Roles: []string{"admin"}}, nil), 200)
	expect(t, "bob cannot disable an admin", bob.do("PUT", "/admin/users/"+carolID+"/roles", gen.UserRolesInput{Roles: []string{"admin"}, Disabled: true}, nil), 403)

	// Deleting a role takes its permissions away from its holders.
	expect(t, "unlimited role", root.do("POST", "/admin/roles", gen.RoleInput{Name: "unlimited", Permissions: &[]gen.Permission{gen.PermissionAgentsUnlimited}}, nil), 201)
	expect(t, "carol unlimited", root.do("PUT", "/admin/users/"+carolID+"/roles", gen.UserRolesInput{Roles: []string{"unlimited"}}, nil), 200)
	if m := carol.meFull(); !slices.Contains(m.Permissions, gen.PermissionAgentsUnlimited) || m.Agents.Max != nil {
		t.Fatalf("carol = %+v", m)
	}
	expect(t, "delete unlimited", root.do("DELETE", "/admin/roles/unlimited", nil, nil), 204)
	if m := carol.meFull(); slices.Contains(m.Permissions, gen.PermissionAgentsUnlimited) || !isOnly(m, "user") {
		t.Fatalf("carol after the role is gone = %+v", m)
	}
}

func TestTeams(t *testing.T) {
	t.Parallel()
	e := localEnv(t, "root", "pw pw pw")
	root, _ := e.localLogin("root", "pw pw pw")
	alice := e.login("alice", "Alice", "alice@example.com")
	bob := e.login("bob", "Bob", "bob@example.com")
	carol := e.login("carol", "Carol", "carol@example.com")
	eve := e.login("eve", "Eve", "eve@example.com")
	for _, r := range []string{"payments", "payments-lead"} {
		expect(t, "role "+r, root.do("POST", "/admin/roles", gen.RoleInput{Name: r}, nil), 201)
	}
	var team gen.Team
	expect(t, "team", root.do("POST", "/admin/teams", gen.TeamInput{Name: "Payments", Roles: []gen.TeamRoleGrant{
		{Role: "payments", Access: gen.TeamAccessMember}, {Role: "payments-lead", Access: gen.TeamAccessMaintainer},
	}}, &team), 201)
	expect(t, "undefined role in a team", root.do("POST", "/admin/teams", gen.TeamInput{Name: "X", Roles: []gen.TeamRoleGrant{{Role: "nope", Access: gen.TeamAccessMember}}}, nil), 400)
	expect(t, "bad access", root.do("POST", "/admin/teams", gen.TeamInput{Name: "X", Roles: []gen.TeamRoleGrant{{Role: "payments", Access: "owner"}}}, nil), 400)
	for c, r := range map[*client]string{alice: "payments", bob: "payments", carol: "payments-lead"} {
		expect(t, "give "+r, root.do("PUT", "/admin/users/"+c.me().Id+"/roles", gen.UserRolesInput{Roles: []string{r}}, nil), 200)
	}
	var mine []gen.TeamMembership
	expect(t, "alice's teams", alice.do("GET", "/teams", nil, &mine), 200)
	if len(mine) != 1 || mine[0].Id != team.Id || mine[0].Access != gen.TeamAccessMember {
		t.Fatalf("teams = %+v", mine)
	}
	if m := carol.meFull(); len(m.Teams) != 1 || m.Teams[0].Access != gen.TeamAccessMaintainer {
		t.Fatalf("carol's teams = %+v", m.Teams)
	}

	// Alice creates a team agent: the team uses it, its maintainer controls it.
	var ag gen.Agent
	expect(t, "eve cannot use a team she is not in", eve.do("POST", "/agents", gen.AgentInput{Name: "x", Harness: ptr("fake"), TeamId: &team.Id}, nil), 403)
	expect(t, "unknown team", alice.do("POST", "/agents", gen.AgentInput{Name: "x", Harness: ptr("fake"), TeamId: ptr("team_nope")}, nil), 400)
	expect(t, "team agent", alice.do("POST", "/agents", gen.AgentInput{Name: "pay", Harness: ptr("fake"), TeamId: &team.Id}, &ag), 201)
	e.sandboxes.Wait()
	if ag.Team == nil || ag.Team.Id != team.Id || ag.Team.Name != "Payments" || ag.Role != gen.Owner {
		t.Fatalf("agent = %+v", ag)
	}
	var got gen.Agent
	expect(t, "bob sees it", bob.do("GET", "/agents/"+ag.Id, nil, &got), 200)
	if got.Role != gen.Shared {
		t.Fatalf("bob's role = %s", got.Role)
	}
	var listed []gen.Agent
	expect(t, "bob lists it", bob.do("GET", "/agents", nil, &listed), 200)
	if len(listed) != 1 || listed[0].Id != ag.Id || listed[0].Role != gen.Shared {
		t.Fatalf("bob's agents = %+v", listed)
	}
	expect(t, "bob cannot configure it", bob.do("PATCH", "/agents/"+ag.Id, gen.AgentPatch{Name: ptr("mine")}, nil), 403)
	expect(t, "carol configures it", carol.do("PATCH", "/agents/"+ag.Id, gen.AgentPatch{Name: ptr("payments bot")}, nil), 200)
	expect(t, "carol lists it as hers to control", carol.do("GET", "/agents", nil, &listed), 200)
	if len(listed) != 1 || listed[0].Role != gen.Owner {
		t.Fatalf("carol's agents = %+v", listed)
	}
	expect(t, "eve does not see it", eve.do("GET", "/agents/"+ag.Id, nil, nil), 404)

	// Losing the role leaves the team; deleting the team leaves the agent with its owner.
	expect(t, "bob loses payments", root.do("PUT", "/admin/users/"+bob.me().Id+"/roles", gen.UserRolesInput{}, nil), 200)
	expect(t, "bob lost it", bob.do("GET", "/agents/"+ag.Id, nil, nil), 404)
	got = gen.Agent{} // The new response omits the optional team field.
	expect(t, "make it personal", alice.do("PATCH", "/agents/"+ag.Id, gen.AgentPatch{TeamId: ptr("")}, &got), 200)
	if got.Team != nil {
		t.Fatalf("still in a team: %+v", got.Team)
	}
	expect(t, "carol lost it", carol.do("GET", "/agents/"+ag.Id, nil, nil), 404)
	expect(t, "back to the team", alice.do("PATCH", "/agents/"+ag.Id, gen.AgentPatch{TeamId: &team.Id}, nil), 200)
	expect(t, "eve cannot move it", eve.do("PATCH", "/agents/"+ag.Id, gen.AgentPatch{TeamId: ptr("")}, nil), 404)
	var teams []gen.Team
	expect(t, "admin teams", root.do("GET", "/admin/teams", nil, &teams), 200)
	if len(teams) != 1 || teams[0].Agents != 1 || len(teams[0].Roles) != 2 {
		t.Fatalf("teams = %+v", teams)
	}
	expect(t, "users only", alice.do("GET", "/admin/teams", nil, nil), 403)
	expect(t, "delete team", root.do("DELETE", "/admin/teams/"+team.Id, nil, nil), 204)
	expect(t, "alice keeps it", alice.do("GET", "/agents/"+ag.Id, nil, &got), 200)
	if got.Team != nil || got.Role != gen.Owner {
		t.Fatalf("after deleting the team: %+v", got)
	}
	expect(t, "carol lost it for good", carol.do("GET", "/agents/"+ag.Id, nil, nil), 404)
}

func TestRolesReconciledAtStart(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"ops@example.com"} })
	ops := e.login("ops", "Ops", "ops@example.com")
	gh, _ := e.githubLogin(authtest.GitHubUser{ID: 55, Login: "octo"})
	if !slices.Contains(ops.meFull().Roles, "admin") || !isOnly(gh.meFull(), "user") {
		t.Fatal("roles before the restart")
	}
	// A restart with ops removed from auth.admins and octo listed as disabled.
	cfg := &config.Config{PublicURL: e.srv.URL, Auth: config.Auth{Providers: []config.Provider{
		{ID: "oidc", Type: config.ProviderOIDC, Issuer: e.idp.URL, ClientID: e.idp.ClientID},
		{ID: "github", Type: config.ProviderGitHub, ClientID: e.github.ClientID, GitHubRoles: map[config.Role][]string{config.RoleDisabled: {"55"}}},
	}, DefaultRole: config.RoleUser}}
	config.ApplyDefaults(cfg)
	svc, err := auth.NewService(e.store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ReconcileRoles(t.Context()); err != nil {
		t.Fatal(err)
	}
	if m := ops.meFull(); !isOnly(m, "user") {
		t.Fatalf("ops after restart = %v", m.Roles)
	}
	if m := gh.meFull(); m.Active || len(m.Roles) != 0 {
		t.Fatalf("octo after restart = %+v", m)
	}
}
