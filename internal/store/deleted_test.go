package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/store/db"
)

// seedDeletable adds an agent with a row in every table that belongs to one,
// and threads with that many events each. One event is larger than a batch.
func seedDeletable(t *testing.T, s *Store, agent string, threads, events int) {
	t.Helper()
	tx, err := s.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	ex := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	ex(`INSERT INTO agents (id, owner_id, name, image, cpus, memory_mb, created_at, updated_at) VALUES (?, 'u', ?, '', 1, 1, 1, 1)`, agent, agent)
	ex(`INSERT INTO sandboxes (agent_id, driver, state, state_changed_at) VALUES (?, 'fake', 'sleeping', 1)`, agent)
	ex(`INSERT INTO agent_shares (agent_id, user_id, created_at) VALUES (?, 'v', 1)`, agent)
	ex(`INSERT INTO services (agent_id, name, command, created_at, updated_at) VALUES (?, 'svc', 'x', 1, 1)`, agent)
	for i := range threads {
		id := fmt.Sprintf("%s-%d", agent, i)
		ex(`INSERT INTO agent_sessions (id, agent_id, title, created_by, created_at, updated_at, wake_at) VALUES (?, ?, 'find me', 'u', 1, 1, 1)`, id, agent)
		ex(`INSERT INTO session_shares (session_id, user_id, role, created_by, created_at) VALUES (?, 'v', 'viewer', 'u', 1)`, id)
		ex(`INSERT INTO session_queued_messages (id, session_id, user_id, user_name, text, created_at) VALUES (?, ?, 'u', 'U', 'next', 1)`, "q-"+id, id)
		ex(`INSERT INTO session_review_comments (id, session_id, user_id, user_name, file_path, start_line, end_line, body, created_at) VALUES (?, ?, 'u', 'U', 'f', 1, 1, 'b', 1)`, "c-"+id, id)
		ex(`INSERT INTO schedules (id, agent_id, session_id, name, cron, prompt, created_by, created_at, updated_at, next_run_at) VALUES (?, ?, ?, 's', '* * * * *', 'p', 'u', 1, 1, 1)`, "s-"+id, agent, id)
		ex(`INSERT INTO webhooks (id, agent_id, session_id, name, token_hash, prompt_template, created_by, created_at, updated_at) VALUES (?, ?, ?, 'w', ?, 'p', 'u', 1, 1)`, "w-"+id, agent, id, "h-"+id)
		for seq := 1; seq <= events; seq++ {
			data := fmt.Sprintf(`{"text":"find me %s %d"}`, id, seq)
			if seq == 2 {
				data = `{"text":"` + strings.Repeat("x", 3<<20/threads) + `"}`
			}
			ex(`INSERT INTO agent_session_events (session_id, seq, at, type, data) VALUES (?, ?, 1, 'prompt', ?)`, id, seq, data)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func openDeletable(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func seedUsers(t *testing.T, s *Store) {
	t.Helper()
	if err := s.EnsureDeletedUser(t.Context()); err != nil { // it stays
		t.Fatal(err)
	}
	for _, id := range []string{"u", "v"} {
		if err := s.CreateUser(t.Context(), db.CreateUserParams{ID: id, Email: id + "@example.com"}); err != nil {
			t.Fatal(err)
		}
	}
}

// contents returns a digest of every row, by table.
func contents(t *testing.T, s *Store) map[string]string {
	t.Helper()
	tables, err := queryStrings(t.Context(), s.DB, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
		AND name != 'thread_search_deleted' -- threads the search indexer has yet to clean up after, if there is one`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, table := range tables {
		cols, err := queryStrings(t.Context(), s.DB, `SELECT 'quote("' || name || '")' FROM pragma_table_info('`+table+`')`)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := queryStrings(t.Context(), s.DB, `SELECT `+strings.Join(cols, "||','||")+` AS r FROM "`+table+`" ORDER BY r`)
		if err != nil {
			t.Fatal(err)
		}
		out[table] = fmt.Sprint(len(rows)) + ":" + strings.Join(rows, "\n")
	}
	return out
}

func remove(t *testing.T, s *Store, fn func(ctx context.Context, q *db.Queries) error) {
	t.Helper()
	if err := s.Tx(t.Context(), func(q *db.Queries) error { return fn(t.Context(), q) }); err != nil {
		t.Fatal(err)
	}
}

func sameContents(t *testing.T, s *Store, want map[string]string) {
	t.Helper()
	got := contents(t, s)
	if maps.Equal(got, want) {
		return
	}
	for table := range want {
		if got[table] != want[table] {
			t.Errorf("%s differs: %.60q, want %.60q", table, got[table], want[table])
		}
	}
	t.FailNow()
}

// A deletion takes effect at once, leaves everything else alone, and finishes
// whenever it is interrupted.
func TestRemoveAgentStoppedAnywhere(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "a.db")
	s := openDeletable(t, path)
	seedUsers(t, s)
	seedDeletable(t, s, "keep", 2, 5)
	want := contents(t, s)
	seedDeletable(t, s, "gone", 3, 40)
	remove(t, s, func(ctx context.Context, q *db.Queries) error { return RemoveAgent(ctx, q, "gone") })

	hidden := func() {
		t.Helper()
		if _, err := s.GetAgent(ctx, "gone"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("agent: %v", err)
		}
		if _, err := s.GetAgentSession(ctx, "gone-0"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("thread: %v", err)
		}
		if err := s.InsertSessionEvent(ctx, db.InsertSessionEventParams{SessionID: "gone-0", Seq: 1000, Type: "update", Data: "{}"}); err == nil {
			t.Fatal("wrote an event to a deleted thread")
		}
		agents, err := s.ListUserAgents(ctx, "u")
		if err != nil || len(agents) != 1 {
			t.Fatalf("agents: %d, %v", len(agents), err)
		}
		if n, err := s.CountOwnedAgents(ctx, "u"); err != nil || n != 1 {
			t.Fatalf("owned agents: %d, %v", n, err)
		}
		found, err := s.SearchUserSessionsByMetadata(ctx, db.SearchUserSessionsByMetadataParams{UserID: "u", Needle: "find", MaxRows: 100})
		if err != nil || len(found) != 2 {
			t.Fatalf("search: %d, %v", len(found), err)
		}
		users, err := s.ListUsersWithIdentity(ctx)
		if err != nil || len(users) != 2 || users[0].Agents+users[1].Agents != 1 {
			t.Fatalf("users: %+v, %v", users, err)
		}
		shared, err := s.ListUserSharedSessions(ctx, "v")
		if err != nil || len(shared) != 2 {
			t.Fatalf("shared threads: %d, %v", len(shared), err)
		}
		due, err := s.DueSessionWakeups(ctx, 10)
		if err != nil || len(due) != 2 {
			t.Fatalf("wake-ups: %d, %v", len(due), err)
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE users SET thread_auto_settle_days = 1 WHERE id != 'deleted'`); err != nil {
			t.Fatal(err)
		}
		settle, err := s.ListAutoSettleCandidates(ctx, 1e9)
		if err != nil || len(settle) != 2 {
			t.Fatalf("auto-settle: %d, %v", len(settle), err)
		}
		if _, err := s.DB.ExecContext(ctx, `UPDATE users SET thread_auto_settle_days = 3 WHERE id != 'deleted'`); err != nil {
			t.Fatal(err)
		}
	}
	hidden()
	// Stop after every batch, as a crash would, and open the database again.
	batches := 0
	for {
		deleted, err := s.ListRemovedAgents(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(deleted) == 0 {
			break
		}
		hidden()
		thread, err := s.NextDeletedThread(ctx, deleted[0])
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := s.purgeOne(ctx, deleted[0]); err != nil {
				t.Fatal(err)
			}
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		n, _, _, err := s.purgeBatch(ctx, thread, 15)
		if err != nil || n > 15 {
			t.Fatalf("batch: %d events, %v", n, err)
		}
		batches++
		_ = s.Close()
		s = openDeletable(t, path)
	}
	// 40 events, the largest alone: 38, then one, then one.
	if batches != 3*5 {
		t.Errorf("%d batches", batches)
	}
	sameContents(t, s, want)
}

// The background job removes threads of several deletions, survives errors,
// and a restart picks up what the last run left.
func TestPurgeDeleted(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.db")
	s := openDeletable(t, path)
	seedUsers(t, s)
	seedDeletable(t, s, "keep", 2, 5)
	want := contents(t, s)
	seedDeletable(t, s, "one", 3, 200)
	seedDeletable(t, s, "empty", 0, 0)
	for _, agent := range []string{"one", "empty", "never existed"} {
		remove(t, s, func(ctx context.Context, q *db.Queries) error { return RemoveAgent(ctx, q, agent) })
		s.PurgeDeleted()
	}
	_ = s.Close() // stops it, wherever it is
	s.PurgeDeleted()
	s = openDeletable(t, path)
	s.PurgeDeleted()
	s.PurgeDeleted()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		left, err := s.ListRemovedAgents(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(left) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not finished")
		}
	}
	sameContents(t, s, want)
}

func TestRemoveThreads(t *testing.T) {
	t.Parallel()
	s := openDeletable(t, ":memory:")
	seedUsers(t, s)
	seedDeletable(t, s, "keep", 1, 5)
	want := contents(t, s)
	tx := func(q string) {
		t.Helper()
		if _, err := s.DB.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	seedDeletable(t, s, "other", 2, 20)
	// Two more threads of an agent that stays.
	tx(`UPDATE agent_sessions SET agent_id = 'keep' WHERE agent_id = 'other'`)
	tx(`UPDATE schedules SET agent_id = 'keep' WHERE agent_id = 'other'`)
	tx(`UPDATE webhooks SET agent_id = 'keep' WHERE agent_id = 'other'`)
	tx(`DELETE FROM agents WHERE id = 'other'`)
	remove(t, s, func(ctx context.Context, q *db.Queries) error {
		return RemoveThreads(ctx, q, []string{"other-0", "other-1"})
	})
	if list, err := s.ListAgentSessions(t.Context(), "keep"); err != nil || len(list) != 1 {
		t.Fatalf("threads: %d, %v", len(list), err)
	}
	if err := s.purgeAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	sameContents(t, s, want)
}
