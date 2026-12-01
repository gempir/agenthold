package api_test

import (
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
)

// A thread whose agent scheduled a wake-up reports when; the next turn clears it.
func TestSessionWakesAt(t *testing.T) {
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

	before := time.Now()
	e.turnText(alice, s.Id, "wakeup 600")
	got := get()
	if got.WakesAt == nil || got.WakesAt.Before(before.Add(590*time.Second)) || got.WakesAt.After(time.Now().Add(610*time.Second)) {
		t.Fatalf("wakesAt = %v, want about 10 minutes from now", got.WakesAt)
	}

	// Stopping the loop clears it; so does any later turn.
	e.turnText(alice, s.Id, "wakeup stop")
	if got := get(); got.WakesAt != nil {
		t.Fatalf("after stop: %v", got.WakesAt)
	}
	e.turnText(alice, s.Id, "wakeup 600")
	e.turnText(alice, s.Id, "hello")
	if got := get(); got.WakesAt != nil {
		t.Fatalf("after another turn: %v", got.WakesAt)
	}
}
