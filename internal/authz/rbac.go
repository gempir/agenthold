package authz

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/gempir/agenthold/internal/store/db"
)

// Permission is something a user may do on the installation. Roles grant
// permissions; a user has the permissions of all its roles. The set is fixed
// here, admins decide which role has which.
type Permission string

// Permissions.
const (
	// PermAccess: sign in and use agenthold, i.e. the agents the user owns,
	// that are shared with it or that belong to one of its teams. Without it
	// a user is Disabled, whatever else its roles grant.
	PermAccess Permission = "access"
	// PermAgentsCreate: create agents (and clone them).
	PermAgentsCreate Permission = "agents.create"
	// PermAgentsUnlimited: own any number of agents, past auth.user_max_agents.
	PermAgentsUnlimited Permission = "agents.unlimited"
	// PermUsersManage: the users list, roles, permissions and teams.
	PermUsersManage Permission = "users.manage"
	// PermInstallationManage: the Overview, nodes and picking the node of
	// an agent, moving agents, images, CLI tools, skills, organization
	// providers, harness versions and the server log.
	PermInstallationManage Permission = "installation.manage"
)

// PermissionInfo describes a permission for the admin UI.
type PermissionInfo struct {
	ID          Permission
	Name        string
	Description string
}

// Permissions lists every permission, in the order the UI shows them.
var Permissions = []PermissionInfo{
	{PermAccess, "Use agenthold", "Sign in and use own, shared and team agents. Without it the user is disabled."},
	{PermAgentsCreate, "Create agents", "Create and clone agents, up to auth.user_max_agents."},
	{PermAgentsUnlimited, "No agent limit", "Own any number of agents (auth.user_max_agents does not apply)."},
	{PermUsersManage, "Manage users", "Assign roles, disable users, and define roles, permissions and teams."},
	{PermInstallationManage, "Manage the installation", "Overview, full control of all agents, nodes, images, CLI tools, skills, providers, harness versions and the server log."},
}

// KnownPermission reports whether p is one of Permissions.
func KnownPermission(p string) bool {
	return slices.ContainsFunc(Permissions, func(i PermissionInfo) bool { return string(i.ID) == p })
}

// Built-in roles. They cannot be deleted. AdminRole always has every
// permission, so an installation cannot lock itself out.
const (
	AdminRole = "admin"
	UserRole  = "user"
	// DisabledRole is not a role: in configuration it means "no roles".
	DisabledRole = "disabled"
)

// Role sources (user_roles.source).
const (
	SourceConfig = "config"
	SourceManual = "manual"
)

var roleNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:-]{0,62}$`)

// ParseRoleName normalizes a role name (case-insensitive) and reports
// whether it is valid: lowercase letters, digits and _ . : - (up to 63
// characters, starting with a letter or digit). "disabled" is valid: it
// means no roles.
func ParseRoleName(s string) (string, bool) {
	r := strings.ToLower(strings.TrimSpace(s))
	return r, roleNameRe.MatchString(r)
}

// Access is what a user may do on the installation.
type Access struct {
	// Disabled: an admin cut the user off.
	Disabled bool
	// Roles are the user's roles that exist, sorted.
	Roles []string
	perms map[Permission]bool
}

// NewAccess builds an Access from a user's roles and their permissions.
func NewAccess(disabled bool, roles []string, perms []Permission) Access {
	a := Access{Disabled: disabled, perms: map[Permission]bool{}}
	for _, r := range roles {
		if !slices.Contains(a.Roles, r) {
			a.Roles = append(a.Roles, r)
		}
		if r == AdminRole {
			for _, p := range Permissions {
				a.perms[p.ID] = true
			}
		}
	}
	slices.Sort(a.Roles)
	for _, p := range perms {
		a.perms[p] = true
	}
	return a
}

// Active reports whether the user may use agenthold at all.
func (a Access) Active() bool { return !a.Disabled && a.perms[PermAccess] }

// Has reports whether the user has permission p. A user that is not Active
// has none.
func (a Access) Has(p Permission) bool { return a.Active() && a.perms[p] }

// Permissions lists the user's effective permissions in catalog order.
func (a Access) Permissions() []Permission {
	var out []Permission
	for _, p := range Permissions {
		if a.Has(p.ID) {
			out = append(out, p.ID)
		}
	}
	return out
}

// HasAnyRole reports whether the user holds one of roles.
func (a Access) HasAnyRole(roles []string) bool {
	return slices.ContainsFunc(roles, func(r string) bool { return slices.Contains(a.Roles, r) })
}

// UserAccess loads u's access: its roles (that exist) and their permissions.
// It is read on every request, so a change applies at the next one.
func (c Checker) UserAccess(ctx context.Context, u db.User) (Access, error) {
	rows, err := c.Q.UserPermissions(ctx, u.ID)
	if err != nil {
		return Access{}, err
	}
	roles := make([]string, 0, len(rows))
	perms := make([]Permission, 0, len(rows))
	for _, r := range rows {
		roles = append(roles, r.Role)
		if r.Permission != "" {
			perms = append(perms, Permission(r.Permission))
		}
	}
	return NewAccess(u.Disabled != 0, roles, perms), nil
}

// UserAccessByID loads a user and its access. A missing user has none.
func (c Checker) UserAccessByID(ctx context.Context, userID string) (Access, error) {
	u, err := c.Q.GetUser(ctx, userID)
	if err != nil {
		return Access{}, err
	}
	return c.UserAccess(ctx, u)
}

// Active reports whether userID may use agenthold (exists, not Disabled).
func (c Checker) Active(ctx context.Context, userID string) (bool, error) {
	a, err := c.UserAccessByID(ctx, userID)
	if err != nil {
		return false, err
	}
	return a.Active(), nil
}

// Team access levels (team_roles.access). Holders of a team's member roles
// use its agents like a shared user; maintainers control them like an owner.
const (
	TeamMember     = "member"
	TeamMaintainer = "maintainer"
)

// ValidTeamAccess reports whether s is a team access level.
func ValidTeamAccess(s string) bool { return s == TeamMember || s == TeamMaintainer }

// TeamAccess is userID's access to teamID: "", TeamMember or TeamMaintainer.
func (c Checker) TeamAccess(ctx context.Context, userID, teamID string) (string, error) {
	if userID == "" || teamID == "" {
		return "", nil
	}
	return c.Q.UserTeamAccess(ctx, db.UserTeamAccessParams{TeamID: teamID, UserID: userID})
}

// ErrDisabledMessage is what a Disabled user is told.
const ErrDisabledMessage = "your account has no access to this agenthold; ask an admin to give it a role"
