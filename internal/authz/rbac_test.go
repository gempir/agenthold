package authz

import (
	"slices"
	"testing"
)

func TestAgentRoleOf(t *testing.T) {
	for _, tt := range []struct {
		name, user, owner string
		shared            bool
		team              string
		want              Role
	}{
		{"owner", "alice", "alice", false, "", Owner},
		{"team member", "bob", "alice", false, TeamMember, Shared},
		{"team maintainer", "carol", "alice", false, TeamMaintainer, Owner},
		{"shared and maintainer", "carol", "alice", true, TeamMaintainer, Owner},
		{"shared, member", "bob", "alice", true, TeamMember, Shared},
		{"stranger", "eve", "alice", false, "", None},
		{"anonymous maintainer", "", "alice", false, TeamMaintainer, None},
	} {
		if got := AgentRoleOf(tt.user, tt.owner, tt.shared, tt.team); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestAccess(t *testing.T) {
	admin := NewAccess(false, []string{AdminRole}, nil)
	for _, p := range Permissions {
		if !admin.Has(p.ID) {
			t.Errorf("admin lacks %s", p.ID)
		}
	}
	user := NewAccess(false, []string{UserRole, "ops", UserRole}, []Permission{PermAccess})
	if !user.Active() || user.Has(PermAgentsCreate) || !slices.Equal(user.Roles, []string{"ops", "user"}) {
		t.Fatalf("user = %+v", user)
	}
	if !user.HasAnyRole([]string{"x", "ops"}) || user.HasAnyRole([]string{"admin"}) {
		t.Fatal("HasAnyRole")
	}
	// Permissions need access, and an admin's Disable wins over everything.
	noAccess := NewAccess(false, []string{"creator"}, []Permission{PermAgentsCreate})
	if noAccess.Active() || noAccess.Has(PermAgentsCreate) || len(noAccess.Permissions()) != 0 {
		t.Fatalf("no access = %+v", noAccess)
	}
	disabled := NewAccess(true, []string{AdminRole}, nil)
	if disabled.Active() || disabled.Has(PermInstallationManage) {
		t.Fatal("a disabled admin has permissions")
	}
	if NewAccess(false, nil, nil).Active() {
		t.Fatal("no roles is active")
	}
}

func TestParseRoleName(t *testing.T) {
	for in, want := range map[string]string{"Admin": "admin", "team-payments": "team-payments", "a.b:c_d": "a.b:c_d"} {
		if got, ok := ParseRoleName(" " + in + " "); !ok || got != want {
			t.Errorf("ParseRoleName(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "-x", "a b", "ä", string(make([]byte, 64))} {
		if _, ok := ParseRoleName(in); ok {
			t.Errorf("ParseRoleName(%q) accepted", in)
		}
	}
}
