package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

// Deleting a thread's events takes long: on a cold slow disk seconds for a long
// thread, and SQLite has one writer. So a deletion has two parts. The first is
// one short transaction that takes effect at once: the agent's row goes with all
// that belongs to it, and the threads move to a placeholder agent, where nothing
// finds them. The second deletes their events in small transactions, in the
// background. The placeholder is all it needs to know, so it carries on after a
// restart.

const (
	deletedPrefix = "deleted" // ids are deleted_<random>; the queries know it too

	// How long a batch of the second part should keep other writers waiting.
	// Batches grow and shrink to get there.
	purgeHold    = 40 * time.Millisecond
	purgeMinRows = 10
	purgeMaxRows = 500
	// A batch ends at this many bytes per row it may have. One event can be
	// larger than a whole batch; it is then deleted alone.
	purgeRowBytes = 8 << 10
	purgeMinPause = 5 * time.Millisecond
)

// RemoveAgent deletes an agent and everything that belongs to it. Call
// PurgeDeleted after q's transaction committed.
func RemoveAgent(ctx context.Context, q *db.Queries, agentID string) error {
	err := moveToDeleted(ctx, q, func(deletedID string) (int64, error) {
		return q.MoveAgentThreadsToDeleted(ctx, db.MoveAgentThreadsToDeletedParams{DeletedID: deletedID, AgentID: agentID})
	})
	if err != nil {
		return err
	}
	return q.DeleteAgent(ctx, agentID)
}

// RemoveThreads deletes threads and everything that belongs to them. Call
// PurgeDeleted after q's transaction committed.
func RemoveThreads(ctx context.Context, q *db.Queries, threadIDs []string) error {
	return moveToDeleted(ctx, q, func(deletedID string) (moved int64, err error) {
		for _, threadID := range threadIDs {
			n, err := q.MoveThreadToDeleted(ctx, db.MoveThreadToDeletedParams{DeletedID: deletedID, ID: threadID})
			if err != nil {
				return 0, err
			}
			moved += n
		}
		return moved, nil
	})
}

func moveToDeleted(ctx context.Context, q *db.Queries, move func(deletedID string) (int64, error)) error {
	if err := q.EnsureDeletedUser(ctx); err != nil {
		return err
	}
	deletedID := id.New(deletedPrefix)
	if err := q.CreateDeletedAgent(ctx, db.CreateDeletedAgentParams{ID: deletedID, Now: time.Now().Unix()}); err != nil {
		return err
	}
	moved, err := move(deletedID)
	if err != nil {
		return err
	}
	if moved == 0 {
		return q.DeleteEmptyDeletedAgent(ctx, deletedID)
	}
	for _, del := range []func(context.Context, string) error{
		q.DeleteSharesOfDeleted, q.DeleteQueueOfDeleted, q.DeleteReviewCommentsOfDeleted,
		q.DeleteSchedulesOfDeleted, q.DeleteWebhooksOfDeleted,
	} {
		if err := del(ctx, deletedID); err != nil {
			return err
		}
	}
	return nil
}

// purger runs the second part of deletions, one at a time.
type purger struct {
	wg sync.WaitGroup

	mu      sync.Mutex
	cancel  context.CancelFunc // set while running
	again   bool               // PurgeDeleted was called while running
	stopped bool
}

// stop ends the purge, wherever it is, and keeps it from starting again.
func (p *purger) stop() {
	p.mu.Lock()
	p.stopped = true
	if p.cancel != nil {
		p.cancel()
	}
	p.mu.Unlock()
	p.wg.Wait()
}

// PurgeDeleted makes the events of deleted threads go away, in the background.
// Call it after a deletion, and once when the server starts.
func (s *Store) PurgeDeleted() {
	p := &s.purge
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	if p.cancel != nil {
		p.again = true
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.wg.Go(func() { s.runPurge(ctx) })
}

func (s *Store) runPurge(ctx context.Context) {
	p := &s.purge
	const minRetry, maxRetry = time.Second, time.Minute
	retry := minRetry
	for {
		err := s.purgeAll(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("removing the events of deleted threads failed; trying again", "in", retry, "err", err)
			sleep(ctx, retry)
			retry = min(2*retry, maxRetry)
			continue
		}
		retry = minRetry
		p.mu.Lock()
		if !p.again || p.stopped {
			p.cancel()
			p.cancel = nil
			p.mu.Unlock()
			return
		}
		p.again = false
		p.mu.Unlock()
	}
}

// purgeAll removes everything deleted. What fails does not hold up the rest.
func (s *Store) purgeAll(ctx context.Context) error {
	ids, err := s.ListRemovedAgents(ctx)
	if err != nil {
		return err
	}
	var errs error
	for _, deletedID := range ids {
		start := time.Now()
		events, err := s.purgeOne(ctx, deletedID)
		if err != nil {
			errs = errors.Join(errs, err)
			continue
		}
		slog.Info("removed the events of deleted threads", "events", events, "took", time.Since(start))
	}
	return errs
}

func (s *Store) purgeOne(ctx context.Context, deletedID string) (events int, err error) {
	rows := 50
	for {
		threadID, err := s.NextDeletedThread(ctx, deletedID)
		if errors.Is(err, sql.ErrNoRows) {
			return events, s.DeleteEmptyDeletedAgent(ctx, deletedID)
		}
		if err != nil {
			return events, err
		}
		for more := true; more; {
			var n int
			var held time.Duration
			if n, more, held, err = s.purgeBatch(ctx, threadID, rows); err != nil {
				return events, err
			}
			events += n
			switch {
			case held > purgeHold:
				rows = max(rows/2, purgeMinRows)
			case held < purgeHold/4 && more:
				rows = min(rows*2, purgeMaxRows)
			}
			// Writers that wait look again only every now and then: leave them
			// at least half of the time.
			sleep(ctx, max(held, purgeMinPause))
		}
	}
}

// purgeBatch deletes the newest events of a deleted thread, and the thread with
// its last ones. held is how long it kept other writers waiting.
func (s *Store) purgeBatch(ctx context.Context, threadID string, maxRows int) (n int, more bool, held time.Duration, err error) {
	ids, more, err := s.newestEvents(ctx, threadID, maxRows)
	if err != nil {
		return 0, false, 0, err
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return 0, false, 0, err
	}
	// Deleting a row reads all of it. Read it from the disk now, while others
	// can still write.
	var size int64
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(LENGTH(data)), 0) FROM agent_session_events
		WHERE rowid IN (SELECT value FROM json_each(?))`, string(list)).Scan(&size); err != nil {
		return 0, false, 0, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	start := time.Now()
	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_session_events
		WHERE rowid IN (SELECT value FROM json_each(?)) AND session_id = ?`, string(list), threadID); err != nil {
		return 0, false, 0, err
	}
	if !more {
		if err := s.WithTx(tx).DeleteAgentSession(ctx, threadID); err != nil {
			return 0, false, 0, err
		}
	}
	err = tx.Commit()
	return len(ids), more, time.Since(start), err
}

// newestEvents returns the rowids of a thread's newest events, at least one if
// there are any, and whether there are more.
func (s *Store) newestEvents(ctx context.Context, threadID string, maxRows int) (ids []int64, more bool, err error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT rowid, OCTET_LENGTH(data) FROM agent_session_events
		WHERE session_id = ? ORDER BY seq DESC LIMIT ?`, threadID, maxRows+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	ids = []int64{}
	var bytes int64
	for rows.Next() {
		var rowid, size int64
		if err := rows.Scan(&rowid, &size); err != nil {
			return nil, false, err
		}
		bytes += size
		if len(ids) == maxRows || len(ids) > 0 && bytes > int64(maxRows)*purgeRowBytes {
			return ids, true, nil
		}
		ids = append(ids, rowid)
	}
	return ids, false, rows.Err()
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
