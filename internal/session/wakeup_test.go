package session

import (
	"encoding/json"
	"testing"
	"time"
)

func TestWakeupsObserve(t *testing.T) {
	var w wakeups
	// Other tools are ignored.
	if _, ok := w.observe("t0", "Bash", "completed", json.RawMessage(`{"delaySeconds":60}`)); ok {
		t.Fatal("a non-wakeup tool counted")
	}
	// Title first, input later, then completion without input.
	if _, ok := w.observe("t1", "ScheduleWakeup", "pending", nil); ok {
		t.Fatal("pending counted")
	}
	if _, ok := w.observe("t1", "", "in_progress", json.RawMessage(`{"delaySeconds":300,"reason":"CI"}`)); ok {
		t.Fatal("in progress counted")
	}
	in, ok := w.observe("t1", "", "completed", nil)
	if !ok || string(in) != `{"delaySeconds":300,"reason":"CI"}` {
		t.Fatalf("completed: %s %v", in, ok)
	}
	// Forgotten once done; a failed call never counts.
	if _, ok := w.observe("t1", "", "completed", nil); ok {
		t.Fatal("counted twice")
	}
	w.observe("t2", "mcp__x__ScheduleWakeup", "pending", json.RawMessage(`{"delaySeconds":60}`))
	if _, ok := w.observe("t2", "", "failed", nil); ok {
		t.Fatal("failed counted")
	}
	if len(w.calls) != 0 {
		t.Fatalf("leaked calls: %v", w.calls)
	}
}

func TestWakeAt(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, c := range []struct {
		in    string
		at    int64
		valid bool
	}{
		{`{"delaySeconds":270,"prompt":"go"}`, 1270, true},
		{`{"delaySeconds":90.5}`, 1090, true},
		{`{"stop":true}`, 0, true},
		{`{"delaySeconds":0}`, 0, false},
		{`{"reason":"x"}`, 0, false},
		{`not json`, 0, false},
	} {
		at, valid := wakeAt(json.RawMessage(c.in), now)
		if at != c.at || valid != c.valid {
			t.Errorf("%s: %d %v, want %d %v", c.in, at, valid, c.at, c.valid)
		}
	}
}
