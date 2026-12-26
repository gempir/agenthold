package session

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

// An event is not lost when the database is busy for longer than one attempt
// waits, and later events keep their place behind it.
func TestAppendRetriesWhenBusy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "a.db")
	open := func() *store.Store {
		st, err := store.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return st
	}
	st, other := open(), open()
	for _, q := range []string{
		`INSERT INTO users (id, email, name, created_at, updated_at) VALUES ('u', '', '', 1, 1)`,
		`INSERT INTO agents (id, owner_id, name, image, cpus, memory_mb, created_at, updated_at) VALUES ('a', 'u', '', '', 1, 1, 1, 1)`,
		`INSERT INTO agent_sessions (id, agent_id, title, created_by, created_at, updated_at) VALUES ('s', 'a', '', 'u', 1, 1)`,
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	const busy = 200 * time.Millisecond
	st.DB.SetMaxOpenConns(1)
	if _, err := st.DB.ExecContext(ctx, `PRAGMA busy_timeout = 200`); err != nil {
		t.Fatal(err)
	}
	l := newLog(st)
	hold := func() (release func()) {
		tx, err := other.DB.BeginTx(ctx, nil) // takes the write lock
		if err != nil {
			t.Fatal(err)
		}
		return func() { _ = tx.Rollback() }
	}

	release := hold()
	first := make(chan error, 1)
	go func() { first <- l.append(ctx, "s", EventNotice, "", "first") }()
	time.Sleep(busy * 3 / 2) // into the second attempt
	release()
	if err := <-first; err != nil {
		t.Fatalf("lost: %v", err)
	}
	if err := l.append(ctx, "s", EventNotice, "", "second"); err != nil {
		t.Fatal(err)
	}

	release = hold()
	err := l.append(ctx, "s", EventNotice, "", "never")
	release()
	if !store.IsBusy(err) {
		t.Fatalf("append to a database that stays busy: %v", err)
	}
	if err := l.append(ctx, "s", EventNotice, "", "third"); err != nil {
		t.Fatal(err)
	}
	evs, err := st.ListSessionEvents(ctx, db.ListSessionEventsParams{SessionID: "s", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Errorf("event %d has seq %d", i, ev.Seq)
		}
		got += ev.Data
	}
	if got != `"first""second""third"` {
		t.Fatalf("events: %s", got)
	}
}
