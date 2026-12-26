// Package threadsearch finds threads by what was said in them.
//
// The event log is the truth. Migration 00051 keeps, next to it, an index of
// the few events that have searchable text; Indexer fills it in the background
// and Search reads whatever is not indexed yet from the log.
package threadsearch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/gempir/agenthold/internal/session"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

// The limits are variables so that tests reach them with little data.

// maxCandidates is how many events the text index may name before Search stops
// asking it: a term this common is found sooner by reading the newest threads.
var maxCandidates = 5000

// maxLogReads is how many threads' logs Search reads one by one. With more to
// read, right after an upgrade, one pass over the whole log is faster.
var maxLogReads = 20

// seqBits is how many bits of an index row's id hold the event's seq; the
// thread's number is above them.
const seqBits = 32

func rowID(num, seq int64) int64 { return num<<seqBits | seq }

// Match is a thread and the newest event in it that contains the needle.
type Match struct {
	Session   db.AgentSession
	AgentName string
	Seq       int64
	Text      string
}

// Text returns what an event says to a reader: a prompt, a message, an error or
// a tool call's title. It is empty for anything else, like tool output.
func Text(typ, data string) string {
	switch typ {
	case session.EventPrompt:
		var p struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(data), &p) == nil {
			return p.Text
		}
	case session.EventError:
		var e struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(data), &e) == nil {
			return e.Message
		}
	case session.EventUpdate:
		var u struct {
			SessionUpdate string `json:"sessionUpdate"`
			Title         string `json:"title"`
			Content       struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal([]byte(data), &u) == nil {
			if u.Content.Text != "" {
				return u.Content.Text
			}
			if u.Title != "" {
				return u.Title
			}
		}
	}
	return ""
}

// These queries keep only events whose stored JSON contains the needle, and
// matches those whose text does.
const (
	logQuery = `
SELECT seq, type, data FROM agent_session_events
WHERE session_id = ? AND seq >= ? AND type IN ('prompt', 'update', 'error')
  AND INSTR(LOWER(data), CAST(? AS TEXT)) > 0
ORDER BY seq DESC`

	wholeLogQuery = `
SELECT e.session_id, e.seq, e.type, e.data
FROM agent_session_events e -- CROSS JOIN: in the order it is on disk
CROSS JOIN thread_search x ON x.session_id = e.session_id
WHERE e.type IN ('prompt', 'update', 'error')
  AND INSTR(LOWER(e.data), CAST(? AS TEXT)) > 0
  AND e.seq >= x.pending_from`

	indexQuery = `
SELECT seq, type, data FROM (
    SELECT e.id, e.id & 0xffffffff AS seq, e.type AS type, COALESCE(e.data, (
        SELECT l.data FROM agent_session_events l WHERE l.session_id = ? AND l.seq = e.id & 0xffffffff
    )) AS data
    FROM thread_search_events e WHERE e.id BETWEEN ? AND ?
)
WHERE INSTR(LOWER(data), CAST(? AS TEXT)) > 0
ORDER BY id DESC`

	// Bounds indexQuery to the newest row that may match. It reads forwards
	// (+id keeps SQLite from starting at the end): on a cold spinning disk that
	// is many times faster than indexQuery reading a whole thread backwards.
	scanQuery = `
SELECT COALESCE(MAX(+id), 0) FROM thread_search_events
WHERE id BETWEEN ? AND ? AND (data IS NULL OR INSTR(LOWER(data), CAST(? AS TEXT)) > 0)`
)

// Search returns the threads the user can search that have a message containing
// needle (lowercase), most recently updated first, leaving out those in skip.
func Search(ctx context.Context, st *store.Store, userID, needle string, skip map[string]bool, limit int) ([]Match, error) {
	// One snapshot: the indexer moves events from "in the log" to "indexed".
	tx, err := st.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := st.WithTx(tx)
	threads, err := q.ListSearchableThreads(ctx, userID)
	if err != nil {
		return nil, err
	}
	newest, all, err := candidates(ctx, tx, needle)
	if broken(err) {
		// The log and the text are still there: read those, and have the
		// indexer build a new index.
		all = true
		defer func() {
			_ = tx.Rollback()
			_ = st.ReportThreadSearchBroken(ctx)
		}()
	} else if err != nil {
		return nil, err
	}

	type found struct {
		match
		thread db.ListSearchableThreadsRow
	}
	var hits []found
	logReads := 0
	var wholeLog map[string]match
	for i := 0; i < len(threads) && len(hits) < limit; {
		// Threads updated in the same second are ordered by the seq of their match.
		var same []found
		for at := threads[i].UpdatedAt; i < len(threads) && threads[i].UpdatedAt == at; i++ {
			t := threads[i]
			if skip[t.ID] {
				continue
			}
			f := found{thread: t}
			last := int64(math.MaxUint32)
			if t.PendingFrom.Valid {
				last = t.PendingFrom.Int64 - 1
				if logReads++; logReads <= maxLogReads {
					f.match, err = newestMatch(ctx, tx, needle, logQuery, t.ID, t.PendingFrom.Int64, needle)
				} else {
					if wholeLog == nil {
						wholeLog, err = searchWholeLog(ctx, tx, needle)
					}
					f.match = wholeLog[t.ID]
				}
				if err != nil {
					return nil, err
				}
			}
			if f.text == "" && t.Num != 0 {
				lo, hi := rowID(t.Num, 0), rowID(t.Num, 0)+last
				if !all {
					hi = min(hi, newest[t.Num]) // no candidate: 0, an empty range
				} else if !hasTrigram(needle) { // may well be nowhere
					err = tx.QueryRowContext(ctx, scanQuery, lo, hi, needle).Scan(&hi)
					if err != nil {
						return nil, err
					}
				}
				if lo <= hi {
					if f.match, err = newestMatch(ctx, tx, needle, indexQuery, t.ID, lo, hi, needle); err != nil {
						return nil, err
					}
				}
			}
			if f.text != "" {
				same = append(same, f)
			}
		}
		slices.SortStableFunc(same, func(a, b found) int { return int(b.seq - a.seq) })
		hits = append(hits, same...)
	}

	out := make([]Match, 0, min(len(hits), limit))
	for _, h := range hits[:min(len(hits), limit)] {
		s, err := q.GetAgentSession(ctx, h.thread.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, Match{Session: s, AgentName: h.thread.AgentName, Seq: h.seq, Text: h.text})
	}
	return out, nil
}

var errReported = errors.New("a search could not read the index")

// broken reports an error that says the text index is damaged or missing, not
// one that may go away, like a busy database.
func broken(err error) bool {
	if errors.Is(err, errReported) {
		return true
	}
	var e *sqlite.Error
	if !errors.As(err, &e) {
		return false
	}
	code := e.Code() & 0xff
	return code == sqlite3.SQLITE_CORRUPT || code == sqlite3.SQLITE_ERROR
}

// hasTrigram reports whether the text index can look the needle up.
func hasTrigram(needle string) bool {
	return utf8.RuneCountInString(needle) >= 3 && !strings.ContainsRune(needle, 0)
}

// candidates asks the text index which threads may contain the needle: the
// newest row that may, by thread number. all means that any thread may, because
// the index cannot tell or the needle is everywhere.
func candidates(ctx context.Context, tx *sql.Tx, needle string) (newest map[int64]int64, all bool, err error) {
	if !hasTrigram(needle) {
		return nil, true, nil
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT rowid FROM thread_search_text WHERE thread_search_text MATCH ? ORDER BY rowid DESC LIMIT ?`,
		`"`+strings.ReplaceAll(needle, `"`, `""`)+`"`, maxCandidates+1)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rows.Close() }()
	newest = map[int64]int64{}
	n := 0
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, false, err
		}
		if n++; n > maxCandidates {
			return nil, true, nil
		}
		if _, ok := newest[id>>seqBits]; !ok {
			newest[id>>seqBits] = id
		}
	}
	return newest, false, rows.Err()
}

// match is an event that contains the needle; without text there is none.
type match struct {
	seq  int64
	text string
}

func matches(typ, data, needle string) (text string, ok bool) {
	text = Text(typ, data)
	return text, text != "" && strings.Contains(strings.ToLower(text), needle)
}

// newestMatch returns the first match of a query for one thread's events.
func newestMatch(ctx context.Context, tx *sql.Tx, needle, query string, args ...any) (match, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return match{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var seq int64
		var typ, data string
		if err := rows.Scan(&seq, &typ, &data); err != nil {
			return match{}, err
		}
		if text, ok := matches(typ, data, needle); ok {
			return match{seq, text}, nil
		}
	}
	return match{}, rows.Err()
}

// searchWholeLog returns the newest match in the part of each thread's log that
// is not indexed. That is of all threads: the caller picks those of the user.
func searchWholeLog(ctx context.Context, tx *sql.Tx, needle string) (map[string]match, error) {
	rows, err := tx.QueryContext(ctx, wholeLogQuery, needle)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	newest := map[string]match{}
	for rows.Next() {
		var id, typ, data string
		var seq int64
		if err := rows.Scan(&id, &seq, &typ, &data); err != nil {
			return nil, err
		}
		if seq <= newest[id].seq {
			continue
		}
		if text, ok := matches(typ, data, needle); ok {
			newest[id] = match{seq, text}
		}
	}
	return newest, rows.Err()
}
