package session

import (
	"context"
	"errors"
	"fmt"
	"slices"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/store/db"
)

// activate makes sure the harness knows the session: new, loaded or resumed.
// When the agent switched harnesses or restore fails on a thread with prior
// history, it performs T3-style budgeted Context Handoff (natively via Codex
// `thread/inject_items` when supported, or inline with slash-command deferral).
func (m *Manager) activate(ctx context.Context, t *turn, conn *harnessConn, sess db.AgentSession, userText string, promptSeq int64, notice func(string)) (string, string, int64, error) {
	sess, err := m.store.GetAgentSession(ctx, sess.ID)
	if err != nil {
		return "", "", 0, err
	}
	if err := conn.waitClosed(ctx, sess.AcpSessionID); err != nil {
		return "", "", 0, err
	}

	harnessSwitched := sess.AcpSessionID != "" && sess.AcpHarness != "" && sess.AcpHarness != conn.adapter.ID
	if !harnessSwitched && sess.AcpSessionID != "" && conn.isActive(sess.AcpSessionID) {
		// If a previous turn deferred inline handoff because of a slash command,
		// deliver the pending handoff now if this turn is not also a slash command.
		if sess.HandoffSeq < 0 && !IsSlashCommand(userText) {
			if sess.ParentKind == ParentKindSideChat && sess.OriginSessionID != "" {
				inlineCtx, toSeq := m.deliverSideChatHandoff(ctx, conn, sess, sess.AcpSessionID, userText, notice)
				return sess.AcpSessionID, inlineCtx, toSeq, nil
			}
			inlineCtx, toSeq := m.deliverHandoff(ctx, conn, sess, sess.AcpSessionID, userText, promptSeq, sess.AcpHarness, notice)
			return sess.AcpSessionID, inlineCtx, toSeq, nil
		}
		return sess.AcpSessionID, "", 0, nil
	}

	// Sub-threads share their parent's worktree (cwd) directly and never
	// create a new project workspace of their own.
	if sess.ProjectID != "" && m.workspaces != nil && (sess.OriginSessionID == "" || sess.Cwd == "") {
		dir, err := m.workspaces.Prepare(ctx, conn.ts, sess)
		if err != nil {
			return "", "", 0, fmt.Errorf("prepare the project workspace: %w", err)
		}
		if dir != sess.Cwd {
			if err := m.store.SetSessionGit(ctx, db.SetSessionGitParams{Cwd: dir, ID: sess.ID}); err != nil {
				return "", "", 0, err
			}
			sess.Cwd, sess.GitProject, sess.GitBranch, sess.GitRepoPath = dir, "", "", ""
		}
	}
	if sess.ProjectID == "" {
		if err := m.writeHomeGuide(ctx, conn.ts, sess); err != nil {
			notice("Could not write the AGENTS.md of the agent's home: " + err.Error())
		}
	}
	cwd := sessionCwd(conn.home, sess.Cwd)
	caps := conn.init.AgentCapabilities
	mcp := []acp.McpServer{}
	if m.tools != nil {
		servers, err := m.tools.MCPServers(ctx, sess.AgentID, sess.ID, caps.McpCapabilities)
		if err != nil {
			notice("MCP servers are not available in this session: " + err.Error())
		} else {
			mcp = servers
		}
	}

	// Only attempt native resume/load when the saved session belongs to this harness.
	if !harnessSwitched && sess.AcpSessionID != "" {
		sid := sess.AcpSessionID
		resume := func(ctx context.Context) ([]ConfigOption, error) {
			return conn.proto.ResumeSession(ctx, sid, cwd, mcp)
		}
		load := func(ctx context.Context) ([]ConfigOption, error) {
			return conn.proto.LoadSession(ctx, sid, cwd, mcp)
		}
		type restore struct {
			method string
			fn     func(context.Context) ([]ConfigOption, error)
		}
		var ways []restore
		if caps.SessionCapabilities.Resume != nil {
			ways = append(ways, restore{"session/resume", resume})
		}
		if caps.LoadSession {
			ways = append(ways, restore{"session/load", load})
		}
		err := errors.New("the harness cannot restore sessions")
		for i, w := range ways {
			var config []ConfigOption
			err = m.step(ctx, conn, w.method, func(ctx context.Context) error {
				var err error
				config, err = w.fn(ctx)
				return err
			})
			if err == nil {
				m.observeOptions(conn, sess.AcpSessionID, config, nil, false)
				conn.markActive(sess.AcpSessionID)
				if sess.AcpHarness == "" {
					_ = m.store.SetSessionNative(context.WithoutCancel(ctx), db.SetSessionNativeParams{
						AcpSessionID: sess.AcpSessionID,
						AcpHarness:   conn.adapter.ID,
						ID:           sess.ID,
					})
				}
				return sess.AcpSessionID, "", 0, nil
			}
			if conn.closed() || ctx.Err() != nil {
				return "", "", 0, err
			}
			if i < len(ways)-1 {
				m.lg.Warn("restoring the session failed, trying another way", "session", sess.ID, "method", w.method, "err", err)
			}
		}
		// Failed or timed out: start a fresh session and hand off context below.
		m.lg.Warn("restoring the session failed, starting a new one with context handoff", "session", sess.ID, "err", err)
	}

	if conn.adapter.AuthenticateEagerly {
		if _, aerr := m.autoAuthenticate(ctx, t, conn); aerr != nil {
			return "", "", 0, aerr
		}
	}

	newSession := func() (string, error) {
		var sid string
		var opts []ConfigOption
		err := m.step(ctx, conn, "session/new", func(ctx context.Context) error {
			var err error
			sid, opts, err = conn.proto.NewSession(ctx, cwd, mcp)
			return err
		})
		if err == nil {
			m.observeOptions(conn, sid, opts, nil, true)
		}
		return sid, err
	}
	acpID, err := newSession()
	if err != nil && authRequired(err) {
		ok, aerr := m.autoAuthenticate(ctx, t, conn)
		if aerr != nil {
			return "", "", 0, aerr
		}
		if ok {
			acpID, err = newSession()
		}
	}
	if err != nil {
		var st *stepTimeout
		switch {
		case errors.As(err, &st):
			return "", "", 0, m.giveUp(t, conn, st.msg)
		case authRequired(err):
			return "", "", 0, errLoginNeeded
		case conn.closed() || ctx.Err() != nil:
			return "", "", 0, err
		}
		return "", "", 0, &permanentError{fmt.Errorf("%s could not start a session: %w", conn.name, err)}
	}

	prevHarness := sess.AcpHarness
	hadPriorSession := sess.AcpSessionID != ""
	if err := m.store.SetSessionNative(context.WithoutCancel(ctx), db.SetSessionNativeParams{
		AcpSessionID: acpID,
		AcpHarness:   conn.adapter.ID,
		ID:           sess.ID,
	}); err != nil {
		return "", "", 0, err
	}
	conn.markActive(acpID)

	if hadPriorSession || sess.HandoffSeq < 0 {
		inlineCtx, toSeq := m.deliverHandoff(ctx, conn, sess, acpID, userText, promptSeq, prevHarness, notice)
		return acpID, inlineCtx, toSeq, nil
	}
	if sess.ParentKind == ParentKindSideChat && sess.OriginSessionID != "" && sess.HandoffSeq == 0 {
		inlineCtx, toSeq := m.deliverSideChatHandoff(ctx, conn, sess, acpID, userText, notice)
		return acpID, inlineCtx, toSeq, nil
	}
	return acpID, "", 0, nil
}

// deliverHandoff builds a budgeted portable handoff from stored thread events
// before promptSeq, attempts native injection (Codex thread/inject_items), and
// falls back to inline context (with slash-command deferral).
func (m *Manager) deliverHandoff(ctx context.Context, conn *harnessConn, sess db.AgentSession, acpID, userText string, promptSeq int64, prevHarness string, notice func(string)) (string, int64) {
	msgs, err := ReconstructHistory(ctx, m.store, sess.ID, 0, promptSeq)
	if err != nil {
		m.lg.Warn("handoff: reconstruct history failed", "session", sess.ID, "err", err)
		notice("The agent restarted and could not restore this conversation; it starts with a fresh context.")
		return "", 0
	}
	if len(msgs) == 0 {
		if prevHarness != "" && prevHarness != conn.adapter.ID {
			notice(fmt.Sprintf("Switched harness to %s.", conn.name))
		} else {
			notice("The agent restarted and could not restore this conversation; it starts with a fresh context.")
		}
		return "", 0
	}

	budget := HandoffBudget(HandoffTokenCap(), userText, DefaultContextWindow)
	sel := SelectHistory(sess.ID, prevHarness, conn.adapter.ID, msgs, budget)
	if len(sel.Messages) == 0 {
		notice("The conversation history exceeded the handoff budget; starting with a fresh context (earlier messages are retrievable with read_thread).")
		return "", 0
	}

	// Try native historical-item injection first (e.g. Codex thread/inject_items).
	injected, ierr := conn.proto.InjectHistory(ctx, acpID, sess.ID, sel)
	if ierr != nil {
		m.lg.Warn("handoff: native inject failed, falling back to inline", "session", sess.ID, "err", ierr)
	}
	if injected {
		_ = m.store.SetSessionHandoffSeq(context.WithoutCancel(ctx), db.SetSessionHandoffSeqParams{
			HandoffSeq: sel.CoveredToSeq,
			ID:         sess.ID,
		})
		notice(formatHandoffNotice(prevHarness, conn.name, sel, true))
		return "", 0
	}

	// Defer inline handoff when the user's message is a slash command so the
	// harness still executes the command natively (mark handoff_seq = -1).
	if IsSlashCommand(userText) {
		_ = m.store.SetSessionHandoffSeq(context.WithoutCancel(ctx), db.SetSessionHandoffSeqParams{
			HandoffSeq: -1,
			ID:         sess.ID,
		})
		return "", 0
	}

	notice(formatHandoffNotice(prevHarness, conn.name, sel, false))
	return RenderHistory(sess.ID, sel), sel.CoveredToSeq
}

func formatHandoffNotice(fromHarness, toName string, sel HandoffSelection, native bool) string {
	omitted := ""
	if sel.OmittedItems > 0 {
		omitted = fmt.Sprintf(" (%d omitted; retrievable with read_thread)", sel.OmittedItems)
	}
	mode := "context handoff"
	if native {
		mode = "native context handoff"
	}
	if fromHarness != "" && fromHarness != toName {
		fromLabel := fromHarness
		if ad, ok := harness.Get(fromHarness); ok {
			fromLabel = ad.Name
		}
		if fromLabel != toName {
			return fmt.Sprintf("Switched from %s to %s with %s: transferred %d conversation items%s.", fromLabel, toName, mode, len(sel.Messages), omitted)
		}
	}
	return fmt.Sprintf("Restored conversation on %s via %s: transferred %d conversation items%s.", toName, mode, len(sel.Messages), omitted)
}

// autoAuthenticate tries the adapter's non-interactive login methods that
// the harness advertises. An error means the connection cannot be used.
func (m *Manager) autoAuthenticate(ctx context.Context, t *turn, conn *harnessConn) (bool, error) {
	advertised := map[string]bool{}
	for _, am := range conn.init.AuthMethods {
		if am.Agent != nil {
			advertised[am.Agent.Id] = true
		}
	}
	for _, id := range conn.adapter.AutoAuthenticate {
		if !advertised[id] {
			continue
		}
		if conn.teamAgent && slices.Contains(conn.adapter.PersonalAuthMethods, id) {
			continue
		}
		err := m.step(ctx, conn, "authenticate", func(ctx context.Context) error {
			return conn.proto.Authenticate(ctx, id)
		})
		if err == nil {
			return true, nil
		}
		var st *stepTimeout
		if errors.As(err, &st) {
			return false, m.giveUp(t, conn, st.msg)
		}
		if conn.closed() || ctx.Err() != nil {
			return false, err
		}
		m.lg.Warn("automatic authentication failed", "agent", conn.agentID, "method", id, "err", err)
	}
	return false, nil
}
