package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/store/db"
)

// wakeupTool is the tool a harness (Claude Code) calls to continue the
// conversation on its own after a delay.
const wakeupTool = "ScheduleWakeup"

// wakeups follows a connection's ScheduleWakeup tool calls until they
// complete: the title comes with the first update, the input may come later.
type wakeups struct {
	mu    sync.Mutex
	calls map[string]json.RawMessage // by tool call id: its latest raw input
}

// observe takes one tool call update and returns the input of a
// ScheduleWakeup call that just completed, if any.
func (w *wakeups) observe(toolCallID, title, status string, rawInput json.RawMessage) (json.RawMessage, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	input, tracked := w.calls[toolCallID]
	if !tracked && !isWakeupTitle(title) {
		return nil, false
	}
	if len(rawInput) > 0 && string(rawInput) != "null" && string(rawInput) != "{}" {
		input = rawInput
	}
	switch status {
	case "completed":
		delete(w.calls, toolCallID)
		return input, len(input) > 0
	case "failed":
		delete(w.calls, toolCallID)
		return nil, false
	}
	if w.calls == nil {
		w.calls = map[string]json.RawMessage{}
	}
	w.calls[toolCallID] = input
	return nil, false
}

func isWakeupTitle(title string) bool {
	title = strings.TrimSpace(title)
	return title == wakeupTool || strings.HasSuffix(title, "__"+wakeupTool)
}

// wakeAt works out when a completed ScheduleWakeup call wakes the session:
// valid is false for an input it cannot read, and at is 0 when the call
// stops the loop instead.
func wakeAt(input json.RawMessage, now time.Time) (at int64, valid bool) {
	var in struct {
		DelaySeconds *float64 `json:"delaySeconds"`
		Stop         bool     `json:"stop"`
	}
	if json.Unmarshal(input, &in) != nil {
		return 0, false
	}
	if in.Stop {
		return 0, true
	}
	if in.DelaySeconds == nil || *in.DelaySeconds <= 0 {
		return 0, false
	}
	return now.Add(time.Duration(*in.DelaySeconds * float64(time.Second))).Unix(), true
}

// noteWakeupCall records what a tool call update means for when the session
// wakes itself up.
func (c *harnessConn) noteWakeupCall(sessionID, toolCallID, title, status string, rawInput any) {
	var raw json.RawMessage
	switch v := rawInput.(type) {
	case nil:
	case json.RawMessage:
		raw = v
	default:
		raw, _ = json.Marshal(v)
	}
	input, done := c.wakeups.observe(toolCallID, title, status, raw)
	if !done {
		return
	}
	at, ok := wakeAt(input, time.Now())
	if !ok {
		return
	}
	wake := sql.NullInt64{Int64: at, Valid: at != 0}
	if err := c.m.store.SetSessionWakeAt(context.WithoutCancel(c.m.ctx), db.SetSessionWakeAtParams{WakeAt: wake, ID: sessionID}); err != nil {
		c.m.lg.Warn("record scheduled wake-up", "session", sessionID, "err", err)
	}
}
