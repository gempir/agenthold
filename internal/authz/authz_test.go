package authz

import "testing"

func TestCanUnshare(t *testing.T) {
	tests := []struct {
		role          Role
		actor, target string
		want          bool
	}{
		{Owner, "alice", "bob", true},
		{Owner, "alice", "alice", true},
		{Shared, "bob", "bob", true}, // leave
		{Shared, "bob", "carol", false},
		{None, "eve", "eve", false},
		{Shared, "", "", false},
	}
	for _, tt := range tests {
		if got := CanUnshare(tt.role, tt.actor, tt.target); got != tt.want {
			t.Errorf("CanUnshare(%s, %s removes %s) = %v", tt.role, tt.actor, tt.target, got)
		}
	}
}

func TestLoginBinding(t *testing.T) {
	tests := []struct {
		actor, loginUser string
		role             Role
		bind, unbind     bool
	}{
		{"alice", "alice", Owner, true, true},
		{"alice", "alice", Shared, false, true}, // may withdraw, not bind
		{"alice", "alice", None, false, false},
		{"alice", "bob", Owner, false, true}, // owners detach others' logins, never attach them
		{"alice", "bob", Shared, false, false},
		{"", "", Owner, false, true},
	}
	for _, tt := range tests {
		if got := CanBindLogin(tt.actor, tt.loginUser, tt.role); got != tt.bind {
			t.Errorf("CanBindLogin(%s, %s, %s) = %v", tt.actor, tt.loginUser, tt.role, got)
		}
		if got := CanUnbindLogin(tt.actor, tt.loginUser, tt.role); got != tt.unbind {
			t.Errorf("CanUnbindLogin(%s, %s, %s) = %v", tt.actor, tt.loginUser, tt.role, got)
		}
	}
}
