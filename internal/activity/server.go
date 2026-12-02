package activity

import (
	"log/slog"
	"strings"
	"sync"
	"time"
)

// KeepServer is how many records the server log keeps.
const KeepServer = 5000

// ServerEntry is one record of the controller's own log.
type ServerEntry struct {
	Seq     int64
	At      time.Time
	Level   string // debug, info, warn, error
	Type    string // component or subsystem: server, machine, tunnel, harness, ...
	Agent   string // agent id the record names, if any
	Message string
}

// ServerLog is a bounded in-memory ring of everything the controller logs.
type ServerLog struct {
	mu   sync.Mutex
	seq  int64
	buf  []ServerEntry
	head int // index of the oldest entry once full
}

// NewServerLog returns an empty server log.
func NewServerLog() *ServerLog { return &ServerLog{} }

// Add appends a record.
func (l *ServerLog) Add(at time.Time, level slog.Level, typ, agent, message string) {
	if l == nil {
		return
	}
	if len(message) > maxMessage {
		message = strings.ToValidUTF8(message[:maxMessage], "") + "…"
	}
	if at.IsZero() {
		at = time.Now()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	e := ServerEntry{Seq: l.seq, At: at, Level: levelName(level), Type: typ, Agent: agent, Message: message}
	if len(l.buf) < KeepServer {
		l.buf = append(l.buf, e)
		return
	}
	l.buf[l.head] = e
	l.head = (l.head + 1) % KeepServer
}

// ServerQuery selects records.
type ServerQuery struct {
	After    int64
	MinLevel string   // "" or debug: all
	Types    []string // empty: all
	Agent    string
	Text     string // case-insensitive substring
	Limit    int    // newest N matches (0: 500)
}

var levelRank = map[string]int{"debug": 0, "info": 1, "warn": 2, "error": 3}

// Query returns matching records, oldest first, and the types seen in the
// whole buffer with their counts.
func (l *ServerLog) Query(q ServerQuery) ([]ServerEntry, map[string]int) {
	types := map[string]int{}
	if l == nil {
		return nil, types
	}
	if q.Limit <= 0 {
		q.Limit = 500
	}
	text := strings.ToLower(q.Text)
	min := levelRank[q.MinLevel]
	want := map[string]bool{}
	for _, t := range q.Types {
		want[t] = true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.buf)
	var out []ServerEntry
	for i := 0; i < n; i++ {
		e := l.buf[(l.head+i)%n]
		types[e.Type]++
		if e.Seq <= q.After || levelRank[e.Level] < min || (len(want) > 0 && !want[e.Type]) ||
			(q.Agent != "" && e.Agent != q.Agent) ||
			(text != "" && !strings.Contains(strings.ToLower(e.Message), text)) {
			continue
		}
		out = append(out, e)
	}
	if len(out) > q.Limit {
		out = out[len(out)-q.Limit:]
	}
	return out, types
}
