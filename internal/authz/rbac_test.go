package authz

import (
	"slices"
	"testing"
)

func TestRoleOf(t *testing.T) {
	for _, tt := range []struct {
		name, user, owner, team string
		want                    Role
	}{
		{"owner", "alice", "alice", "", Owner},
		{"team member", "bob", "alice", TeamMember, Member},
		{"team maintainer", "carol", "alice", TeamMaintainer, Owner},
		{"stranger", "eve", "alice", "", None},
		{"anonymous maintainer", "", "alice", TeamMaintainer, None},
	} {
		if got := RoleOf(tt.user, tt.owner, tt.team); got != tt.want {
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
