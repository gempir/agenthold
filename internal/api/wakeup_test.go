package api_test

import (
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
)

// An agent schedules a wake-up with the platform's schedule_wakeup tool; the
// server keeps it and prompts the thread when it is due, also when the agent
// fell asleep meanwhile.
func TestScheduledWakeupRunsOnTheServer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.fakeAgent(alice, "")
	var s gen.Session
	expect(t, "session", alice.do("POST", "/agents/"+ag.Id+"/sessions", map[string]any{}, &s), 201)
	get := func() gen.Session {
		var out gen.Session
		expect(t, "get", alice.do("GET", "/sessions/"+s.Id, nil, &out), 200)
		return out
	}
	if got := get(); got.WakesAt != nil {
		t.Fatalf("fresh session wakes at %v", got.WakesAt)
	}

	if out, _ := e.turnText(alice, s.Id, "wakeup 30 too soon"); !strings.Contains(out, "between 60") {
		t.Fatalf("too short a delay: %q", out)
	}
	out, _ := e.turnText(alice, s.Id, "wakeup 600 check the CI run")
	if !strings.Contains(out, "Scheduled") {
		t.Fatalf("schedule: %q", out)
	}
	e.sessions.Wait()
	got := get()
	if want := e.clock.Now().Add(10 * time.Minute); got.WakesAt == nil || got.WakesAt.Sub(want).Abs() > 2*time.Second {
		t.Fatalf("wakesAt = %v, want %v", got.WakesAt, want)
	}

	// Not due yet: nothing happens.
	e.clock.Advance(5 * time.Minute)
	e.scheduler.Tick(t.Context())
	if got := get(); got.WakesAt == nil || got.Running {
		t.Fatalf("fired early: %+v", got)
	}

	// The agent falls asleep; the server still wakes it with the prompt.
	expect(t, "stop", alice.do("POST", "/agents/"+ag.Id+"/stop", nil, nil), 202)
	e.sandboxes.Wait()
	if st := alice.agent(ag.Id).State; st != gen.SandboxStateSleeping {
		t.Fatalf("agent is %s, want sleeping", st)
	}
	st := e.stream(alice, s.Id, e.lastSeq(alice, s.Id))
	e.clock.Advance(6 * time.Minute)
	e.scheduler.Tick(t.Context())
	evs := st.until(isType("turn_end"))
	if txt := text(evs); !strings.Contains(txt, "check the CI run") {
		t.Fatalf("wake-up turn: %q", txt)
	}
	e.sessions.Wait()
	if got := get(); got.WakesAt != nil {
		t.Fatalf("wake-up still pending after it ran: %v", got.WakesAt)
	}
	// It ran once.
	e.clock.Advance(time.Hour)
	e.scheduler.Tick(t.Context())
	if get().Running {
		t.Fatal("wake-up ran twice")
	}

	// stop cancels; so does a new message in the thread.
	e.turnText(alice, s.Id, "wakeup 600 again")
	e.turnText(alice, s.Id, "wakeup stop")
	if got := get(); got.WakesAt != nil {
		t.Fatalf("after stop: %v", got.WakesAt)
	}
	e.turnText(alice, s.Id, "wakeup 600 again")
	e.turnText(alice, s.Id, "hello")
	if got := get(); got.WakesAt != nil {
		t.Fatalf("after another message: %v", got.WakesAt)
	}
}
