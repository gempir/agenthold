package store

import (
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/gempir/agenthold/internal/store/sqlite"
)

func TestRemoveAppsMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	migrator, err := goose.NewProvider(goose.DialectSQLite3, conn, mustSub(migrations, "migrations/sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.UpTo(ctx, 38); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO users (id, created_at, updated_at) VALUES ('owner', 1, 1)`,
		`INSERT INTO agents (id, owner_id, name, image, cpus, memory_mb, created_at, updated_at, kind)
		 VALUES ('ag', 'owner', 'worker', '', 1, 512, 1, 1, 'agent'),
		        ('ap', 'owner', 'site', '', 1, 512, 1, 1, 'app')`,
		`INSERT INTO sandboxes (agent_id, node_id, driver, driver_id, state, state_changed_at)
		 VALUES ('ag', 'edge', 'fake', 'agent-disk', 'sleeping', 1),
		        ('ap', 'edge', 'fake', 'app-disk', 'running', 1)`,
		`INSERT INTO services (agent_id, name, command, created_at, updated_at)
		 VALUES ('ag', 'web', 'echo agent', 1, 1), ('ap', 'app', 'echo app', 1, 1)`,
		`INSERT INTO audit_log (at, agent_id, user_id, action)
		 VALUES (1, 'ag', 'owner', 'service.start'), (1, 'ap', 'owner', 'app.create')`,
	} {
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migrator.Up(ctx); err != nil {
		t.Fatal(err)
	}
	q := sqlite.New(conn)
	if _, err := q.GetAgent(ctx, "ap"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("removed app lookup: %v", err)
	}
	if rows, err := q.ListServices(ctx, "ap"); err != nil || len(rows) != 0 {
		t.Fatalf("app services = %v, %v", rows, err)
	}
	if rows, err := q.ListServices(ctx, "ag"); err != nil || len(rows) != 1 || rows[0].Name != "web" {
		t.Fatalf("agent services = %v, %v", rows, err)
	}
	if ids, err := q.ListRetiredSandboxes(ctx, "edge"); err != nil || !slices.Equal(ids, []string{"app-disk"}) {
		t.Fatalf("retired sandboxes = %v, %v", ids, err)
	}
	var action string
	if err := conn.QueryRowContext(ctx, "SELECT action FROM audit_log").Scan(&action); err != nil || action != "service.start" {
		t.Fatalf("remaining audit action = %q, %v", action, err)
	}
}
