package store

import (
	"database/sql"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/gempir/agenthold/internal/store/db"
)

func TestRBACMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	migrator, err := goose.NewProvider(goose.DialectSQLite3, conn, mustSub(migrations, "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.UpTo(ctx, 47); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO users (id, created_at, updated_at, role, role_override) VALUES
		('ordinary', 1, 1, 'user', ''),
		('promoted', 1, 1, 'user', 'admin'),
		('demoted', 1, 1, 'admin', 'user'),
		('blocked', 1, 1, 'admin', 'disabled')`); err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.Up(ctx); err != nil {
		t.Fatal(err)
	}
	q := db.New(conn)
	for _, id := range []string{"ordinary", "promoted", "demoted", "blocked"} {
		u, err := q.GetUser(ctx, id)
		if err != nil || (u.Disabled != 0) != (id == "blocked" || id == "demoted") {
			t.Fatalf("migrated %s: disabled=%d, err=%v", id, u.Disabled, err)
		}
	}
	roles, err := q.ListUserRoles(ctx, "promoted")
	if err != nil || len(roles) != 2 || roles[0].Source != "config" || roles[0].Role != "user" || roles[1].Source != "manual" || roles[1].Role != "admin" {
		t.Fatalf("promoted roles: %v, %v", roles, err)
	}
}
