package store

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/gempir/agenthold/internal/store/db"
)

// unfinishedReference is the straightforward definition of an unfinished
// session, by scanning the event log: ListUnfinishedSessions used to be this
// and must keep returning exactly the same rows.
const unfinishedReference = `
SELECT p.session_id FROM agent_session_events p
WHERE p.type = 'prompt'
  AND p.seq = (SELECT MAX(l.seq) FROM agent_session_events l WHERE l.session_id = p.session_id AND l.type = 'prompt')
  AND NOT EXISTS (SELECT 1 FROM agent_session_events e WHERE e.session_id = p.session_id AND e.type = 'turn_end' AND e.seq > p.seq)
ORDER BY p.rowid`

func openTurnStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	seedTurnAgent(t, s.DB)
	return s
}

func seedTurnAgent(t *testing.T, conn *sql.DB) {
	t.Helper()
	q := db.New(conn)
	if err := q.CreateUser(t.Context(), db.CreateUserParams{ID: "u1", Name: "Alice", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := q.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "ag1", OwnerID: "u1", Name: "alpha", Image: "base", Harness: "fake", Cpus: 1, MemoryMb: 512, CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
}

func addTurnSession(t *testing.T, q *db.Queries, id string) {
	t.Helper()
	if err := q.CreateAgentSession(t.Context(), db.CreateAgentSessionParams{
		ID: id, AgentID: "ag1", CreatedBy: "u1", CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
}

func addTurnEvent(t *testing.T, q *db.Queries, id string, seq int64, typ string) {
	t.Helper()
	if err := q.InsertSessionEvent(t.Context(), db.InsertSessionEventParams{
		SessionID: id, Seq: seq, At: seq, Type: typ, Data: "{}",
	}); err != nil {
		t.Fatal(err)
	}
}

func queryStrings(ctx context.Context, conn *sql.DB, query string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func TestListUnfinishedSessionsCases(t *testing.T) {
	t.Parallel()
	s := openTurnStore(t)
	long := append([]string{"prompt"}, slices.Repeat([]string{"update"}, 3000)...)
	cases := []struct {
		id         string
		events     []string
		unfinished bool
	}{
		{"empty", nil, false},
		{"no-prompt", []string{"notice", "update", "error"}, false},
		{"only-turn-end", []string{"turn_end"}, false},
		{"only-prompt", []string{"prompt"}, true},
		{"finished", []string{"prompt", "update", "turn_end"}, false},
		{"cut-off", []string{"prompt", "update", "permission"}, true},
		{"notice-after-end", []string{"prompt", "turn_end", "notice", "update", "subthread"}, false},
		{"second-turn-cut-off", []string{"prompt", "turn_end", "prompt", "update"}, true},
		{"queued-then-ended", []string{"prompt", "prompt", "update", "turn_end"}, false},
		{"queued-then-cut-off", []string{"prompt", "prompt", "update"}, true},
		{"prompt-right-after-end", []string{"prompt", "turn_end", "prompt"}, true},
		{"waiting-retry", []string{"prompt", "error", "retry", "retry"}, true},
		{"failed", []string{"prompt", "retry", "error", "turn_end"}, false},
		{"paused", []string{"prompt", "pause"}, true},
		{"never-ended-before", []string{"update", "prompt", "update", "prompt", "notice"}, true},
		{"long-cut-off", long, true},
		{"long-tail-finished", append([]string{"prompt", "turn_end"}, long[1:]...), false},
		{"long-no-boundary", long[1:], false},
		{"settled-cut-off", []string{"prompt", "update"}, true},
		{"settled-finished", []string{"prompt", "turn_end"}, false},
	}
	want := []string{}
	for _, c := range cases {
		addTurnSession(t, s.Queries, c.id)
		for i, typ := range c.events {
			addTurnEvent(t, s.Queries, c.id, int64(i+1), typ)
		}
		if c.unfinished {
			want = append(want, c.id)
		}
	}
	if _, err := s.DB.ExecContext(t.Context(), `UPDATE agent_sessions SET settled_at = 5 WHERE id LIKE 'settled-%'`); err != nil {
		t.Fatal(err)
	}
	got, err := s.ListUnfinishedSessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	ref, err := queryStrings(t.Context(), s.DB, unfinishedReference)
	if err != nil || !slices.Equal(got, ref) {
		t.Fatalf("got %v, reference %v, err %v", got, ref, err)
	}
}

// Random histories, rows and order compared with the reference query.
func TestListUnfinishedSessionsMatchesReference(t *testing.T) {
	t.Parallel()
	types := []string{
		"prompt", "prompt", "turn_end", "turn_end", "update", "update", "update", "permission",
		"permission_resolved", "error", "notice", "retry", "pause", "subthread", "visual", "mcp_app",
	}
	nonEmpty := 0
	s := openTurnStore(t)
	for seed := range uint64(400) {
		rng := rand.New(rand.NewPCG(seed, 1))
		if _, err := s.DB.ExecContext(t.Context(), `DELETE FROM agent_sessions`); err != nil {
			t.Fatal(err)
		}
		// Creation order, ID order and event order all differ.
		ids := make([]string, 1+rng.IntN(12))
		next := map[string]int64{}
		for i, n := range rng.Perm(len(ids)) {
			ids[i] = fmt.Sprintf("s%02d", n)
			addTurnSession(t, s.Queries, ids[i])
			if rng.IntN(4) == 0 {
				if _, err := s.DB.ExecContext(t.Context(), `UPDATE agent_sessions SET settled_at = 5 WHERE id = ?`, ids[i]); err != nil {
					t.Fatal(err)
				}
			}
		}
		// Sessions beyond active stay empty; some histories lack one boundary type.
		active, skip := ids[:rng.IntN(len(ids)+1)], ""
		switch rng.IntN(8) {
		case 0:
			skip = "prompt"
		case 1:
			skip = "turn_end"
		}
		for range rng.IntN(120) {
			if len(active) == 0 {
				break
			}
			typ := types[rng.IntN(len(types))]
			if typ == skip {
				continue
			}
			id := active[rng.IntN(len(active))]
			next[id] += 1 + int64(rng.IntN(2))
			addTurnEvent(t, s.Queries, id, next[id], typ)
		}
		if rng.IntN(5) == 0 {
			if err := s.DeleteAgentSession(t.Context(), ids[0]); err != nil {
				t.Fatal(err)
			}
		}
		want, err := queryStrings(t.Context(), s.DB, unfinishedReference)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.ListUnfinishedSessions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("seed %d: got %v, reference %v", seed, got, want)
		}
		if len(want) > 0 {
			nonEmpty++
		}
	}
	if nonEmpty < 100 {
		t.Fatalf("only %d databases had unfinished sessions", nonEmpty)
	}
}

// The query runs before the server listens. It must be answered from the turn
// index alone: reading the event log takes half a minute on a slow disk.
func TestListUnfinishedSessionsPlan(t *testing.T) {
	t.Parallel()
	s := openTurnStore(t)
	check := func(when string) {
		t.Helper()
		var query string
		rec := recordingDB{DB: s.DB, query: &query}
		if _, err := db.New(rec).ListUnfinishedSessions(t.Context()); err != nil {
			t.Fatal(err)
		}
		rows, err := s.DB.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		events := 0
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(detail, "SEARCH e USING COVERING INDEX agent_session_events_turns (session_id=?") {
				events++
			} else if strings.HasPrefix(detail, "SCAN") && !strings.HasPrefix(detail, "SCAN s ") || strings.HasPrefix(detail, "SEARCH") {
				t.Errorf("%s: unexpected step %q", when, detail)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if events == 0 {
			t.Errorf("%s: the turn index is not used", when)
		}
	}
	check("empty")
	for i := range 20 {
		id := fmt.Sprintf("s%02d", i)
		addTurnSession(t, s.Queries, id)
		for seq := range int64(50) {
			typ := "update"
			switch seq {
			case 0:
				typ = "prompt"
			case 49:
				typ = "turn_end"
			}
			addTurnEvent(t, s.Queries, id, seq+1, typ)
		}
	}
	check("filled")
	if _, err := s.DB.ExecContext(t.Context(), `ANALYZE`); err != nil {
		t.Fatal(err)
	}
	check("analyzed")
}

type recordingDB struct {
	*sql.DB
	query *string
}

func (r recordingDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	*r.query = query
	return r.DB.QueryContext(ctx, query, args...)
}

// Existing event logs are indexed by the migration, and it can be undone.
func TestSessionTurnIndexMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	migrator, err := goose.NewProvider(goose.DialectSQLite3, conn, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrator.UpTo(ctx, 49); err != nil {
		t.Fatal(err)
	}
	seedTurnAgent(t, conn)
	q := db.New(conn)
	for id, events := range map[string][]string{"open": {"prompt", "update"}, "done": {"prompt", "turn_end"}} {
		addTurnSession(t, q, id)
		for i, typ := range events {
			addTurnEvent(t, q, id, int64(i+1), typ)
		}
	}
	check := func(version string) {
		t.Helper()
		// Without the index the query is slower, not wrong.
		if got, err := q.ListUnfinishedSessions(ctx); err != nil || !slices.Equal(got, []string{"open"}) {
			t.Fatalf("%s: got %v, err %v", version, got, err)
		}
	}
	check("before")
	if _, err := migrator.UpTo(ctx, 50); err != nil {
		t.Fatal(err)
	}
	check("migrated")
	if _, err := migrator.DownTo(ctx, 49); err != nil {
		t.Fatal(err)
	}
	check("undone")
}
