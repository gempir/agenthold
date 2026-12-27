package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/store/db"
)

type turn struct {
	sessionID string
	agentID   string
	userID    string
	depth     int
	// setup is the context of everything before the prompt is sent (waking,
	// starting the harness, activating the session); Cancel ends it.
	setup     context.Context
	stopSetup context.CancelFunc
	// prompt is the context of session/prompt. It ends only when the turn is
	// given up without the harness (its cause says why).
	prompt     context.Context
	stopPrompt context.CancelCauseFunc

	// Guarded by Manager.mu.
	conn           *harnessConn
	acpID          string
	permissionMode string
	prompting      bool // session/prompt was sent
	cancelled      bool
	steering       bool // cancelled to immediately run a steered queued message
	finished       bool // run returned; nothing may act on the turn anymore
	// touchedPath is the last file a tool call of the turn reported, or the
	// last directory a shell command of it ran in (touchedDir).
	touchedPath      string
	touchedDir       bool
	cancelGeneration uint64
	killTimer        *time.Timer                            // armed by Cancel or preemptTurn
	perms            map[string]chan acp.PermissionOptionId // pending permission requests
	retry            *RetryState                            // active automatic retry, if any
	recovered        int                                    // retry attempt already reported as succeeded
	startedAt        time.Time                              // when the turn began executing (for LIFO preemption)
	paused           *PauseState                            // active resource-pressure pause, if any
	pauseNodeID      string                                 // normalized node id for FIFO pause ordering
	pauseSeq         uint64                                 // monotonic FIFO sequence among paused turns
	pausedByMgr      bool                                   // cancelled by resource guard to pause & resume later
	pauseReason      string                                 // reason for the in-flight preemptive pause
}

// PromptOpts are optional settings of a turn.
type PromptOpts struct {
	// Continue receives the completed turn's prompt sequence before queued messages run.
	Continue func(context.Context, int64) error

	// Depth counts how many agents are between a human (or trigger) and this
	// turn: 0 for people, n+1 for a turn another agent's depth-n turn started.
	Depth int
	// Origin describes the agent that started the turn, shown in the log.
	Origin map[string]string
	// Images are attached to the prompt (validated by the caller).
	Images []PromptImage
}

// Prompt starts a turn. It returns once the turn has started; the turn
// itself runs in the background and streams into the event log.
func (m *Manager) Prompt(ctx context.Context, sessionID, userID, userName, text string, status func(string)) error {
	return m.PromptWith(ctx, sessionID, userID, userName, text, status, PromptOpts{})
}

// PromptWith is Prompt with options.
//
// Every turn ends with exactly one turn_end event (stopReason "error" after
// an error event, "cancelled" after Cancel), and the session is idle again
// before turn_end is visible.
func (m *Manager) PromptWith(ctx context.Context, sessionID, userID, userName, text string, status func(string), opts PromptOpts) error {
	sess, err := m.store.GetAgentSession(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if sess.ParentKind == db.ClaudeSubagent {
		return ErrReadOnly
	}
	if c, _ := m.selfTurnConn(sessionID); c != nil {
		return ErrBusy
	}
	m.mu.Lock()
	for m.publishing[sessionID] != nil {
		done := m.publishing[sessionID]
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
		m.mu.Lock()
	}
	if _, busy := m.turns[sessionID]; busy {
		m.mu.Unlock()
		return ErrBusy
	}
	if m.closing {
		m.mu.Unlock()
		return errShuttingDown
	}
	setup, stopSetup := context.WithCancel(m.ctx)
	prompt, stopPrompt := context.WithCancelCause(m.ctx)
	t := &turn{
		sessionID: sessionID, agentID: sess.AgentID, userID: userID, depth: opts.Depth,
		permissionMode: NormalizePermissionMode(sess.PermissionMode),
		setup:          setup, stopSetup: stopSetup, prompt: prompt, stopPrompt: stopPrompt,
		perms:     map[string]chan acp.PermissionOptionId{},
		startedAt: time.Now(),
	}
	m.turns[sessionID] = t
	m.notifyTurnAddedLocked()
	m.wg.Add(1) // under m.mu with !closing: never after Close's Wait started
	m.mu.Unlock()
	m.touch(sess.AgentID)
	// The log and the session row outlive the request and the turn's
	// contexts: whatever happens, the turn's end is recorded.
	lctx := context.WithoutCancel(ctx)

	promptData := map[string]any{"text": text, "user": map[string]string{"id": userID, "name": userName}}
	if len(opts.Images) > 0 {
		promptData["images"] = opts.Images
	}
	if opts.Origin != nil {
		promptData["origin"] = opts.Origin
		promptData["depth"] = opts.Depth
	}
	promptSeq, err := m.log.appendSeq(lctx, sessionID, EventPrompt, userID, promptData)
	if err != nil {
		m.releaseTurn(t)
		m.wg.Done()
		return err
	}
	// A new turn is activity: it unsettles a settled session.
	if err := m.store.MarkSessionRunning(lctx, db.MarkSessionRunningParams{UpdatedAt: time.Now().Unix(), ID: sessionID}); err != nil {
		_ = m.log.append(lctx, sessionID, EventError, "", map[string]string{"message": "Could not start the turn: " + err.Error()})
		m.publishTurnEnd(lctx, t, map[string]any{"stopReason": "error"})
		m.notifySession(lctx, sessionID, "Turn failed", false)
		m.wg.Done()
		return err
	}
	if sess.SettledAt.Valid {
		m.recordUnsettledByActivity(lctx, sess, userID, opts)
	}
	if IsPlaceholderTitle(sess.Title) {
		if err := m.store.RenameAgentSessionTitle(lctx, sessionID, TitleFrom(text)); err != nil {
			m.lg.Warn("title session", "session", sessionID, "err", err)
		}
	}

	spec := turnSpec{
		sess:      sess,
		userID:    userID,
		userName:  userName,
		text:      text,
		images:    opts.Images,
		promptSeq: promptSeq,
		opts:      opts,
		status:    status,
	}
	go m.executeTurn(lctx, t, spec)
	return nil
}

// Observers must see an idle session at turn_end, but a new prompt must
// never reach the log before that event.
func (m *Manager) publishTurnEnd(ctx context.Context, t *turn, end any) {
	done := make(chan struct{})
	m.mu.Lock()
	if m.publishing == nil {
		m.publishing = make(map[string]chan struct{})
	}
	m.publishing[t.sessionID] = done
	m.mu.Unlock()
	m.releaseTurn(t)
	_ = m.log.append(ctx, t.sessionID, EventTurnEnd, "", end)
	m.mu.Lock()
	delete(m.publishing, t.sessionID)
	close(done)
	m.mu.Unlock()
}

func (m *Manager) releaseTurn(t *turn) {
	m.mu.Lock()
	stopSetup, stopPrompt := t.stopSetup, t.stopPrompt
	m.clearTurnPauseLocked(t)
	delete(m.turns, t.sessionID)
	var retire *harnessConn
	why := ""
	if c := t.conn; c != nil && c.stale && !m.inUse(c) {
		retire, why = c, c.staleWhy
	}
	m.mu.Unlock()
	if stopSetup != nil {
		stopSetup()
	}
	if stopPrompt != nil {
		stopPrompt(nil)
	}
	if retire != nil {
		retire.close(why)
	}
	m.touch(t.agentID)
}

func (m *Manager) leaveTurnOpenOnShutdown(t *turn) {
	m.mu.Lock()
	t.finished = true
	t.retry = nil
	m.clearTurnPauseLocked(t)
	if t.killTimer != nil {
		t.killTimer.Stop()
	}
	t.cancelPermissions()
	m.mu.Unlock()
	m.releaseTurn(t)
}

func (m *Manager) checkShutdownLeaveOpen(t *turn) bool {
	m.mu.Lock()
	cancelled := t.cancelled
	m.mu.Unlock()
	if !cancelled && m.shuttingDown() {
		m.leaveTurnOpenOnShutdown(t)
		return true
	}
	return false
}

// executeTurn runs a turn with up to 3 automatic retries and incremental
// backoff on server restarts or other external/transient failures.
func (m *Manager) executeTurn(lctx context.Context, t *turn, spec turnSpec) {
	defer m.wg.Done()
	sessionID := spec.sess.ID
	maxRetries := m.maxRetriesCount()
	attempt := spec.priorRetries
	var end map[string]any
	var err error

	if spec.resumeReason != "" {
		attempt++
		backoff := m.retryBackoff(attempt)
		retryAt := time.Now().Add(backoff).UTC()
		m.setTurnRetry(t, &RetryState{
			Attempt:     attempt,
			MaxAttempts: maxRetries,
			Status:      "waiting",
			Reason:      spec.resumeReason,
			RetryAt:     retryAt,
		})
		m.emitRetry(lctx, sessionID, retryEvent{
			Attempt:     attempt,
			MaxAttempts: maxRetries,
			Status:      "waiting",
			Reason:      spec.resumeReason,
			BackoffMs:   backoff.Milliseconds(),
			RetryAt:     retryAt.Format(time.RFC3339Nano),
		})
		if !m.waitBackoff(t, backoff) {
			if m.checkShutdownLeaveOpen(t) {
				return
			}
			m.emitRetry(lctx, sessionID, retryEvent{
				Attempt:     attempt,
				MaxAttempts: maxRetries,
				Status:      "cancelled",
				Reason:      spec.resumeReason,
			})
			m.finishTurn(lctx, t, nil, context.Canceled, 0, spec)
			return
		}
		m.setTurnRetry(t, &RetryState{
			Attempt:     attempt,
			MaxAttempts: maxRetries,
			Status:      "retrying",
			Reason:      spec.resumeReason,
		})
		m.emitRetry(lctx, sessionID, retryEvent{
			Attempt:     attempt,
			MaxAttempts: maxRetries,
			Status:      "retrying",
			Reason:      spec.resumeReason,
		})
	}

	retriesExhausted := 0
	for {
		if !m.waitForResources(lctx, t, spec.sess.AgentID) {
			if m.checkShutdownLeaveOpen(t) {
				return
			}
			err = context.Canceled
			break
		}
		end, err = m.run(t, spec.sess, spec.text, spec.images, spec.promptSeq, spec.status)

		m.mu.Lock()
		cancelled := t.cancelled
		recovered := t.recovered == attempt
		pausedByMgr := t.pausedByMgr
		pauseReason := t.pauseReason
		t.pausedByMgr = false
		t.pauseReason = ""
		if t.killTimer != nil {
			t.killTimer.Stop()
			t.killTimer = nil
		}
		m.mu.Unlock()

		// If the resource guard preempted this turn (and it didn't just finish
		// normally in the same instant), pause and wait for recovery without
		// consuming an automatic retry attempt.
		completedNormally := err == nil && end != nil && end["stopReason"] != acp.StopReasonCancelled && end["stopReason"] != string(acp.StopReasonCancelled)
		if pausedByMgr && !cancelled && !m.shuttingDown() && !completedNormally {
			setup, stopSetup := context.WithCancel(m.ctx)
			prompt, stopPrompt := context.WithCancelCause(m.ctx)
			m.mu.Lock()
			oldStopSetup, oldStopPrompt := t.stopSetup, t.stopPrompt
			t.setup, t.stopSetup = setup, stopSetup
			t.prompt, t.stopPrompt = prompt, stopPrompt
			t.conn = nil
			t.acpID = ""
			t.prompting = false
			t.cancelPermissions()
			t.retry = nil
			if t.cancelled {
				m.mu.Unlock()
				if oldStopSetup != nil {
					oldStopSetup()
				}
				if oldStopPrompt != nil {
					oldStopPrompt(nil)
				}
				stopSetup()
				stopPrompt(nil)
				err = context.Canceled
				break
			}
			m.mu.Unlock()
			if oldStopSetup != nil {
				oldStopSetup()
			}
			if oldStopPrompt != nil {
				oldStopPrompt(nil)
			}
			m.lg.Info("turn paused due to low host resources, waiting for recovery",
				"session", sessionID, "agent", spec.sess.AgentID, "reason", pauseReason)
			continue
		}

		if err == nil {
			if attempt > 0 && !recovered {
				m.emitRetry(lctx, sessionID, retryEvent{
					Attempt:     attempt,
					MaxAttempts: maxRetries,
					Status:      "succeeded",
				})
			}
			break
		}

		if cancelled {
			if attempt > 0 && !recovered {
				m.emitRetry(lctx, sessionID, retryEvent{
					Attempt:     attempt,
					MaxAttempts: maxRetries,
					Status:      "cancelled",
				})
			}
			break
		}
		if m.shuttingDown() {
			// Leave the turn open (no EventError / EventTurnEnd) so the
			// restarted server automatically retries it via ResumeInterrupted.
			m.leaveTurnOpenOnShutdown(t)
			return
		}

		reason := retryReason(err)
		if attempt > 0 {
			m.emitRetry(lctx, sessionID, retryEvent{
				Attempt:     attempt,
				MaxAttempts: maxRetries,
				Status:      "failed",
				Reason:      reason,
			})
		}
		if !m.isRetryable(lctx, spec.sess.AgentID, err) {
			break
		}
		// When the node is currently under resource pressure, hold at the
		// resource gate instead of burning an automatic retry attempt and
		// hammering the starved host again in 2 seconds.
		if m.resourcesLow(lctx, spec.sess.AgentID) {
			m.mu.Lock()
			t.conn = nil
			t.acpID = ""
			t.prompting = false
			t.cancelPermissions()
			t.retry = nil
			m.mu.Unlock()
			m.lg.Warn("turn interrupted while host resources are low, pausing before retry",
				"session", sessionID, "agent", spec.sess.AgentID, "err", err)
			continue
		}
		if attempt >= maxRetries {
			retriesExhausted = attempt
			break
		}

		attempt++
		backoff := m.retryBackoff(attempt)
		retryAt := time.Now().Add(backoff).UTC()
		m.mu.Lock()
		t.conn = nil
		t.acpID = ""
		t.prompting = false
		t.cancelPermissions()
		t.retry = &RetryState{
			Attempt:     attempt,
			MaxAttempts: maxRetries,
			Status:      "waiting",
			Reason:      reason,
			RetryAt:     retryAt,
		}
		m.mu.Unlock()

		m.lg.Warn("turn interrupted, scheduling automatic retry",
			"session", sessionID, "agent", spec.sess.AgentID,
			"attempt", attempt, "maxAttempts", maxRetries,
			"backoff", backoff.String(), "err", err)
		m.emitRetry(lctx, sessionID, retryEvent{
			Attempt:     attempt,
			MaxAttempts: maxRetries,
			Status:      "waiting",
			Reason:      reason,
			BackoffMs:   backoff.Milliseconds(),
			RetryAt:     retryAt.Format(time.RFC3339Nano),
		})
		if !m.waitBackoff(t, backoff) {
			if m.checkShutdownLeaveOpen(t) {
				return
			}
			m.emitRetry(lctx, sessionID, retryEvent{
				Attempt:     attempt,
				MaxAttempts: maxRetries,
				Status:      "cancelled",
				Reason:      reason,
			})
			err = context.Canceled
			break
		}
		m.setTurnRetry(t, &RetryState{
			Attempt:     attempt,
			MaxAttempts: maxRetries,
			Status:      "retrying",
			Reason:      reason,
		})
		m.emitRetry(lctx, sessionID, retryEvent{
			Attempt:     attempt,
			MaxAttempts: maxRetries,
			Status:      "retrying",
			Reason:      reason,
		})
	}
	m.finishTurn(lctx, t, end, err, retriesExhausted, spec)
}

func (m *Manager) finishTurn(lctx context.Context, t *turn, end map[string]any, err error, retriesExhausted int, spec turnSpec) {
	sess := spec.sess
	sessionID := sess.ID
	m.mu.Lock()
	t.finished = true
	t.retry = nil
	m.clearTurnPauseLocked(t)
	if t.killTimer != nil {
		t.killTimer.Stop()
	}
	t.cancelPermissions()
	cancelled := t.cancelled
	steering := t.steering
	touched := touchedPlace{path: t.touchedPath, dir: t.touchedDir}
	m.mu.Unlock()
	if c := t.conn; c != nil && !c.closed() {
		m.refreshSessionGit(lctx, c, sess, touched)
	}
	switch {
	case err != nil && cancelled:
		// What failed after a cancel is the cancel taking effect, unless
		// the harness had to be given up for it.
		var se *stoppedError
		if errors.As(err, &se) {
			_ = m.log.append(lctx, sessionID, EventNotice, "", map[string]string{"message": err.Error()})
		}
		end = map[string]any{"stopReason": string(acp.StopReasonCancelled)}
	case err != nil:
		m.lg.Warn("turn failed", "session", sessionID, "err", err)
		// Turn errors auto-wake a snoozed thread so the user sees the failure.
		_, _ = m.store.UnsnoozeSession(lctx, sessionID)
		errMsg := err.Error()
		if retriesExhausted > 0 {
			errMsg = formatExhaustedError(err, retriesExhausted)
		}
		_ = m.log.append(lctx, sessionID, EventError, "", map[string]string{"message": errMsg})
		end = map[string]any{"stopReason": "error"}
	}
	// The turn is over for new prompts before anyone can see turn_end:
	// a client that reacts to turn_end by prompting again must not get a
	// "turn already running" conflict.
	if err := m.store.SetSessionStatus(lctx, db.SetSessionStatusParams{Status: "idle", UpdatedAt: time.Now().Unix(), ID: sessionID}); err != nil {
		m.lg.Warn("session status", "session", sessionID, "err", err)
	}
	if failed := err != nil && !cancelled; failed {
		if err := m.store.SetSessionTurnFailed(lctx, db.SetSessionTurnFailedParams{LastTurnFailed: true, ID: sessionID}); err != nil {
			m.lg.Warn("session turn failed flag", "session", sessionID, "err", err)
		}
	}
	m.publishTurnEnd(lctx, t, end)
	if !cancelled {
		title := "Turn completed"
		if err != nil {
			title = "Turn failed"
		}
		m.notifySession(lctx, sessionID, title, err == nil)
	}
	if err == nil && t.conn != nil {
		m.probeLater(t.conn)
	}
	if next := spec.opts.Continue; next != nil && err == nil && !cancelled && end["stopReason"] == acp.StopReasonEndTurn {
		if startErr := next(lctx, spec.promptSeq); startErr == nil {
			return
		} else {
			_ = m.log.append(lctx, sessionID, EventNotice, "", map[string]string{"message": "Workflow stopped before the next step: " + startErr.Error()})
		}
	}
	// Auto-drain the persistent follow-up queue after normal completion, or
	// immediately after a steer-initiated interruption. A manual Stop/cancel
	// (cancelled && !steering) pauses the queue until the user sends or resumes.
	if (err == nil && !cancelled) || (cancelled && steering) {
		m.drainQueue(lctx, sessionID)
	}
}

// run executes one turn and returns the data for its turn_end event.
func (m *Manager) run(t *turn, sess db.AgentSession, text string, images []PromptImage, promptSeq int64, status func(string)) (map[string]any, error) {
	ctx := t.setup
	notice := func(msg string) {
		_ = m.log.append(context.WithoutCancel(ctx), sess.ID, EventNotice, "", map[string]string{"message": msg})
		if status != nil {
			status(msg)
		}
	}
	conn, err := m.connectionFor(context.WithValue(ctx, turnKey{}, true), sess.AgentID, sess.Harness, notice)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	t.conn = conn
	m.mu.Unlock()
	acpID, inlineCtx, handoffToSeq, err := m.activate(ctx, t, conn, sess, text, promptSeq, notice)
	if err != nil {
		return nil, err
	}
	conn.bind(acpID, sess.ID)
	if err := m.applyChoice(ctx, conn, sess.ID, acpID, notice); err != nil {
		return nil, err
	}

	// Load the current guide for every regular turn, including active and
	// restored sessions. Native slash commands need their original text.
	slash := IsSlashCommand(text)
	if !slash {
		agent, err := m.store.GetAgent(ctx, sess.AgentID)
		if err != nil {
			return nil, err
		}
		if agent.Instructions != "" {
			block := "Current agent AGENTS.md (owner-configured instructions for all threads):\n\n" + agent.Instructions
			if inlineCtx != "" {
				block += "\n\n" + inlineCtx
			}
			inlineCtx = block
		}
	}
	promptText := WithInlineContext(inlineCtx, text)
	if NormalizePermissionMode(sess.PermissionMode) == PermissionPlan && !slash && conn.adapter.EffectiveProtocol() != harness.ProtocolClaude {
		promptText = planModeInstruction + promptText
	}

	m.mu.Lock()
	if t.cancelled {
		m.mu.Unlock()
		return nil, context.Canceled
	}
	t.acpID, t.prompting = acpID, true
	m.mu.Unlock()
	m.lg.Info("harness: prompt sent", "agent", sess.AgentID, "session", sess.ID)
	conn.promptAt.Store(time.Now().UnixNano())

	// Not the setup context: a cancel is session/cancel, answered by the
	// harness with stopReason "cancelled".
	res, err := conn.proto.Prompt(t.prompt, acpID, promptText, images)
	// Claude may bind the temporary ID to its durable session during Prompt.
	m.mu.Lock()
	acpID = t.acpID
	m.mu.Unlock()
	conn.used(acpID)
	if err == nil && handoffToSeq > 0 {
		_ = m.store.SetSessionHandoffSeq(context.WithoutCancel(ctx), db.SetSessionHandoffSeqParams{
			HandoffSeq: handoffToSeq,
			ID:         sess.ID,
		})
	}
	if err != nil {
		conn.drainUpdates()
		var se *stoppedError
		if cause := context.Cause(t.prompt); t.prompt.Err() != nil && errors.As(cause, &se) {
			conn.forget(acpID) // the harness may still be busy with it
			return nil, cause
		}
		if conn.ended() {
			return nil, conn.failure()
		}
		if m.shuttingDown() {
			return nil, errors.New("the server shut down during the turn")
		}
		if authRequired(err) {
			return nil, errLoginNeeded
		}
		return nil, &harnessError{msg: fmt.Sprintf("%s failed the prompt: %s", conn.name, refusal(err)), err: err}
	}
	if r, ok := conn.proto.(turnModelRefresher); ok && r.refreshModelsAfterTurn() && !conn.closed() {
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if rerr := m.refreshConnModels(rctx, conn, false); rerr != nil {
			m.lg.Debug("post-turn model refresh", "agent", sess.AgentID, "harness", conn.adapter.ID, "err", rerr)
		}
		rcancel()
	}
	return map[string]any{"stopReason": res.StopReason}, nil
}

// stepTimeout is a setup request the harness did not answer in time.
type stepTimeout struct{ msg string }

func (e *stepTimeout) Error() string { return e.msg }

// step runs one setup request of turn t (nil: no turn, e.g. a UI connect).
// The request may take as long as the harness keeps showing life, up to
// setupCap, and setupIdle without any. On a timeout the request is
// cancelled and a *stepTimeout returned; if the harness ended meanwhile, its
// failure is returned instead (exit status and protocol breaks always win).
func (m *Manager) step(ctx context.Context, conn *harnessConn, method string, fn func(context.Context) error) error {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- fn(sctx) }()
	if conn.ts != nil {
		go m.logSlowSetup(sctx, conn, method, slowSetupAfter, slowSetupEvery)
	}
	idleLimit, capLimit := m.setupIdleDur(), m.setupCapDur()
	timer := time.NewTimer(idleLimit)
	defer timer.Stop()
	for {
		select {
		case err := <-done:
			if err != nil && conn.ended() {
				return conn.failure()
			}
			if err != nil {
				m.lg.Info("harness: "+method+" failed", "agent", conn.agentID, "took", time.Since(start), "err", err)
			} else {
				m.lg.Info("harness: "+method+" answered", "agent", conn.agentID, "took", time.Since(start))
			}
			return err
		case <-timer.C:
			idle, total := conn.idleSince(start), time.Since(start)
			if idle < idleLimit && total < capLimit {
				timer.Reset(min(idleLimit-idle, capLimit-total))
				continue
			}
			cancel()
			<-done
			m.lg.Warn("harness: "+method+" timed out", "agent", conn.agentID, "took", total, "idle", idle)
			if conn.ended() {
				return conn.failure()
			}
			if idle >= idleLimit {
				return &stepTimeout{fmt.Sprintf("%s did not answer %s and showed no activity for %s", conn.name, method, idleLimit)}
			}
			return &stepTimeout{fmt.Sprintf("%s was still working on %s after %s, the limit", conn.name, method, capLimit)}
		}
	}
}

// giveUp handles a harness that did not answer turn t's request. If no
// other turn uses the connection it is stopped. Otherwise it keeps serving
// them and is restarted once none does; only t ends now.
func (m *Manager) giveUp(t *turn, conn *harnessConn, why string) error {
	m.mu.Lock()
	others := m.othersOn(conn, t)
	if others {
		conn.stale = true
		conn.staleWhy = conn.name + " stopped responding in a conversation and was restarted once the others were done"
	}
	m.mu.Unlock()
	if others {
		return &stoppedError{msg: why + "; this turn was stopped, and the harness restarts once the agent's other conversations are done", retryable: false}
	}
	conn.close(why + ", so it was stopped")
	return conn.failure()
}
