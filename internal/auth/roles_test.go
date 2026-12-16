package auth

import (
	"slices"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/config"
)

func mustExpr(t *testing.T, src string) *roleExpr {
	t.Helper()
	e, err := compileRoleExpr(src)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// rs builds a role set; no names is nil (nothing matched).
func rs(names ...string) []config.Role {
	var out []config.Role
	for _, n := range names {
		out = append(out, config.Role(n))
	}
	return out
}

func TestRoleAttributePath(t *testing.T) {
	// Grafana's documented shape, with our role names.
	grafana := mustExpr(t, "contains(roles[*], 'admin') && 'Admin' || contains(roles[*], 'editor') && 'User' || 'Disabled'")
	// Keycloak client roles: resource_access.<client>.roles.
	client := mustExpr(t, "contains(resource_access.agenthold.roles[*], 'agenthold-admin') && 'admin' || contains(resource_access.agenthold.roles[*], 'agenthold-user') && 'user'")
	// Keycloak realm roles and groups.
	realm := mustExpr(t, "contains(realm_access.roles[*], 'ops') && 'Admin' || contains(groups[*], '/agenthold') && 'User'")
	// Keycloak client roles mapped one to one.
	direct := mustExpr(t, "resource_access.agenthold.roles")
	for _, tc := range []struct {
		name   string
		expr   *roleExpr
		claims map[string]any
		want   []config.Role
	}{
		{"admin", grafana, map[string]any{"roles": []any{"viewer", "admin"}}, rs("admin")},
		{"editor maps to user", grafana, map[string]any{"roles": []any{"editor"}}, rs("user")},
		{"fallback", grafana, map[string]any{"roles": []any{"viewer"}}, rs("disabled")},
		{"no roles claim", grafana, map[string]any{}, rs("disabled")},
		{"client admin", client, map[string]any{"resource_access": map[string]any{"agenthold": map[string]any{"roles": []any{"agenthold-admin"}}}}, rs("admin")},
		{"client user", client, map[string]any{"resource_access": map[string]any{"agenthold": map[string]any{"roles": []any{"agenthold-user"}}}}, rs("user")},
		{"other client's roles do not count", client, map[string]any{"resource_access": map[string]any{"grafana": map[string]any{"roles": []any{"agenthold-admin"}}}}, nil},
		{"no match yields nothing", client, map[string]any{}, nil},
		{"realm roles", realm, map[string]any{"realm_access": map[string]any{"roles": []any{"ops"}}}, rs("admin")},
		{"groups", realm, map[string]any{"groups": []any{"/agenthold"}}, rs("user")},
		{"any role name", mustExpr(t, "'Editor'"), map[string]any{}, rs("editor")},
		{"not a role name is nothing", mustExpr(t, "'not a role!'"), map[string]any{}, nil},
		{"a number is nothing", mustExpr(t, "length(roles)"), map[string]any{"roles": []any{"admin"}}, nil},
		{"client roles one to one", direct, map[string]any{"resource_access": map[string]any{"agenthold": map[string]any{"roles": []any{"ops", "Admin", "ops", "bad name", 7}}}}, rs("admin", "ops")},
		{"disabled in a list wins", direct, map[string]any{"resource_access": map[string]any{"agenthold": map[string]any{"roles": []any{"admin", "disabled"}}}}, rs("disabled")},
		{"empty list is nothing", direct, map[string]any{"resource_access": map[string]any{"agenthold": map[string]any{"roles": []any{}}}}, nil},
		{"from a decoded token", grafana, claimsMap([]byte(`{"sub":"x","roles":["admin"]}`)), rs("admin")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.expr.eval(tc.claims)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("eval = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	if _, err := compileRoleExpr("contains(roles[*], 'admin' &&"); err == nil {
		t.Fatal("an invalid expression compiled")
	}
}

func TestGitHubRoles(t *testing.T) {
	p := config.Provider{Type: config.ProviderGitHub, GitHubAllowedIDs: []string{"1", "2"}, GitHubRoles: map[config.Role][]string{
		config.RoleAdmin: {"9765622"}, "ops": {"9765622", "5"}, config.RoleDisabled: {"2"},
	}}
	for id, want := range map[string][]config.Role{"9765622": rs("admin", "ops"), "5": rs("ops"), "1": rs("user"), "2": rs("disabled"), "3": nil} {
		if got := githubRoles(p, id); !slices.Equal(got, want) {
			t.Errorf("githubRoles(%s) = %q, want %q", id, got, want)
		}
	}
}

func TestConfigRolePrecedence(t *testing.T) {
	s := &Service{admins: config.Auth{Admins: []string{"boss@example.com"}, DefaultRole: config.RoleDisabled}}
	oidc := config.Provider{Type: config.ProviderOIDC, RoleAttributePath: "x"}
	oidcStrict := config.Provider{Type: config.ProviderOIDC, RoleAttributePath: "x", RoleAttributeStrict: true}
	oidcDefault := config.Provider{Type: config.ProviderOIDC, DefaultRole: config.RoleUser}
	gh := config.Provider{Type: config.ProviderGitHub}
	ghAllow := config.Provider{Type: config.ProviderGitHub, GitHubAllowedIDs: []string{"1"}}
	for _, tc := range []struct {
		name     string
		p        config.Provider
		mapped   []config.Role
		email    string
		verified bool
		want     []config.Role
		allowed  bool
	}{
		{"admin e-mail adds admin to a mapped user", oidc, rs("user"), "Boss@example.com", true, rs("admin", "user"), true},
		{"admin e-mail adds admin to the default role", oidc, nil, "boss@example.com", true, rs("admin"), true},
		{"admin e-mail does not undo an explicit disabled", oidc, rs("disabled"), "boss@example.com", true, nil, true},
		{"unverified admin e-mail does not count", oidc, nil, "boss@example.com", false, nil, true},
		{"mapping", oidc, rs("user"), "", false, rs("user"), true},
		{"several mapped roles", oidc, rs("ops", "user"), "", false, rs("ops", "user"), true},
		{"no match falls back to auth.default_role", oidc, nil, "", false, nil, true},
		{"provider default_role", oidcDefault, nil, "", false, rs("user"), true},
		{"a mapping wins over default_role", oidcDefault, rs("ops"), "", false, rs("ops"), true},
		{"strict refuses", oidcStrict, nil, "", false, nil, false},
		{"strict with a match", oidcStrict, rs("user"), "", false, rs("user"), true},
		{"admin e-mail does not open strict", oidcStrict, nil, "boss@example.com", true, nil, false},
		{"admin e-mail after strict let the user in", oidcStrict, rs("user"), "boss@example.com", true, rs("admin", "user"), true},
		{"admin e-mail does not open github_allowed_ids", ghAllow, nil, "boss@example.com", true, nil, false},
		{"github without allowed ids", gh, nil, "", false, nil, true},
		{"github allowed ids are strict", ghAllow, nil, "", false, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, allowed := s.configRoles(tc.p, tc.mapped, tc.email, tc.verified)
			if !slices.Equal(got, tc.want) || allowed != tc.allowed {
				t.Fatalf("configRoles = %q, %v; want %q, %v", got, allowed, tc.want, tc.allowed)
			}
		})
	}
}

func TestRolesEncoding(t *testing.T) {
	for _, tc := range []struct {
		stored string
		want   []config.Role
	}{
		{"", nil},
		{"admin", rs("admin")}, // a single role, as stored before roles were sets
		{"Disabled", rs("disabled")},
		{"user,ops", rs("ops", "user")},
		{"ops,,bad name", rs("ops")},
	} {
		if got := decodeRoles(tc.stored); !slices.Equal(got, tc.want) {
			t.Errorf("decodeRoles(%q) = %q, want %q", tc.stored, got, tc.want)
		}
	}
	if got := decodeRoles(encodeRoles(rs("ops", "user"))); !slices.Equal(got, rs("ops", "user")) {
		t.Errorf("round trip = %q", got)
	}
}

func TestRoleExprFailsClosed(t *testing.T) {
	// contains() over objects must not panic (== on maps does).
	e := mustExpr(t, "contains(groups, {name: 'banned'}) && 'Disabled' || 'User'")
	got, err := e.eval(map[string]any{"groups": []any{map[string]any{"name": "banned"}, []any{"x"}}})
	if err != nil || !slices.Equal(got, rs("disabled")) {
		t.Fatalf("object contains = %q, %v", got, err)
	}
	// An expression that cannot be evaluated is an error, never the fallback.
	bad := mustExpr(t, "abs(roles) && 'Disabled' || 'User'")
	if got, err := bad.eval(map[string]any{"roles": []any{"x"}}); err == nil || got != nil {
		t.Fatalf("type error = %q, %v; want an error", got, err)
	}
}

func TestMergedClaims(t *testing.T) {
	// A deny-list in userinfo applies although the ID token has other claims.
	deny := mustExpr(t, "contains(groups[*], 'banned') && 'Disabled' || 'User'")
	merged := mergeClaims(map[string]any{"sub": "x", "roles": []any{"a"}}, map[string]any{"sub": "x", "groups": []any{"banned"}})
	if got, _ := deny.eval(merged); !slices.Equal(got, rs("disabled")) {
		t.Fatalf("deny from userinfo = %q", got)
	}
	// The ID token wins a conflict.
	m := mergeClaims(map[string]any{"groups": []any{"ok"}}, map[string]any{"groups": []any{"banned"}})
	if got, _ := deny.eval(m); !slices.Equal(got, rs("user")) {
		t.Fatalf("id token should win: %q", got)
	}
}

func TestRoleConfigHash(t *testing.T) {
	a := config.Provider{Type: config.ProviderOIDC, RoleAttributePath: "'Admin'"}
	b := config.Provider{Type: config.ProviderOIDC, RoleAttributePath: "'User'"}
	if roleConfigHash(a) == "" || roleConfigHash(a) == roleConfigHash(b) {
		t.Fatal("hash does not tell expressions apart")
	}
	if roleConfigHash(config.Provider{Type: config.ProviderOIDC}) != "" || roleConfigHash(config.Provider{Type: config.ProviderGitHub}) != "" {
		t.Fatal("no mapping must hash to the empty string")
	}
}

func TestSessionExpiryIsCapped(t *testing.T) {
	s := &Service{sessionTTL: 30 * 24 * time.Hour, sessionMax: 7 * 24 * time.Hour}
	created := time.Unix(1_000_000, 0)
	if got := s.sessionExpiry(created.Unix(), created); got != created.Add(7*24*time.Hour).Unix() {
		t.Fatalf("new session expires %d", got)
	}
	later := created.Add(6 * 24 * time.Hour)
	if got := s.sessionExpiry(created.Unix(), later); got != created.Add(7*24*time.Hour).Unix() {
		t.Fatalf("a used session slid past the cap: %d", got)
	}
	short := &Service{sessionTTL: time.Hour, sessionMax: 7 * 24 * time.Hour}
	if got := short.sessionExpiry(created.Unix(), later); got != later.Add(time.Hour).Unix() {
		t.Fatalf("ttl below the cap: %d", got)
	}
}
