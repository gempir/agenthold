package authz

import "testing"

func TestLoginBinding(t *testing.T) {
	tests := []struct {
		actor, loginUser string
		role             Role
		bind, unbind     bool
	}{
		{"alice", "alice", Owner, true, true},
		{"alice", "alice", Member, false, true}, // may withdraw, not bind
		{"alice", "alice", None, false, false},
		{"alice", "bob", Owner, false, true}, // owners detach others' logins, never attach them
		{"alice", "bob", Member, false, false},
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
