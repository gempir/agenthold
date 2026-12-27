package session

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"strings"

	"github.com/gempir/agenthold/internal/store/db"
)

const (
	defaultHistoryLimit = 80
	maxHistoryLimit     = 500
	historyBatchSize    = 500
	historyMaxRawRows   = 12000
	historyMaxRawBytes  = 4 << 20 // 4 MiB per page
)

// HistoryPage is one compacted slice of a session's event log in ascending
// sequence order.
type HistoryPage struct {
	Events     []Event
	OldestSeq  int64
	LastSeq    int64
	HasMore    bool
	MetaEvents []Event
}

type textChunkPayload struct {
	SessionUpdate string `json:"sessionUpdate"`
	Content       struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func parseTextChunk(raw json.RawMessage) (kind string, text string, ok bool) {
	if !bytes.Contains(raw, []byte("_chunk")) {
		return "", "", false
	}
	var p textChunkPayload
	if json.Unmarshal(raw, &p) != nil {
		return "", "", false
	}
	switch p.SessionUpdate {
	case "agent_message_chunk", "agent_thought_chunk", "user_message_chunk":
	default:
		return "", "", false
	}
	if p.Content.Type != "" && p.Content.Type != "text" {
		return "", "", false
	}
	return p.SessionUpdate, p.Content.Text, true
}

func isAvailableCommandsUpdate(ev Event) bool {
	return ev.Type == EventUpdate && bytes.Contains(ev.Data, []byte("available_commands_update"))
}

// CompactEvents coalesces consecutive streaming text chunks of the same kind
// (agent_message_chunk, agent_thought_chunk, user_message_chunk) into one
// event carrying the last sequence number of the run.
func CompactEvents(events []Event) []Event {
	if len(events) <= 1 {
		return events
	}
	out := make([]Event, 0, len(events))
	var (
		pendingKind  string
		pendingFirst Event
		pendingLast  Event
		pendingCount int
		pendingText  strings.Builder
	)
	flush := func() {
		if pendingCount == 0 {
			return
		}
		if pendingCount == 1 {
			out = append(out, pendingFirst)
		} else {
			payload := struct {
				SessionUpdate string `json:"sessionUpdate"`
				Content       struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}{
				SessionUpdate: pendingKind,
			}
			payload.Content.Type = "text"
			payload.Content.Text = pendingText.String()
			data, err := json.Marshal(payload)
			if err != nil {
				out = append(out, pendingLast)
			} else {
				out = append(out, Event{
					Seq:    pendingLast.Seq,
					At:     pendingLast.At,
					Type:   EventUpdate,
					UserID: pendingLast.UserID,
					Data:   data,
				})
			}
		}
		pendingKind = ""
		pendingCount = 0
		pendingText.Reset()
	}

	for _, ev := range events {
		if ev.Type == EventUpdate {
			if kind, text, ok := parseTextChunk(ev.Data); ok {
				if pendingCount > 0 && pendingKind == kind {
					pendingText.WriteString(text)
					pendingLast = ev
					pendingCount++
					continue
				}
				flush()
				pendingKind = kind
				pendingFirst = ev
				pendingLast = ev
				pendingCount = 1
				pendingText.WriteString(text)
				continue
			}
		}
		flush()
		out = append(out, ev)
	}
	flush()
	return out
}

func clampHistoryLimit(limit int) int {
	if limit <= 0 {
		return defaultHistoryLimit
	}
	return min(limit, maxHistoryLimit)
}

// historyPage walks backwards from `before` (or the latest event when before <= 0)
// and returns a compacted page in ascending order.
func (l *log) historyPage(ctx context.Context, sessionID string, before int64, limit int) (HistoryPage, error) {
	l.flushSession(ctx, sessionID)
	limit = clampHistoryLimit(limit)
	cursor := before
	if cursor <= 0 {
		cursor = math.MaxInt64
	}

	var (
		descRows       []Event
		rawBytes       int
		compactedCount int
		prevChunkKind  string
		hasMore        bool
	)

	for len(descRows) < historyMaxRawRows && rawBytes < historyMaxRawBytes {
		rows, err := l.store.ListSessionEventsBefore(ctx, db.ListSessionEventsBeforeParams{
			SessionID: sessionID,
			Seq:       cursor,
			Limit:     historyBatchSize + 1,
		})
		if err != nil {
			return HistoryPage{}, err
		}
		moreInDB := len(rows) > historyBatchSize
		if moreInDB {
			rows = rows[:historyBatchSize]
		}
		if len(rows) == 0 {
			hasMore = false
			break
		}

		stoppedEarly := false
		for i, r := range rows {
			ev := eventFromRow(r)
			kind, _, isChunk := "", "", false
			if ev.Type == EventUpdate {
				kind, _, isChunk = parseTextChunk(ev.Data)
			}
			// If we already hit the compacted target and we're transitioning out of
			// a chunk run (or on a non-chunk event), stop cleanly without splitting
			// a streaming message across pages.
			if compactedCount >= limit && (!isChunk || kind != prevChunkKind) {
				hasMore = true
				stoppedEarly = true
				break
			}
			if !isChunk || kind != prevChunkKind {
				compactedCount++
			}
			if isChunk {
				prevChunkKind = kind
			} else {
				prevChunkKind = ""
			}
			descRows = append(descRows, ev)
			rawBytes += len(ev.Data)
			cursor = ev.Seq

			if len(descRows) >= historyMaxRawRows || rawBytes >= historyMaxRawBytes {
				hasMore = moreInDB || i+1 < len(rows)
				stoppedEarly = true
				break
			}
		}
		if stoppedEarly {
			break
		}
		if !moreInDB {
			hasMore = false
			break
		}
		hasMore = true
	}

	if len(descRows) == 0 {
		return HistoryPage{}, nil
	}

	// Reverse into ascending order.
	ascRows := make([]Event, len(descRows))
	for i, ev := range descRows {
		ascRows[len(descRows)-1-i] = ev
	}

	// When more history exists before this page, prefer starting cleanly on a
	// user prompt boundary so turns (tool calls + updates, permissions) aren't
	// split in half — as long as doing so leaves a healthy page.
	if hasMore {
		minKeep := max(limit/2, 15)
		for i, ev := range ascRows {
			if ev.Type == EventPrompt && i > 0 {
				tailCompacted := countCompacted(ascRows[i:])
				if tailCompacted >= minKeep {
					ascRows = ascRows[i:]
				}
				break
			}
		}
	}

	oldestSeq := ascRows[0].Seq
	lastSeq := ascRows[len(ascRows)-1].Seq
	compacted := CompactEvents(ascRows)

	var metaEvents []Event
	// On the initial tail load of a truncated session, preserve the latest
	// available_commands_update (usually emitted in the opening events) so slash
	// commands like /compact remain available without fetching the whole log.
	if before <= 0 && hasMore {
		hasCmds := false
		for _, ev := range compacted {
			if isAvailableCommandsUpdate(ev) {
				hasCmds = true
				break
			}
		}
		if !hasCmds {
			if headRows, err := l.store.ListSessionEvents(ctx, db.ListSessionEventsParams{
				SessionID: sessionID,
				Seq:       0,
				Limit:     20,
			}); err == nil {
				var latestCmd *Event
				for _, r := range headRows {
					if r.Seq >= oldestSeq {
						break
					}
					ev := eventFromRow(r)
					if isAvailableCommandsUpdate(ev) {
						cp := ev
						latestCmd = &cp
					}
				}
				if latestCmd != nil {
					metaEvents = append(metaEvents, *latestCmd)
				}
			}
		}
		// A page that starts mid-turn (no prompt or turn_end in it) carries the
		// turn's prompt so the client knows when the turn began.
		if !hasTurnBoundary(ascRows) {
			if r, err := l.store.LatestSessionPromptBefore(ctx, db.LatestSessionPromptBeforeParams{
				SessionID: sessionID,
				Seq:       oldestSeq,
			}); err == nil {
				metaEvents = append(metaEvents, eventFromRow(r))
			}
		}
	}

	return HistoryPage{
		Events:     compacted,
		OldestSeq:  oldestSeq,
		LastSeq:    lastSeq,
		HasMore:    hasMore,
		MetaEvents: metaEvents,
	}, nil
}

func hasTurnBoundary(evs []Event) bool {
	for _, ev := range evs {
		if ev.Type == EventPrompt || ev.Type == EventTurnEnd {
			return true
		}
	}
	return false
}

func countCompacted(asc []Event) int {
	n := 0
	prevKind := ""
	for _, ev := range asc {
		if ev.Type == EventUpdate {
			if kind, _, ok := parseTextChunk(ev.Data); ok {
				if kind != prevKind {
					n++
					prevKind = kind
				}
				continue
			}
		}
		prevKind = ""
		n++
	}
	return n
}

// subscribeTail loads only the latest compacted tail page without holding the
// global log mutex during the main DB read, then atomically catches up any
// events appended concurrently and registers the live subscription.
func (l *log) subscribeTail(ctx context.Context, sessionID string, limit int, viewer *Viewer) (HistoryPage, *Subscription, error) {
	if viewer != nil && viewer.Activity == "" {
		v := *viewer
		v.Activity = "idle"
		viewer = &v
	}
	page, err := l.historyPage(ctx, sessionID, 0, limit)
	if err != nil {
		return HistoryPage{}, nil, err
	}

	s := &Subscription{
		C:        make(chan Event, 1024),
		Presence: make(chan []Viewer, 1),
		Queue:    make(chan QueueUpdate, 1),
		Notice:   make(chan StreamNotice, 32),
		viewer:   viewer,
		l:        l,
		session:  sessionID,
		lost:     make(chan struct{}),
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	after := page.LastSeq
	var extra []Event
	for {
		rows, err := l.store.ListSessionEvents(ctx, db.ListSessionEventsParams{
			SessionID: sessionID,
			Seq:       after,
			Limit:     1000,
		})
		if err != nil {
			return HistoryPage{}, nil, err
		}
		for _, r := range rows {
			extra = append(extra, eventFromRow(r))
			after = r.Seq
		}
		if len(rows) < 1000 {
			break
		}
	}
	if len(extra) > 0 {
		if page.OldestSeq == 0 {
			page.OldestSeq = extra[0].Seq
		}
		page.LastSeq = extra[len(extra)-1].Seq
		page.Events = CompactEvents(append(page.Events, extra...))
	}

	if l.subs[sessionID] == nil {
		l.subs[sessionID] = map[*Subscription]struct{}{}
	}
	l.subs[sessionID][s] = struct{}{}
	l.broadcastPresence(sessionID)
	return page, s, nil
}

// HistoryPage returns one compacted page of stored session events.
func (m *Manager) HistoryPage(ctx context.Context, sessionID string, before int64, limit int) (HistoryPage, error) {
	return m.log.historyPage(ctx, sessionID, before, limit)
}

// SubscribeTail returns the latest compacted tail page of a session and a live
// subscription for all subsequent events without gaps or duplicates.
func (m *Manager) SubscribeTail(ctx context.Context, sessionID string, limit int, viewer *Viewer) (HistoryPage, *Subscription, error) {
	return m.log.subscribeTail(ctx, sessionID, limit, viewer)
}
