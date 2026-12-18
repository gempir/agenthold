package session

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/tunnel"
)

type fakeResourceGuard struct {
	mu      sync.Mutex
	low     bool
	reason  string
	nodeID  string
	changed chan struct{}
}

func newFakeResourceGuard(nodeID string) *fakeResourceGuard {
	return &fakeResourceGuard{nodeID: nodeID, changed: make(chan struct{})}
}

func (g *fakeResourceGuard) set(low bool, reason string) {
	g.mu.Lock()
	g.low = low
	g.reason = reason
	close(g.changed)
	g.changed = make(chan struct{})
	g.mu.Unlock()
}

func (g *fakeResourceGuard) Check(context.Context, string) (ResourceStatus, <-chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return ResourceStatus{Low: g.low, Reason: g.reason, NodeID: g.nodeID}, g.changed
}

func decodePauses(events []Event) []pauseEvent {
	var out []pauseEvent
	for _, ev := range events {
		if ev.Type != EventPause {
			continue
		}
		var p pauseEvent
		if json.Unmarshal(ev.Data, &p) == nil {
			out = append(out, p)
		}
	}
	return out
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestResourceGuardPausesAndResumesTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	guard := newFakeResourceGuard("local")
	guard.set(true, "host CPU at 95%")
	e.m.SetResourceGuard(guard)
	e.m.SetResourceTimings(100*time.Millisecond, 0)

	var wakes atomic.Int32
	origWake := e.m.wake
	e.m.SetWaker(func(ctx context.Context, agentID string, status func(string)) (*tunnel.Session, error) {
		wakes.Add(1)
		return origWake(ctx, agentID, status)
	})

	sub := e.start("hello")

	waitForCondition(t, 2*time.Second, "turn to pause", func() bool {
		ps := e.m.PauseState(e.sid)
		return ps != nil && ps.Reason == "host CPU at 95%"
	})
	if wakes.Load() != 0 {
		t.Fatalf("expected 0 wakes while paused, got %d", wakes.Load())
	}
	if !e.m.Running(e.sid) {
		t.Fatal("expected Running(sid) to remain true while paused")
	}

	// Recover resources: turn should wake and finish normally.
	guard.set(false, "")
	r := e.wait(sub, 5*time.Second)
	if r.text != "echo: hello" {
		t.Fatalf("text = %q, want echo: hello", r.text)
	}
	if wakes.Load() != 1 {
		t.Fatalf("expected 1 wake after recovery, got %d", wakes.Load())
	}
	if e.m.PauseState(e.sid) != nil {
		t.Fatal("expected PauseState nil after completion")
	}
	pauses := decodePauses(r.events)
	if len(pauses) != 2 || pauses[0].Status != "paused" || pauses[1].Status != "resumed" {
		t.Fatalf("pauses = %+v, want [paused, resumed]", pauses)
	}
}

func TestResourceGuardCancelWhilePaused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	guard := newFakeResourceGuard("local")
	guard.set(true, "host memory at 94% (200 MiB free)")
	e.m.SetResourceGuard(guard)
	e.m.SetResourceTimings(100*time.Millisecond, 0)

	sub := e.start("hello")
	waitForCondition(t, 2*time.Second, "turn to pause", func() bool {
		return e.m.PauseState(e.sid) != nil
	})
	if err := e.m.Cancel(context.Background(), e.sid); err != nil {
		t.Fatal(err)
	}
	r := e.wait(sub, 5*time.Second)
	if r.stop != "cancelled" {
		t.Fatalf("stop = %q, want cancelled", r.stop)
	}
	if e.m.PauseState(e.sid) != nil {
		t.Fatal("expected PauseState nil after cancel")
	}
	pauses := decodePauses(r.events)
	if len(pauses) != 2 || pauses[0].Status != "paused" || pauses[1].Status != "cancelled" {
		t.Fatalf("pauses = %+v, want [paused, cancelled]", pauses)
	}
}

func TestResourceGuardTransientFailureDoesNotBurnRetryWhileLow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	guard := newFakeResourceGuard("local")
	e.m.SetResourceGuard(guard)
	e.m.SetResourceTimings(time.Second, 0)
	e.m.retryBackoffs = []time.Duration{5 * time.Millisecond}

	origWake := e.m.wake
	var calls atomic.Int32
	e.m.SetWaker(func(ctx context.Context, agentID string, status func(string)) (*tunnel.Session, error) {
		n := calls.Add(1)
		if n == 1 {
			guard.set(true, "host CPU at 98%")
			return nil, errors.New("waiting for sandbox: context deadline exceeded")
		}
		return origWake(ctx, agentID, status)
	})

	sub := e.start("hello")
	waitForCondition(t, 2*time.Second, "pause after wake failure", func() bool {
		return e.m.PauseState(e.sid) != nil
	})
	// Recover and confirm no retry events were consumed.
	guard.set(false, "")
	r := e.wait(sub, 5*time.Second)
	if r.text != "echo: hello" {
		t.Fatalf("text = %q, want echo: hello", r.text)
	}
	if retries := decodeRetries(r.events); len(retries) != 0 {
		t.Fatalf("expected 0 automatic retries consumed while low, got %+v", retries)
	}
}

func TestResourceGuardPreemptsExcessTurnAndKeepsOneActive(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	guard := newFakeResourceGuard("local")
	e.m.SetResourceGuard(guard)
	e.m.SetResourceTimings(40*time.Millisecond, 0)

	s2, err := e.m.Create(context.Background(), agentID, "u_1", "Second")
	if err != nil {
		t.Fatal(err)
	}

	// Start turn 1 (slow) first, then turn 2 (slow).
	sub1 := e.startAndWait("slow 40")
	defer sub1.Close()
	time.Sleep(15 * time.Millisecond)

	_, sub2, err := e.m.Subscribe(context.Background(), s2.ID, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sub2.Close()
	if err := e.m.Prompt(context.Background(), s2.ID, "u_1", "U", "slow 40", nil); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 2*time.Second, "turn 2 prompting", func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return e.m.turns[s2.ID] != nil && e.m.turns[s2.ID].prompting
	})

	// Trigger sustained resource pressure: newest turn (s2) should be preempted,
	// while older turn (e.sid) keeps running.
	guard.set(true, "host CPU at 97%")
	waitForCondition(t, 3*time.Second, "turn 2 paused by preemption", func() bool {
		return e.m.PauseState(s2.ID) != nil
	})
	if e.m.PauseState(e.sid) != nil {
		t.Fatal("expected oldest turn to stay active as the single remaining turn")
	}

	// Cancel turn 1 and recover so turn 2 resumes and completes (then cancel or let finish).
	if err := e.m.Cancel(context.Background(), e.sid); err != nil {
		t.Fatal(err)
	}
	_ = e.wait(sub1, 5*time.Second)

	guard.set(false, "")
	waitForCondition(t, 2*time.Second, "turn 2 resumed", func() bool {
		return e.m.PauseState(s2.ID) == nil
	})
	if err := e.m.Cancel(context.Background(), s2.ID); err != nil && !errors.Is(err, ErrNoTurn) {
		t.Fatal(err)
	}
	_ = e.wait(sub2, 5*time.Second)
}

func TestResourceGuardResumeStaggerFIFO(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	guard := newFakeResourceGuard("local")
	guard.set(true, "host CPU at 96%")
	e.m.SetResourceGuard(guard)
	e.m.SetResourceTimings(time.Second, 80*time.Millisecond)

	s2, err := e.m.Create(context.Background(), agentID, "u_1", "Second")
	if err != nil {
		t.Fatal(err)
	}

	if err := e.m.Prompt(context.Background(), e.sid, "u_1", "U", "first", nil); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 2*time.Second, "first paused", func() bool {
		return e.m.PauseState(e.sid) != nil
	})

	if err := e.m.Prompt(context.Background(), s2.ID, "u_1", "U", "second", nil); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 2*time.Second, "second paused", func() bool {
		return e.m.PauseState(s2.ID) != nil
	})

	guard.set(false, "")
	// Wait for the first turn to leave paused state; s2 must still be paused
	// immediately after s1 resumes due to the resume stagger.
	waitForCondition(t, 2*time.Second, "first unpaused", func() bool {
		return e.m.PauseState(e.sid) == nil
	})
	if e.m.PauseState(s2.ID) == nil {
		t.Fatal("expected second paused turn to wait for resume stagger after first resumed")
	}
	waitForCondition(t, 2*time.Second, "both turns finished", func() bool {
		return !e.m.Running(e.sid) && !e.m.Running(s2.ID)
	})
}
