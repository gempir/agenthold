package session

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/push"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

// PlaceholderTitle is the title of a new thread until its first message
// names it.
const PlaceholderTitle = "New thread"

// IsPlaceholderTitle reports whether t is a placeholder title, including the
// one threads got before they were called threads.
func IsPlaceholderTitle(t string) bool { return t == PlaceholderTitle || t == "New session" }

// Create starts a new, empty session.
func (m *Manager) Create(ctx context.Context, agentID, userID, title string) (db.AgentSession, error) {
	return m.CreateWith(ctx, agentID, userID, title, CreateOpts{})
}

// CreateOpts are optional settings of a new session.
type CreateOpts struct {
	// Cwd is the harness's working directory, relative to the home ('' the
	// home itself).
	Cwd string
	// GitProject, GitBranch and GitRepoPath describe the repository Cwd is in.
	GitProject, GitBranch, GitRepoPath string
	// Harness pins this session to a specific harness (e.g. "codex" for a
	// sub-thread on a Claude Code agent); '' uses the agent's default harness.
	Harness string
	// PermissionMode sets the per-thread permission mode ('' defaults to full-access).
	PermissionMode string
	// ParentKind records how this session relates to its origin session
	// ('subthread', 'side_chat', 'a2a', or '').
	ParentKind string
}

// CreateWith is Create with options.
func (m *Manager) CreateWith(ctx context.Context, agentID, userID, title string, opts CreateOpts) (db.AgentSession, error) {
	now := time.Now().Unix()
	permMode := NormalizePermissionMode(opts.PermissionMode)
	s := db.AgentSession{
		ID: id.New("ses"), AgentID: agentID, Title: title, Status: "idle",
		CreatedBy: userID, CreatedAt: now, UpdatedAt: now,
		PermissionMode: permMode, ParentKind: opts.ParentKind,
	}
	if s.Title == "" {
		s.Title = PlaceholderTitle
	}
	err := m.store.Tx(ctx, func(q *db.Queries) error {
		if err := q.CreateAgentSession(ctx, db.CreateAgentSessionParams{ID: s.ID, AgentID: agentID, Title: s.Title, CreatedBy: userID, CreatedAt: now, UpdatedAt: now}); err != nil {
			return err
		}
		if opts.Cwd != "" || opts.GitProject != "" || opts.GitBranch != "" || opts.GitRepoPath != "" {
			if err := q.SetSessionGit(ctx, db.SetSessionGitParams{
				Cwd: opts.Cwd, GitProject: opts.GitProject, GitBranch: opts.GitBranch, GitRepoPath: opts.GitRepoPath, ID: s.ID,
			}); err != nil {
				return err
			}
			s.Cwd, s.GitProject, s.GitBranch, s.GitRepoPath = opts.Cwd, opts.GitProject, opts.GitBranch, opts.GitRepoPath
		}
		if opts.Harness != "" {
			if err := q.SetSessionHarness(ctx, db.SetSessionHarnessParams{Harness: opts.Harness, ID: s.ID}); err != nil {
				return err
			}
			s.Harness = opts.Harness
		}
		if permMode != PermissionFullAccess {
			if err := q.SetSessionPermissionMode(ctx, db.SetSessionPermissionModeParams{
				PermissionMode: permMode, UpdatedAt: now, ID: s.ID,
			}); err != nil {
				return err
			}
		}
		if opts.ParentKind != "" {
			if err := q.SetSessionParentKind(ctx, db.SetSessionParentKindParams{
				ParentKind: opts.ParentKind, ID: s.ID,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return s, err
}

// RecordSubthread appends a subthread status event to parentSessionID's log so
// viewers see the sub-thread immediately and can jump into it while it runs.
func (m *Manager) RecordSubthread(ctx context.Context, parentSessionID string, data map[string]any) error {
	if parentSessionID == "" {
		return nil
	}
	return m.log.append(ctx, parentSessionID, EventSubthread, "", data)
}

// RecordNotice appends a notice event to sessionID's log (e.g. a @teammate handoff).
func (m *Manager) RecordNotice(ctx context.Context, sessionID, userID string, data map[string]any) error {
	if sessionID == "" {
		return nil
	}
	return m.log.append(ctx, sessionID, EventNotice, userID, data)
}

// BroadcastNotice sends an ephemeral real-time frame (such as
// review_comments_updated) to every live subscriber of sessionID.
func (m *Manager) BroadcastNotice(sessionID, typ string, payload map[string]any) {
	if sessionID == "" {
		return
	}
	m.log.broadcastNotice(sessionID, StreamNotice{Type: typ, Payload: payload})
}

// Subscribe returns events after `after` and a live subscription. A non-nil
// viewer is shown to everyone else watching the session.
func (m *Manager) Subscribe(ctx context.Context, sessionID string, after int64, viewer *Viewer) ([]Event, *Subscription, error) {
	return m.log.subscribe(ctx, sessionID, after, viewer)
}

// MaxTitleRunes is the maximum length of a thread title, matching the API limit.
const MaxTitleRunes = 200

// TitleFrom derives a thread title from its opening message. It collapses
// whitespace and caps at MaxTitleRunes without baking in an ellipsis so every
// UI surface can truncate to its own available width.
func TitleFrom(text string) string {
	t := strings.Join(strings.Fields(text), " ")
	if r := []rune(t); len(r) > MaxTitleRunes {
		t = string(r[:MaxTitleRunes])
	}
	if t == "" {
		t = "Session"
	}
	return t
}

// legacyAutoTitleRunes is the old 60-rune prefix length that titleFrom used
// before appending "…".
const legacyAutoTitleRunes = 60

// BackfillTruncatedTitles restores threads whose stored title was produced by
// the old 60-rune + "…" auto-titler from their opening prompt event. Only rows
// whose title matches the exact first 60 runes of the first prompt + "…" are
// updated, leaving user-renamed titles and updated_at untouched.
func BackfillTruncatedTitles(ctx context.Context, st *store.Store) (int, error) {
	if st == nil || st.DB == nil {
		return 0, nil
	}
	rows, err := st.DB.QueryContext(ctx, `
		SELECT s.id, s.title, e.data
		FROM agent_sessions s
		JOIN agent_session_events e
		  ON e.session_id = s.id
		 AND e.seq = (
			SELECT MIN(p.seq)
			FROM agent_session_events p
			WHERE p.session_id = s.id AND p.type = 'prompt'
		 )
		WHERE s.title LIKE '%…'
	`)
	if err != nil {
		return 0, err
	}
	type fix struct {
		id, title string
	}
	var fixes []fix
	for rows.Next() {
		var id, title, data string
		if err := rows.Scan(&id, &title, &data); err != nil {
			_ = rows.Close()
			return 0, err
		}
		runes := []rune(title)
		if len(runes) != legacyAutoTitleRunes+1 || runes[legacyAutoTitleRunes] != '…' {
			continue
		}
		var ev struct {
			Text string `json:"text"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil || ev.Text == "" {
			continue
		}
		full := TitleFrom(ev.Text)
		prefix := string(runes[:legacyAutoTitleRunes])
		if strings.HasPrefix(full, prefix) && full != prefix {
			fixes = append(fixes, fix{id: id, title: full})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(fixes) == 0 {
		return 0, nil
	}
	tx, err := st.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `UPDATE agent_sessions SET title = ? WHERE id = ?`)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stmt.Close() }()
	for _, f := range fixes {
		if _, err := stmt.ExecContext(ctx, f.title, f.id); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(fixes), nil
}

// Delete removes a session and its log. The log's events go in the background;
// to everyone else the session is gone when Delete returns.
func (m *Manager) Delete(ctx context.Context, sessionID string) error {
	if m.Running(sessionID) {
		return ErrBusy
	}
	err := m.store.Tx(ctx, func(q *db.Queries) error {
		ids, err := withClaudeSubagents(ctx, q, sessionID)
		if err != nil {
			return err
		}
		return store.RemoveThreads(ctx, q, ids)
	})
	if err != nil {
		return err
	}
	m.store.PurgeDeleted()
	return nil
}

// notifySession suppresses completion alerts while the owner is viewing this thread.
func (m *Manager) notifySession(ctx context.Context, id, title string, smart bool) {
	if m.Notifier == nil {
		return
	}
	sess, err := m.store.GetAgentSession(ctx, id)
	if err != nil {
		return
	}
	agent, err := m.store.GetAgent(ctx, sess.AgentID)
	if err != nil {
		return
	}
	if smart {
		m.log.mu.Lock()
		viewers := m.log.viewers(id)
		m.log.mu.Unlock()
		for _, v := range viewers {
			if v.ID == agent.OwnerID {
				return
			}
		}
	}
	m.Notifier.NotifyUser(ctx, agent.OwnerID, push.Notification{Title: title, Body: "Your thread needs your attention", URL: "/a/" + sess.AgentID + "?s=" + id, Tag: id})
}
