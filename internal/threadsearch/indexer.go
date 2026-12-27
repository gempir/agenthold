package threadsearch

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

const (
	// indexFallbackInterval is the safety-net polling interval when no Notify
	// signal arrived (e.g. after a restart or migration backfill).
	indexFallbackInterval = 60 * time.Second
	// indexDebounce coalesces bursts of streamed events before indexing.
	indexDebounce = 2 * time.Second
)

var (
	// A batch ends at whichever comes first. The text decides how long other
	// writes wait, the events how much is read at once.
	batchText   = 8 << 10
	batchEvents = 500
	// Rows of deleted events removed from the text index at once.
	batchDelete = 200
	// Pages of the text index merged at once.
	batchMerge = 8
)

// Indexer adds new events to the search index, and after an upgrade the ones
// from before it. It can stop at any point and carries on from there.
type Indexer struct {
	Store *store.Store
	Log   *slog.Logger

	rebuilt  bool // at most once per start, should that not help
	wakeOnce sync.Once
	wake     chan struct{}
}

func (x *Indexer) wakeCh() chan struct{} {
	x.wakeOnce.Do(func() { x.wake = make(chan struct{}, 1) })
	return x.wake
}

// Notify signals that new searchable events were appended so the indexer
// wakes promptly instead of polling SQLite while idle. Non-blocking.
func (x *Indexer) Notify() {
	select {
	case x.wakeCh() <- struct{}{}:
	default:
	}
}

// Run indexes until ctx ends. It runs once at startup (for any backlog), then
// wakes on Notify() with a short debounce or on the fallback interval.
func (x *Indexer) Run(ctx context.Context) {
	if err := x.passOrRebuild(ctx); err != nil && ctx.Err() == nil {
		x.Log.Warn("indexing threads for search", "err", err)
	}
	t := time.NewTicker(indexFallbackInterval)
	defer t.Stop()
	wake := x.wakeCh()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			// Short debounce so a burst of streaming events indexes in one pass.
			dt := time.NewTimer(indexDebounce)
			select {
			case <-ctx.Done():
				dt.Stop()
				return
			case <-dt.C:
			}
			// Drain any notification that arrived during the debounce window.
			select {
			case <-wake:
			default:
			}
		case <-t.C:
		}
		if err := x.passOrRebuild(ctx); err != nil && ctx.Err() == nil {
			x.Log.Warn("indexing threads for search", "err", err)
		}
	}
}

func (x *Indexer) passOrRebuild(ctx context.Context) error {
	err := x.Pass(ctx)
	if !broken(err) || x.rebuilt {
		return err
	}
	x.rebuilt = true
	x.Log.Warn("the thread search index is broken; building a new one", "err", err)
	return x.rebuild(ctx)
}

// Pass removes deleted threads from the index and indexes every thread that has
// something to index, the most recently updated first. A thread that fails does
// not hold up the others.
func (x *Indexer) Pass(ctx context.Context) error {
	deleted, err := x.Store.ListDeletedThreadsToUnindex(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(deleted, 0) && !x.rebuilt { // ReportThreadSearchBroken
		return errReported
	}
	var errs error
	for _, num := range deleted {
		errs = errors.Join(errs, x.repeat(ctx, func(ctx context.Context) (bool, error) { return x.unindex(ctx, num) }), x.repeat(ctx, x.merge))
	}
	ids, err := x.Store.ListThreadsToIndex(ctx)
	if err != nil {
		return errors.Join(errs, err)
	}
	for _, id := range ids {
		errs = errors.Join(errs, x.repeat(ctx, func(ctx context.Context) (bool, error) {
			more, err := x.batch(ctx, id)
			if err != nil {
				return false, err
			}
			return more, x.repeat(ctx, x.merge)
		}))
	}
	return errs
}

// rebuild starts over with an empty index. Search reads the log until the
// following passes have filled it.
func (x *Indexer) rebuild(ctx context.Context) error {
	tx, err := x.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		`DROP TABLE IF EXISTS thread_search_text`,
		`CREATE VIRTUAL TABLE thread_search_text USING fts5(
			body, tokenize='trigram', content='', contentless_delete=1
		)`, // as in migration 00051
		`INSERT INTO thread_search_text (thread_search_text, rank) VALUES ('automerge', 0)`,
		`DELETE FROM thread_search_events`,
		`DELETE FROM thread_search_deleted`,
		`UPDATE thread_search SET pending_from = 0, edits = edits + 1`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// repeat runs batches until there are no more, and leaves the database to
// others at least half of the time.
func (x *Indexer) repeat(ctx context.Context, batch func(context.Context) (more bool, err error)) error {
	for more := true; more; {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		start := time.Now()
		var err error
		if more, err = batch(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Since(start)):
		}
	}
	return nil
}

// merge does a step of merging what the batches added to the text index, which
// keeps searches fast, and reports whether there is more to do.
func (x *Indexer) merge(ctx context.Context) (more bool, err error) {
	tx, err := x.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	var before, after int64
	if err := tx.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&before); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO thread_search_text (thread_search_text, rank) VALUES ('merge', ?)`, batchMerge); err != nil {
		return false, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&after); err != nil {
		return false, err
	}
	// The statement itself is one change (https://sqlite.org/fts5.html#the_merge_command).
	return after-before >= 2, tx.Commit()
}

// unindex removes rows of a deleted thread from the text index and reports
// whether there are more.
func (x *Indexer) unindex(ctx context.Context, num int64) (more bool, err error) {
	tx, err := x.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if more, err = unindexFrom(ctx, tx, rowID(num, 0)); err != nil {
		return false, err
	}
	if !more {
		if err := x.Store.WithTx(tx).ForgetDeletedThread(ctx, num); err != nil {
			return false, err
		}
	}
	return more, tx.Commit()
}

// unindexFrom removes rows of a thread from the text index, from row first on,
// and reports whether there are more.
func unindexFrom(ctx context.Context, tx *sql.Tx, first int64) (more bool, err error) {
	res, err := tx.ExecContext(ctx, `DELETE FROM thread_search_text WHERE rowid IN (
		SELECT rowid FROM thread_search_text WHERE rowid BETWEEN ? AND ? LIMIT ?)`,
		first, first|math.MaxUint32, batchDelete)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == int64(batchDelete), err
}

type indexRow struct {
	seq        int64
	typ        string
	data, text string
}

// indexBatch is a stretch of a thread's log to index.
type indexBatch struct {
	thread db.ThreadSearch // as it was before reading the log
	rows   []indexRow      // the events with text
	next   int64           // the seq after the stretch
	more   bool            // it ended before the log did
}

// batch indexes the next events of a thread and reports whether there are more.
// It reads and parses them before it takes the write lock.
func (x *Indexer) batch(ctx context.Context, sessionID string) (more bool, err error) {
	b, err := x.read(ctx, sessionID)
	if b == nil || err != nil {
		return false, err
	}
	return x.write(ctx, b)
}

func (x *Indexer) write(ctx context.Context, b *indexBatch) (more bool, err error) {
	tx, err := x.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := x.Store.WithTx(tx)
	now, err := q.GetThreadSearch(ctx, b.thread.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	state := b.thread
	if now != state {
		return true, nil // what was read has been changed or deleted: read again
	}
	// Rows from pending_from on do not count: a rewind left them.
	if old, err := unindexFrom(ctx, tx, rowID(state.Num, state.PendingFrom.Int64)); err != nil {
		return false, err
	} else if old {
		return true, tx.Commit()
	}
	if err := q.DeleteIndexedEvents(ctx, db.DeleteIndexedEventsParams{
		First: rowID(state.Num, state.PendingFrom.Int64), Last: rowID(state.Num, math.MaxUint32),
	}); err != nil {
		return false, err
	}
	for _, r := range b.rows {
		id := rowID(state.Num, r.seq)
		// Leave images and the like in the log.
		data := sql.NullString{String: r.data, Valid: len(r.data) <= 1024+4*len(r.text)}
		if err := q.InsertIndexedEvent(ctx, db.InsertIndexedEventParams{ID: id, Type: r.typ, Data: data}); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_search_text (rowid, body) VALUES (?, ?)`, id, indexText(r.text)); err != nil {
			return false, err
		}
	}
	// Events may have been appended since they were read.
	left, err := q.SessionHasEventsFrom(ctx, db.SessionHasEventsFromParams{SessionID: state.SessionID, Seq: b.next})
	if err != nil {
		return false, err
	}
	if err := q.SetThreadIndexed(ctx, db.SetThreadIndexedParams{
		PendingFrom: sql.NullInt64{Int64: b.next, Valid: left != 0}, Num: state.Num,
	}); err != nil {
		return false, err
	}
	return b.more, tx.Commit()
}

// read returns the next batch of a thread, nil if there is nothing to index.
func (x *Indexer) read(ctx context.Context, sessionID string) (*indexBatch, error) {
	state, err := x.Store.GetThreadSearch(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !state.PendingFrom.Valid {
		return nil, nil // deleted or done meanwhile
	}
	if err != nil {
		return nil, err
	}
	rows, err := x.Store.DB.QueryContext(ctx,
		`SELECT seq, type, data FROM agent_session_events WHERE session_id = ? AND seq >= ? ORDER BY seq LIMIT ?`,
		sessionID, state.PendingFrom.Int64, batchEvents)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	b := &indexBatch{thread: state, next: state.PendingFrom.Int64}
	events, size := 0, 0
	for !b.more && rows.Next() {
		var r indexRow
		if err := rows.Scan(&r.seq, &r.typ, &r.data); err != nil {
			return nil, err
		}
		if r.text = Text(r.typ, r.data); r.text != "" {
			b.rows = append(b.rows, r)
			size += len(r.text)
		}
		events++
		b.next = r.seq + 1
		b.more = events == batchEvents || size >= batchText
	}
	return b, rows.Err()
}

// indexText is what the text index stores for a text. Search looks for a
// lowercase needle in the lowercase text; so does the index, which would
// otherwise fold case by its own, older Unicode tables. It stops at NUL.
func indexText(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "\x00", " ")
}
