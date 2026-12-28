package store

import (
	"testing"

	"github.com/gempir/agenthold/internal/store/db"
)

// Team agents show up for their team; strangers see nothing.
func TestListUserAgents(t *testing.T) {
	t.Parallel()
	s, err := Open(t.Context(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	for _, u := range []db.CreateUserParams{
		{ID: "alice", Email: "alice@example.com", EmailVerified: 1},
		{ID: "bob", Email: "Bob@Example.com", EmailVerified: 1},
		{ID: "eve", Email: "bob@example.com"}, // unverified
	} {
		if err := s.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CreateAgent(ctx, db.CreateAgentParams{ID: "ag", OwnerID: "alice", Name: "a", Image: "img", Cpus: 1, MemoryMb: 512}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSandbox(ctx, db.CreateSandboxParams{AgentID: "ag", Driver: "fake", State: "running"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO roles (name, description, builtin, created_at, updated_at) VALUES ('eng', '', 0, 0, 0)`,
		`INSERT INTO teams (id, name, description, created_at, updated_at) VALUES ('tm', 'Eng', '', 0, 0)`,
		`INSERT INTO team_roles (team_id, role, access) VALUES ('tm', 'eng', 'member')`,
		`INSERT INTO user_roles (user_id, source, role) VALUES ('bob', 'manual', 'eng')`,
		`UPDATE agents SET kind = 'team', team_id = 'tm' WHERE id = 'ag'`,
	} {
		if _, err := s.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	for user, want := range map[string]int{"alice": 1, "bob": 1, "eve": 0} {
		rows, err := s.ListUserAgents(ctx, user)
		if err != nil || len(rows) != want {
			t.Errorf("%s sees %d agents (%v), want %d", user, len(rows), err, want)
		}
	}
}
