package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/store/db"
)

// Default automatic retry policy for turns interrupted by server restarts or
// other external/transient failures: 3 retries total with incremental backoff.
const defaultMaxTurnRetries = 3

var (
	defaultRetryBackoffs = []time.Duration{
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
	}
	// defaultInterruptedMaxAge bounds how old an unfinished turn left by a
	// previous server process may be and still be resumed automatically.
	defaultInterruptedMaxAge = time.Hour
)

const serverRestartReason = "The server restarted during this turn"

// RetryState describes an automatic retry currently in progress on a session.
type RetryState struct {
	Attempt     int
	MaxAttempts int
	Status      string // "waiting" | "retrying"
	Reason      string
	RetryAt     time.Time
}

type retryEvent struct {
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"maxAttempts"`
	Status      string `json:"status"` // "waiting" | "retrying" | "succeeded" | "failed" | "cancelled"
	Reason      string `json:"reason,omitempty"`
	BackoffMs   int64  `json:"backoffMs,omitempty"`
	RetryAt     string `json:"retryAt,omitempty"`
}

// permanentError wraps errors that should fail immediately without automatic retries.
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// Permanent marks an error of the Waker that a retry cannot or must not change.
func Permanent(err error) error { return &permanentError{err} }

func (m *Manager) maxRetriesCount() int {
	if m.maxRetries < 0 {
		return 0
	}
	if m.maxRetries > 0 {
		return m.maxRetries
	}
	return defaultMaxTurnRetries
}

func (m *Manager) retryBackoff(attempt int) time.Duration {
	schedule := m.retryBackoffs
	if len(schedule) == 0 {
		schedule = defaultRetryBackoffs
	}
	idx := attempt - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(schedule) {
		idx = len(schedule) - 1
	}
	return schedule[idx]
}

func (m *Manager) interruptedMaxAgeDur() time.Duration {
	if m.interruptedMaxAge > 0 {
		return m.interruptedMaxAge
	}
	return defaultInterruptedMaxAge
}

// SetRetryBackoffs overrides the automatic turn retry backoff schedule (used by tests).
func (m *Manager) SetRetryBackoffs(d []time.Duration) {
	m.retryBackoffs = d
}

// RetryState returns the active retry state of sessionID, or nil if the session
// is not currently retrying.
func (m *Manager) RetryState(sessionID string) *RetryState {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.turns[sessionID]
	if t == nil || t.retry == nil {
		return nil
	}
	cp := *t.retry
	return &cp
}

func (m *Manager) setTurnRetry(t *turn, st *RetryState) {
	m.mu.Lock()
	t.retry = st
	m.mu.Unlock()
}

// isTurnWorkUpdate reports whether an ACP update represents real harness work
// in the current turn (as opposed to metadata like usage_update or user replay).
func isTurnWorkUpdate(u acp.SessionUpdate) bool {
	return u.AgentMessageChunk != nil ||
		u.AgentThoughtChunk != nil ||
		u.ToolCall != nil ||
		u.ToolCallUpdate != nil ||
		u.Plan != nil
}

// isRawTurnWorkUpdate reports whether a normalized native-driver SessionUpdate
// represents real harness work in the current turn.
func isRawTurnWorkUpdate(kind string) bool {
	switch kind {
	case "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan", "context_compaction":
		return true
	default:
		return false
	}
}

// noteRetryRecovered ends the visible retry of sessionID's turn as soon as the
// harness produces real work again: the turn is running normally, so the retry
// succeeded. The turn itself may go on for a long time.
func (m *Manager) noteRetryRecovered(ctx context.Context, sessionID string) {
	m.mu.Lock()
	t := m.turns[sessionID]
	if t == nil || !t.prompting || t.retry == nil || t.retry.Status != "retrying" {
		m.mu.Unlock()
		return
	}
	st := *t.retry
	t.retry = nil
	t.recovered = st.Attempt
	m.mu.Unlock()
	m.emitRetry(context.WithoutCancel(ctx), sessionID, retryEvent{
		Attempt:     st.Attempt,
		MaxAttempts: st.MaxAttempts,
		Status:      "succeeded",
	})
}

func (m *Manager) emitRetry(ctx context.Context, sessionID string, ev retryEvent) {
	if err := m.log.append(ctx, sessionID, EventRetry, "", ev); err != nil {
		m.lg.Warn("append retry event", "session", sessionID, "attempt", ev.Attempt, "status", ev.Status, "err", err)
	}
}

func (m *Manager) isRetryable(ctx context.Context, agentID string, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, errShuttingDown) ||
		errors.Is(err, errLoginNeeded) ||
		errors.Is(err, sql.ErrNoRows) {
		return false
	}
	var pe *permanentError
	if errors.As(err, &pe) {
		return false
	}
	var he *harnessError
	if errors.As(err, &he) {
		return false
	}
	var se *stoppedError
	if errors.As(err, &se) {
		return se.retryable
	}
	// Do not retry waking a sandbox that is being destroyed.
	if sb, serr := m.store.GetSandbox(ctx, agentID); serr == nil && sb.State == "destroying" {
		return false
	}
	return true
}

// retryReason returns a concise single-paragraph reason suitable for the retry
// UI card, omitting any multi-line stderr tail.
func retryReason(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if head, _, ok := strings.Cut(msg, "\n\n"); ok {
		msg = head
	}
	return strings.TrimSpace(msg)
}

// formatExhaustedError appends a clear note that automatic retries were
// exhausted while keeping any stderr tail after the blank line intact.
func formatExhaustedError(err error, retries int) string {
	if err == nil {
		return ""
	}
	return formatExhaustedMessage(err.Error(), retries)
}

func formatExhaustedMessage(msg string, retries int) string {
	if retries <= 0 {
		return msg
	}
	unit := "retries"
	if retries == 1 {
		unit = "retry"
	}
	suffix := fmt.Sprintf(" (failed after %d automatic %s; send the message again to retry)", retries, unit)
	if head, tail, ok := strings.Cut(msg, "\n\n"); ok {
		return strings.TrimSpace(head) + suffix + "\n\n" + tail
	}
	return strings.TrimSpace(msg) + suffix
}

func (m *Manager) waitBackoff(t *turn, d time.Duration) bool {
	m.mu.Lock()
	setup := t.setup
	m.mu.Unlock()
	if d <= 0 {
		select {
		case <-setup.Done():
			return false
		case <-m.ctx.Done():
			return false
		default:
			return true
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-setup.Done():
		return false
	case <-m.ctx.Done():
		return false
	}
}

type unfinishedTurnInfo struct {
	promptSeq        int64
	lastEventAt      time.Time
	userID           string
	userName         string
	text             string
	images           []PromptImage
	origin           map[string]string
	depth            int
	priorRetries     int
	openRetryAttempt int
}

func (m *Manager) inspectUnfinishedTurn(ctx context.Context, sessionID string) (unfinishedTurnInfo, bool) {
	var all []db.AgentSessionEvent
	var after int64
	for {
		rows, err := m.store.ListSessionEvents(ctx, db.ListSessionEventsParams{
			SessionID: sessionID,
			Seq:       after,
			Limit:     1000,
		})
		if err != nil {
			m.lg.Warn("inspect unfinished turn", "session", sessionID, "err", err)
			return unfinishedTurnInfo{}, false
		}
		all = append(all, rows...)
		if len(rows) < 1000 {
			break
		}
		after = rows[len(rows)-1].Seq
	}
	promptIdx := -1
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Type == EventPrompt {
			promptIdx = i
			break
		}
	}
	if promptIdx < 0 {
		return unfinishedTurnInfo{}, false
	}
	pr := all[promptIdx]
	var pd struct {
		Text string `json:"text"`
		User struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"user"`
		Images []PromptImage     `json:"images"`
		Origin map[string]string `json:"origin"`
		Depth  int               `json:"depth"`
	}
	if err := json.Unmarshal([]byte(pr.Data), &pd); err != nil {
		m.lg.Warn("decode unfinished prompt", "session", sessionID, "seq", pr.Seq, "err", err)
		return unfinishedTurnInfo{}, false
	}
	info := unfinishedTurnInfo{
		promptSeq:   pr.Seq,
		lastEventAt: time.UnixMilli(pr.At).UTC(),
		userID:      pr.UserID,
		userName:    pd.User.Name,
		text:        pd.Text,
		images:      pd.Images,
		origin:      pd.Origin,
		depth:       pd.Depth,
	}
	if info.userID == "" {
		info.userID = pd.User.ID
	}
	for _, ev := range all[promptIdx+1:] {
		at := time.UnixMilli(ev.At).UTC()
		if at.After(info.lastEventAt) {
			info.lastEventAt = at
		}
		if ev.Type == EventTurnEnd {
			// Already ended after this prompt.
			return unfinishedTurnInfo{}, false
		}
		if ev.Type != EventRetry {
			continue
		}
		var rd retryEvent
		if json.Unmarshal([]byte(ev.Data), &rd) != nil {
			continue
		}
		if rd.Attempt > info.priorRetries {
			info.priorRetries = rd.Attempt
		}
		switch rd.Status {
		case "waiting", "retrying":
			info.openRetryAttempt = rd.Attempt
		case "succeeded", "failed", "cancelled":
			if info.openRetryAttempt == rd.Attempt {
				info.openRetryAttempt = 0
			}
		}
	}
	return info, true
}

// ResumeInterrupted finds turns that were cut off when a previous server
// process shut down or crashed, and automatically retries them with incremental
// backoff (up to 3 retries total per turn). Safe to call more than once; it
// runs only once after a waker is available.
func (m *Manager) ResumeInterrupted() {
	m.mu.Lock()
	if m.closing || m.resumed || m.wake == nil {
		m.mu.Unlock()
		return
	}
	m.resumed = true
	m.mu.Unlock()

	ctx := m.ctx
	ids, err := m.store.ListUnfinishedSessions(ctx)
	if err != nil {
		m.lg.Warn("list interrupted turns", "err", err)
	}
	if err := m.store.ResetRunningSessions(ctx); err != nil {
		m.lg.Warn("reset running sessions", "err", err)
	}
	maxRetries := m.maxRetriesCount()
	maxAge := m.interruptedMaxAgeDur()

	for _, sid := range ids {
		sess, err := m.store.GetAgentSession(ctx, sid)
		if errors.Is(err, sql.ErrNoRows) {
			continue // deleted, its events are still being removed
		}
		if err != nil {
			m.lg.Warn("load interrupted session", "session", sid, "err", err)
			continue
		}
		info, ok := m.inspectUnfinishedTurn(ctx, sid)
		if !ok {
			continue
		}
		_, agErr := m.store.GetAgent(ctx, sess.AgentID)
		stale := maxAge > 0 && time.Since(info.lastEventAt) > maxAge
		if agErr != nil || stale || info.priorRetries >= maxRetries {
			if info.openRetryAttempt > 0 {
				m.emitRetry(ctx, sid, retryEvent{
					Attempt:     info.openRetryAttempt,
					MaxAttempts: maxRetries,
					Status:      "failed",
					Reason:      serverRestartReason,
				})
			}
			errMsg := serverRestartReason + ", which stopped it. Send the message again to retry."
			if info.priorRetries >= maxRetries && maxRetries > 0 {
				errMsg = formatExhaustedMessage(serverRestartReason, maxRetries)
			}
			if err := m.log.append(ctx, sid, EventError, "", map[string]string{"message": errMsg}); err != nil {
				m.lg.Warn("end interrupted turn", "session", sid, "err", err)
				continue
			}
			_ = m.store.SetSessionTurnFailed(ctx, db.SetSessionTurnFailedParams{LastTurnFailed: true, ID: sid})
			_ = m.log.append(ctx, sid, EventTurnEnd, "", map[string]any{"stopReason": "error"})
			continue
		}

		if info.openRetryAttempt > 0 {
			m.emitRetry(ctx, sid, retryEvent{
				Attempt:     info.openRetryAttempt,
				MaxAttempts: maxRetries,
				Status:      "failed",
				Reason:      serverRestartReason,
			})
		}

		m.mu.Lock()
		if m.closing {
			m.mu.Unlock()
			return
		}
		if _, busy := m.turns[sid]; busy {
			m.mu.Unlock()
			continue
		}
		setup, stopSetup := context.WithCancel(m.ctx)
		prompt, stopPrompt := context.WithCancelCause(m.ctx)
		t := &turn{
			sessionID: sid, agentID: sess.AgentID, userID: info.userID, depth: info.depth,
			permissionMode: NormalizePermissionMode(sess.PermissionMode),
			setup:          setup, stopSetup: stopSetup, prompt: prompt, stopPrompt: stopPrompt,
			perms:     map[string]chan acp.PermissionOptionId{},
			startedAt: time.Now(),
		}
		m.turns[sid] = t
		m.notifyTurnAddedLocked()
		m.wg.Add(1)
		m.mu.Unlock()

		m.touch(sess.AgentID)
		if err := m.store.SetSessionStatus(ctx, db.SetSessionStatusParams{Status: "running", UpdatedAt: time.Now().Unix(), ID: sid}); err != nil {
			m.lg.Warn("mark resumed session running", "session", sid, "err", err)
		}
		spec := turnSpec{
			sess:         sess,
			userID:       info.userID,
			userName:     info.userName,
			text:         info.text,
			images:       info.images,
			promptSeq:    info.promptSeq,
			opts:         PromptOpts{Depth: info.depth, Origin: info.origin, Images: info.images},
			priorRetries: info.priorRetries,
			resumeReason: serverRestartReason,
		}
		m.lg.Info("resuming interrupted turn after server restart", "session", sid, "agent", sess.AgentID, "attempt", info.priorRetries+1, "maxAttempts", maxRetries)
		go m.executeTurn(context.Background(), t, spec)
	}
}

type turnSpec struct {
	sess         db.AgentSession
	userID       string
	userName     string
	text         string
	images       []PromptImage
	promptSeq    int64
	opts         PromptOpts
	status       func(string)
	priorRetries int
	resumeReason string
}
