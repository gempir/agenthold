package session

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/store/db"
)

func decodeRetries(events []Event) []retryEvent {
	var out []retryEvent
	for _, ev := range events {
		if ev.Type != EventRetry {
			continue
		}
		var r retryEvent
		if json.Unmarshal(ev.Data, &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

func TestRetryRecoversOnTransientFailureWithIncrementalBackoff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.retryBackoffs = []time.Duration{25 * time.Millisecond, 60 * time.Millisecond, 120 * time.Millisecond}
	// Fail initial attempt + retry 1, then succeed on retry 2.
	e.script("start exit 3", "start exit 3")

	r := e.ok("hello")
	if r.text != "echo: hello" {
		t.Fatalf("text = %q, want echo: hello", r.text)
	}
	retries := decodeRetries(r.events)
	want := []struct {
		attempt   int
		status    string
		backoffMs int64
	}{
		{1, "waiting", 25},
		{1, "retrying", 0},
		{1, "failed", 0},
		{2, "waiting", 60},
		{2, "retrying", 0},
		{2, "succeeded", 0},
	}
	if len(retries) != len(want) {
		t.Fatalf("retries = %+v, want %d entries", retries, len(want))
	}
	for i, w := range want {
		got := retries[i]
		if got.Attempt != w.attempt || got.MaxAttempts != 3 || got.Status != w.status {
			t.Fatalf("retry[%d] = %+v, want attempt=%d max=3 status=%s", i, got, w.attempt, w.status)
		}
		if w.backoffMs > 0 && got.BackoffMs != w.backoffMs {
			t.Fatalf("retry[%d] backoffMs = %d, want %d", i, got.BackoffMs, w.backoffMs)
		}
	}
	if e.m.RetryState(e.sid) != nil {
		t.Fatal("RetryState should be nil after turn completes")
	}
}

func TestRetryExhaustsAfterThreeAttempts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.retryBackoffs = []time.Duration{15 * time.Millisecond, 35 * time.Millisecond, 70 * time.Millisecond}

	r := e.turn("exit 4")
	e.expectError(r, "exited with code 4", "failed after 3 automatic retries; send the message again to retry")

	retries := decodeRetries(r.events)
	var waitingBackoffs []int64
	var failedAttempts []int
	for _, rt := range retries {
		if rt.MaxAttempts != 3 {
			t.Fatalf("maxAttempts = %d, want 3", rt.MaxAttempts)
		}
		if rt.Status == "waiting" {
			waitingBackoffs = append(waitingBackoffs, rt.BackoffMs)
		}
		if rt.Status == "failed" {
			failedAttempts = append(failedAttempts, rt.Attempt)
		}
	}
	if len(waitingBackoffs) != 3 || waitingBackoffs[0] != 15 || waitingBackoffs[1] != 35 || waitingBackoffs[2] != 70 {
		t.Fatalf("waiting backoffs = %v, want [15 35 70]", waitingBackoffs)
	}
	if len(failedAttempts) != 3 || failedAttempts[0] != 1 || failedAttempts[1] != 2 || failedAttempts[2] != 3 {
		t.Fatalf("failed attempts = %v, want [1 2 3]", failedAttempts)
	}
}

func TestCancelDuringRetryBackoff(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.retryBackoffs = []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}
	e.script("start exit 3")

	sub := e.start("hello")
	deadline := time.Now().Add(5 * time.Second)
	var rs *RetryState
	for time.Now().Before(deadline) {
		rs = e.m.RetryState(e.sid)
		if rs != nil && rs.Status == "waiting" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if rs == nil || rs.Attempt != 1 || rs.MaxAttempts != 3 || rs.Status != "waiting" {
		t.Fatalf("expected active waiting retry state, got %+v", rs)
	}

	beganCancel := time.Now()
	if err := e.m.Cancel(context.Background(), e.sid); err != nil {
		t.Fatal(err)
	}
	r := e.wait(sub, 2*time.Second)
	if took := time.Since(beganCancel); took > time.Second {
		t.Fatalf("cancel waited for backoff (%s)", took)
	}
	if r.stop != "cancelled" || len(r.errs) != 0 {
		t.Fatalf("stop = %q errs = %q, want cancelled without error", r.stop, r.errs)
	}
	retries := decodeRetries(r.events)
	if len(retries) < 2 || retries[len(retries)-1].Status != "cancelled" {
		t.Fatalf("expected cancelled retry event, got %+v", retries)
	}
	if e.m.RetryState(e.sid) != nil {
		t.Fatal("RetryState should be nil after cancel")
	}
	e.ok("again")
}

func TestCrossRestartRetriesExhaustAfterThreeRestarts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := context.Background()
	wake := e.m.wake
	e.m.Close()

	// Seed an unfinished prompt in the DB.
	if err := e.m.log.append(ctx, e.sid, EventPrompt, "u_1", map[string]any{
		"text": "hang",
		"user": map[string]string{"id": "u_1", "name": "U"},
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate 3 restarts that each interrupt the turn during backoff/execution.
	for attempt := 1; attempt <= 3; attempt++ {
		m := NewManager(e.st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
		m.retryBackoffs = []time.Duration{5 * time.Second, 5 * time.Second, 5 * time.Second}
		m.SetWaker(wake)
		m.ResumeInterrupted()

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if rs := m.RetryState(e.sid); rs != nil && rs.Attempt == attempt {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if rs := m.RetryState(e.sid); rs == nil || rs.Attempt != attempt {
			m.Close()
			t.Fatalf("restart %d: RetryState = %+v, want attempt %d", attempt, rs, attempt)
		}
		m.Close()
	}

	// On the 4th restart, all 3 retries have been used: the turn must end in error.
	m4 := NewManager(e.st, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m4.SetWaker(wake)
	t.Cleanup(m4.Close)
	m4.ResumeInterrupted()
	m4.Wait()

	evs, sub, err := m4.Subscribe(ctx, e.sid, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	sub.Close()
	var sawExhaustedErr, sawTurnEnd bool
	for _, ev := range evs {
		if ev.Type == EventError && strings.Contains(string(ev.Data), "failed after 3 automatic retries") {
			sawExhaustedErr = true
		}
		if ev.Type == EventTurnEnd && strings.Contains(string(ev.Data), `"error"`) {
			sawTurnEnd = true
		}
	}
	if !sawExhaustedErr || !sawTurnEnd {
		t.Fatalf("expected exhausted error and turn_end after 3 restarts, got %+v", evs)
	}
	sess, err := e.st.GetAgentSession(ctx, e.sid)
	if err != nil || sess.Status != "idle" || !sess.LastTurnFailed {
		t.Fatalf("session after exhausted restarts: status=%q lastTurnFailed=%v err=%v", sess.Status, sess.LastTurnFailed, err)
	}

	// A 5th restart must not add any duplicate events.
	countBefore := len(evs)
	m5 := NewManager(e.st, wake, slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(m5.Close)
	e.m = m5
	evsAfter, subAfter, err := m5.Subscribe(ctx, e.sid, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	subAfter.Close()
	if len(evsAfter) != countBefore {
		t.Fatalf("5th restart added events: %d -> %d", countBefore, len(evsAfter))
	}
}

func TestNonRetryableErrorsEmitNoRetries(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	r := e.turn("error")
	e.expectError(r, "failed the prompt", "scripted failure at prompt")
	if retries := decodeRetries(r.events); len(retries) != 0 {
		t.Fatalf("prompt refusal should not retry, got %+v", retries)
	}
}

func TestAskResetsPartialAnswerOnRetry(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.retryBackoffs = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond}

	done := make(chan struct{})
	var ans string
	var askErr error
	go func() {
		defer close(done)
		ans, askErr = e.m.Ask(context.Background(), e.sid, "u_1", "U", "slow 5", PromptOpts{})
	}()
	e.waitPrompt(1)
	time.Sleep(250 * time.Millisecond) // let a chunk stream before disconnecting
	e.hub.Disconnect(agentID)

	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Ask did not complete after tunnel drop retry")
	}
	if askErr != nil {
		t.Fatalf("Ask failed after retry: %v", askErr)
	}
	if !strings.HasPrefix(ans, "chunk 1") || strings.Count(ans, "chunk 1") != 1 {
		t.Fatalf("expected clean retried answer without duplicated chunks, got %q", ans)
	}
}

func TestEmitRawUpdateClearsRetryState(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	conn := newHarnessConn(e.m, agentID, &harness.Adapter{ID: "claude-code"}, nil)
	conn.bind("cl_1", e.sid)

	turn := &turn{
		sessionID: e.sid,
		agentID:   agentID,
		retry: &RetryState{
			Attempt:     1,
			MaxAttempts: 3,
			Status:      "retrying",
			Reason:      serverRestartReason,
		},
		perms: map[string]chan acp.PermissionOptionId{},
	}
	e.m.mu.Lock()
	e.m.turns[e.sid] = turn
	e.m.mu.Unlock()
	t.Cleanup(func() {
		e.m.mu.Lock()
		delete(e.m.turns, e.sid)
		e.m.mu.Unlock()
	})

	// Updates arriving before prompting starts (e.g. session restore) must not clear retry.
	conn.emitRawUpdate("cl_1", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"replay"}}`))
	if rs := e.m.RetryState(e.sid); rs == nil || rs.Status != "retrying" {
		t.Fatalf("RetryState cleared before prompting: %+v", rs)
	}

	e.m.mu.Lock()
	turn.prompting = true
	e.m.mu.Unlock()

	// Metadata-only usage_update must not clear retry either.
	conn.emitRawUpdate("cl_1", json.RawMessage(`{"sessionUpdate":"usage_update","used":100,"size":200000}`))
	if rs := e.m.RetryState(e.sid); rs == nil || rs.Status != "retrying" {
		t.Fatalf("RetryState cleared by usage_update: %+v", rs)
	}

	// Real work from a native driver (Claude / Codex) clears retry immediately
	// and logs retry succeeded before the update itself.
	conn.emitRawUpdate("cl_1", json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Picking up where I left off"}}`))
	if rs := e.m.RetryState(e.sid); rs != nil {
		t.Fatalf("RetryState = %+v, want nil after native work update", rs)
	}
	e.m.mu.Lock()
	rec := turn.recovered
	e.m.mu.Unlock()
	if rec != 1 {
		t.Fatalf("recovered = %d, want 1", rec)
	}

	rows, err := e.st.ListSessionEvents(context.Background(), db.ListSessionEventsParams{SessionID: e.sid, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	retryIdx, msgIdx := -1, -1
	for i, r := range rows {
		if r.Type == EventRetry && strings.Contains(r.Data, `"status":"succeeded"`) {
			retryIdx = i
		}
		if r.Type == EventUpdate && strings.Contains(r.Data, `Picking up where I left off`) {
			msgIdx = i
		}
	}
	if retryIdx < 0 || msgIdx < 0 || retryIdx > msgIdx {
		t.Fatalf("expected retry succeeded event before agent message update; retryIdx=%d msgIdx=%d rows=%+v", retryIdx, msgIdx, rows)
	}
}

func TestRequestPermissionClearsRetryState(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	conn := newHarnessConn(e.m, agentID, &harness.Adapter{ID: "claude-code"}, nil)
	conn.bind("cl_perm", e.sid)

	turn := &turn{
		sessionID:      e.sid,
		agentID:        agentID,
		permissionMode: PermissionFullAccess,
		prompting:      true,
		retry: &RetryState{
			Attempt:     1,
			MaxAttempts: 3,
			Status:      "retrying",
			Reason:      serverRestartReason,
		},
		perms: map[string]chan acp.PermissionOptionId{},
	}
	e.m.mu.Lock()
	e.m.turns[e.sid] = turn
	e.m.mu.Unlock()
	t.Cleanup(func() {
		e.m.mu.Lock()
		delete(e.m.turns, e.sid)
		e.m.mu.Unlock()
	})

	_, err := conn.RequestPermission(context.Background(), acp.RequestPermissionRequest{
		SessionId: acp.SessionId("cl_perm"),
		ToolCall:  acp.ToolCallUpdate{ToolCallId: "tc_1"},
		Options: []acp.PermissionOption{
			{OptionId: "allow", Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rs := e.m.RetryState(e.sid); rs != nil {
		t.Fatalf("RetryState = %+v, want nil after permission request", rs)
	}
}

func TestCancelAfterRetryRecoveryKeepsSucceededStatus(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.m.retryBackoffs = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond}
	e.script("start exit 3")

	sub := e.start("slow 10")
	// Wait for the retried attempt to produce output and clear RetryState while still running.
	deadline := time.Now().Add(5 * time.Second)
	recovered := false
	for time.Now().Before(deadline) {
		evs, s2, err := e.m.Subscribe(context.Background(), e.sid, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		s2.Close()
		for _, rt := range decodeRetries(evs) {
			if rt.Attempt == 1 && rt.Status == "succeeded" {
				recovered = true
				break
			}
		}
		if recovered && e.m.RetryState(e.sid) == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !recovered || e.m.RetryState(e.sid) != nil {
		t.Fatalf("expected retry 1 to recover before turn ends (recovered=%v retryState=%+v)", recovered, e.m.RetryState(e.sid))
	}

	if err := e.m.Cancel(context.Background(), e.sid); err != nil {
		t.Fatal(err)
	}
	r := e.wait(sub, 5*time.Second)
	if r.stop != "cancelled" {
		t.Fatalf("stop = %q, want cancelled", r.stop)
	}
	retries := decodeRetries(r.events)
	if len(retries) == 0 || retries[len(retries)-1].Status != "succeeded" {
		t.Fatalf("cancelling after recovery should keep attempt 1 succeeded, got %+v", retries)
	}
}
