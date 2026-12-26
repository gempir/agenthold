package store

import (
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/gempir/agenthold/internal/store/db"
)

// The migration to the search index only notes that existing threads are not
// indexed: it runs before the server listens and must not read the event log.
func TestThreadSearchMigration(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, s.DB, mustSub(migrations, "migrations"), goose.WithAllowOutofOrder(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(t.Context(), 50); err != nil {
		t.Fatal(err)
	}
	seedTurnAgent(t, s.DB)
	for _, id := range []string{"s1", "s2", "empty"} {
		addTurnSession(t, s.Queries, id)
	}
	addTurnEvent(t, s.Queries, "s1", 1, "prompt")
	addTurnEvent(t, s.Queries, "s2", 1, "prompt")
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := queryStrings(t.Context(), s.DB, `SELECT session_id || ' ' || pending_from FROM thread_search ORDER BY session_id`)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != "empty 0" || got[1] != "s1 0" || got[2] != "s2 0" {
		t.Fatalf("threads to index: %v", got)
	}
	if n, err := queryStrings(t.Context(), s.DB, `SELECT id FROM thread_search_events`); err != nil || len(n) != 0 {
		t.Fatalf("the migration indexed %v, %v", n, err)
	}
	// Deleting events still reports how many there were, not the index rows.
	n, err := s.DeleteSessionEventsFrom(t.Context(), db.DeleteSessionEventsFromParams{SessionID: "s1", Seq: 1})
	if err != nil || n != 1 {
		t.Fatalf("deleted %d, %v", n, err)
	}
}
