// Package authz is the only place that decides who may do what.
//
// Agents: a user owns personal agents, which nobody else can use; a team agent
// belongs to a team, whose roles give their holders access. Users with
// installation.manage control every agent. The decision functions are pure and
// table-tested. Checker adds the lookups handlers need, so a handler only
// ever asks one question: "may this user do this action on this agent?".
package authz

import "errors"

// Role is a user's relation to an agent.
type Role string

// Roles.
const (
	// None: a stranger. The agent is invisible to them.
	None Role = ""
	// Member: a member of the agent's team. They can use it.
	Member Role = "member"
	// Owner: full control.
	Owner Role = "owner"
)

// Valid reports whether r gives any access.
func (r Role) Valid() bool { return r == Member || r == Owner }

// RoleOf derives a user's role on an agent owned by ownerID. teamAccess is the
// user's access to the agent's team ("" when it has none or the agent has no
// team). A team's maintainers control its agents like the owner, its members
// use them.
func RoleOf(userID, ownerID, teamAccess string) Role {
	switch {
	case userID == "":
		return None
	case userID == ownerID, teamAccess == TeamMaintainer:
		return Owner
	case teamAccess == TeamMember:
		return Member
	}
	return None
}

// Action is something a user wants to do with an agent.
type Action string

// Agent actions.
const (
	AgentRead       Action = "agent.read"        // the agent, sessions, files, attached tools
	AgentPrompt     Action = "agent.prompt"      // create sessions, prompt, cancel, answer permissions, run schedules
	AgentTerminal   Action = "agent.terminal"    // open a terminal
	AgentFilesWrite Action = "agent.files.write" // upload, mkdir, delete files
	AgentLifecycle  Action = "agent.lifecycle"   // start, stop
	AgentDelegateTo Action = "agent.delegate"    // the user's other agents may message this agent
	AgentConfigure  Action = "agent.configure"   // settings, schedules, webhooks, account logins
	AgentSecrets    Action = "agent.secrets"     // attach and detach secrets
	AgentRebuild    Action = "agent.rebuild"     // reset the system (rebuild the sandbox)
	AgentClone      Action = "agent.clone"       // copy the machine: its home disk can hold harness credentials
	AgentDelete     Action = "agent.delete"      // destroy
	AgentAuthLogin  Action = "agent.auth.login"  // harness login inside the sandbox
	AgentReadAudit  Action = "agent.audit.read"
	AgentPreview    Action = "agent.preview" // open its private exposures (preview URLs)
	AgentExpose     Action = "agent.expose"  // expose ports, change and remove exposures
)

// memberActions are what a team member may do. The owner may do everything.
var memberActions = map[Action]bool{
	AgentRead:       true,
	AgentPrompt:     true,
	AgentTerminal:   true,
	AgentFilesWrite: true,
	AgentLifecycle:  true,
	AgentDelegateTo: true,
	AgentPreview:    true,
}

var ownerActions = map[Action]bool{
	AgentConfigure: true,
	AgentSecrets:   true,
	AgentRebuild:   true,
	AgentClone:     true,
	AgentDelete:    true,
	AgentAuthLogin: true,
	AgentReadAudit: true,
	AgentExpose:    true,
}

// Errors returned by checks. Handlers map ErrNotFound to 404 and ErrForbidden to 403.
var (
	ErrForbidden = errors.New("forbidden")
	// ErrNotFound is returned when the user cannot even see the resource, so
	// its existence is not revealed.
	ErrNotFound = errors.New("not found")
)

// Can decides an agent action for a role.
func Can(role Role, action Action) bool {
	switch role {
	case Owner:
		return memberActions[action] || ownerActions[action]
	case Member:
		return memberActions[action]
	}
	return false
}

// CanBindLogin decides whether actor may make an agent use loginUser's
// account logins (Claude Code, Codex). Only for themselves: nobody can make
// an agent use someone else's login. And only on agents they own, because
// the choice changes the agent's configuration.
func CanBindLogin(actorID, loginUserID string, role Role) bool {
	return actorID != "" && actorID == loginUserID && Can(role, AgentConfigure)
}

// CanUnbindLogin decides whether actor may make an agent stop using
// loginUser's account logins: the agent's owner, and the login's owner, who
// can always withdraw it from any agent they can see.
func CanUnbindLogin(actorID, loginUserID string, role Role) bool {
	if actorID != "" && actorID == loginUserID && Can(role, AgentRead) {
		return true
	}
	return Can(role, AgentConfigure)
}
