package authz

import (
	"context"
	"database/sql"
	"errors"

	"github.com/gempir/agenthold/internal/store/db"
)

// Checker answers authorization questions that need the database.
type Checker struct {
	Q *db.Queries
}

// AgentAccess is an agent together with the caller's role on it.
type AgentAccess struct {
	Row  db.GetAgentWithSandboxRow
	Role Role
}

// RoleOf computes userID's role on an agent. Installation admins have full
// (Owner) access to every agent.
func (c Checker) RoleOf(ctx context.Context, userID string, a db.Agent) (Role, error) {
	if userID == "" {
		return None, nil
	}
	if userID == a.OwnerID {
		return Owner, nil
	}
	acc, err := c.UserAccessByID(ctx, userID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return None, err
	}
	if err == nil && acc.Has(PermInstallationManage) {
		return Owner, nil
	}
	team, err := c.TeamAccess(ctx, userID, a.TeamID)
	if err != nil {
		return None, err
	}
	return RoleOf(userID, a.OwnerID, team), nil
}

// Agent loads an agent if userID may perform action on it. Users who cannot
// even read the agent get ErrNotFound, others lacking the role ErrForbidden.
func (c Checker) Agent(ctx context.Context, userID, agentID string, action Action) (AgentAccess, error) {
	row, err := c.Q.GetAgentWithSandbox(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return AgentAccess{}, ErrNotFound
	}
	if err != nil {
		return AgentAccess{}, err
	}
	role, err := c.RoleOf(ctx, userID, row.Agent)
	if err != nil {
		return AgentAccess{}, err
	}
	if !Can(role, AgentRead) {
		return AgentAccess{}, ErrNotFound
	}
	acc := AgentAccess{Row: row, Role: role}
	if !Can(role, action) {
		return acc, ErrForbidden
	}
	return acc, nil
}

// CanDelegate reports whether agents owned by userID may message target:
// the user owns target or it is in one of their teams.
func (c Checker) CanDelegate(ctx context.Context, userID string, target db.Agent) (bool, error) {
	role, err := c.RoleOf(ctx, userID, target)
	if err != nil {
		return false, err
	}
	return Can(role, AgentDelegateTo), nil
}

// SessionAccess is a session together with its parent agent and the caller's
// role on that agent: access to a session is access to its agent.
type SessionAccess struct {
	Session  db.AgentSession
	AgentRow db.GetAgentWithSandboxRow
	Role     Role
}

// Session loads a session if userID may perform action on its agent. Users who
// cannot even read the agent get ErrNotFound, others lacking the action
// ErrForbidden. The transcript of a Claude subagent is read-only: every action
// but AgentRead is forbidden on it.
func (c Checker) Session(ctx context.Context, userID, sessionID string, action Action) (SessionAccess, error) {
	sess, err := c.Q.GetAgentSession(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionAccess{}, ErrNotFound
	}
	if err != nil {
		return SessionAccess{}, err
	}
	// A subagent transcript is only as visible as the thread that started it.
	for p := sess; p.ParentKind == db.ClaudeSubagent; {
		p, err = c.Q.GetAgentSession(ctx, p.OriginSessionID)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && p.AgentID != sess.AgentID) {
			return SessionAccess{}, ErrNotFound
		}
		if err != nil {
			return SessionAccess{}, err
		}
	}
	acc, err := c.Agent(ctx, userID, sess.AgentID, AgentRead)
	if err != nil {
		return SessionAccess{}, err
	}
	out := SessionAccess{Session: sess, AgentRow: acc.Row, Role: acc.Role}
	if !Can(acc.Role, action) || (sess.ParentKind == db.ClaudeSubagent && action != AgentRead) {
		return out, ErrForbidden
	}
	return out, nil
}
