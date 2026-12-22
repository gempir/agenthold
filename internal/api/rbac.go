package api

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

// rolePermissions maps each defined role to its permissions (the built-in
// admin role to all of them).
func (a *API) rolePermissions(ctx context.Context) (map[string][]authz.Permission, []db.Role, error) {
	roles, err := a.Store.ListRoles(ctx)
	if err != nil {
		return nil, nil, err
	}
	rows, err := a.Store.ListRolePermissions(ctx)
	if err != nil {
		return nil, nil, err
	}
	out := map[string][]authz.Permission{}
	for _, r := range roles {
		out[r.Name] = []authz.Permission{}
		if r.Name == authz.AdminRole {
			for _, p := range authz.Permissions {
				out[r.Name] = append(out[r.Name], p.ID)
			}
		}
	}
	for _, r := range rows {
		if r.Role != authz.AdminRole && authz.KnownPermission(r.Permission) {
			out[r.Role] = append(out[r.Role], authz.Permission(r.Permission))
		}
	}
	return out, roles, nil
}

// checkGrantable refuses to let a user hand out permissions it does not
// have itself (by giving or taking roles that carry them, or by changing a
// role's permissions): users.manage alone does not make anybody an admin.
func (a *API) checkGrantable(ctx context.Context, roles []string, perms ...authz.Permission) error {
	acc, err := a.access(ctx)
	if err != nil {
		return err
	}
	byRole, _, err := a.rolePermissions(ctx)
	if err != nil {
		return err
	}
	for _, r := range roles {
		perms = append(perms, byRole[r]...)
	}
	for _, p := range perms {
		if !acc.Has(p) {
			return errStatus(http.StatusForbidden, "you cannot grant the "+string(p)+" permission: you do not have it yourself")
		}
	}
	return nil
}

func apiRole(r db.Role, perms []authz.Permission, users int64) gen.RoleInfo {
	out := gen.RoleInfo{Name: r.Name, Description: r.Description, Builtin: r.Builtin != 0, Permissions: []gen.Permission{}, Users: int(users)}
	for _, p := range authz.Permissions { // catalog order
		if slices.Contains(perms, p.ID) {
			out.Permissions = append(out.Permissions, gen.Permission(p.ID))
		}
	}
	return out
}

// ListRoles implements gen.StrictServerInterface.
func (a *API) ListRoles(ctx context.Context, _ gen.ListRolesRequestObject) (gen.ListRolesResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	byRole, roles, err := a.rolePermissions(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := a.Store.CountRoleHolders(ctx)
	if err != nil {
		return nil, err
	}
	holders := map[string]int64{}
	for _, c := range counts {
		holders[c.Role] = c.Users
	}
	out := gen.RoleList{Roles: []gen.RoleInfo{}, Permissions: []gen.PermissionInfo{}}
	for _, r := range roles {
		out.Roles = append(out.Roles, apiRole(r, byRole[r.Name], holders[r.Name]))
	}
	for _, p := range authz.Permissions {
		out.Permissions = append(out.Permissions, gen.PermissionInfo{Id: gen.Permission(p.ID), Name: p.Name, Description: p.Description})
	}
	return gen.ListRoles200JSONResponse(out), nil
}

// parsePermissions validates a permission list.
func parsePermissions(in *[]gen.Permission) ([]authz.Permission, error) {
	var out []authz.Permission
	if in == nil {
		return out, nil
	}
	for _, p := range *in {
		if !authz.KnownPermission(string(p)) {
			return nil, badRequest("unknown permission " + strconv.Quote(string(p)))
		}
		if !slices.Contains(out, authz.Permission(p)) {
			out = append(out, authz.Permission(p))
		}
	}
	return out, nil
}

func validDescription(d *string) (string, error) {
	if d == nil {
		return "", nil
	}
	s := strings.TrimSpace(*d)
	if utf8.RuneCountInString(s) > 200 {
		return "", badRequest("description must be at most 200 characters")
	}
	return s, nil
}

func (a *API) getRoleInfo(ctx context.Context, name string) (gen.RoleInfo, error) {
	byRole, roles, err := a.rolePermissions(ctx)
	if err != nil {
		return gen.RoleInfo{}, err
	}
	counts, err := a.Store.CountRoleHolders(ctx)
	if err != nil {
		return gen.RoleInfo{}, err
	}
	var n int64
	for _, c := range counts {
		if c.Role == name {
			n = c.Users
		}
	}
	for _, r := range roles {
		if r.Name == name {
			return apiRole(r, byRole[name], n), nil
		}
	}
	return gen.RoleInfo{}, errNotFound
}

// CreateRole implements gen.StrictServerInterface.
func (a *API) CreateRole(ctx context.Context, req gen.CreateRoleRequestObject) (gen.CreateRoleResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	name, ok := authz.ParseRoleName(req.Body.Name)
	if !ok || name == authz.DisabledRole {
		return nil, badRequest("role names are 1 to 63 lowercase letters, digits and _ . : -, starting with a letter or digit (and not \"disabled\")")
	}
	desc, err := validDescription(req.Body.Description)
	if err != nil {
		return nil, err
	}
	perms, err := parsePermissions(req.Body.Permissions)
	if err != nil {
		return nil, err
	}
	if err := a.checkGrantable(ctx, nil, perms...); err != nil {
		return nil, err
	}
	if _, err := a.Store.GetRole(ctx, name); err == nil {
		return nil, errStatus(http.StatusConflict, "a role named "+name+" exists")
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	now := a.Now().Unix()
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.CreateRole(ctx, db.CreateRoleParams{Name: name, Description: desc, CreatedAt: now, UpdatedAt: now}); err != nil {
			return err
		}
		for _, p := range perms {
			if err := q.AddRolePermission(ctx, db.AddRolePermissionParams{Role: name, Permission: string(p)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "role created", "role", name, "permissions", perms, "by", me(ctx).ID)
	out, err := a.getRoleInfo(ctx, name)
	if err != nil {
		return nil, err
	}
	return gen.CreateRole201JSONResponse(out), nil
}

// UpdateRole implements gen.StrictServerInterface.
func (a *API) UpdateRole(ctx context.Context, req gen.UpdateRoleRequestObject) (gen.UpdateRoleResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	role, err := a.Store.GetRole(ctx, req.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	} else if err != nil {
		return nil, err
	}
	desc := role.Description
	if req.Body.Description != nil {
		if desc, err = validDescription(req.Body.Description); err != nil {
			return nil, err
		}
	}
	perms, err := parsePermissions(&req.Body.Permissions)
	if err != nil {
		return nil, err
	}
	if role.Name == authz.AdminRole {
		if len(perms) != len(authz.Permissions) {
			return nil, errStatus(http.StatusConflict, "the admin role always has every permission")
		}
		perms = nil // implied, not stored
	} else {
		// Both what it gains and what it loses: changing a role changes
		// what its holders may do.
		old, _, err := a.rolePermissions(ctx)
		if err != nil {
			return nil, err
		}
		if err := a.checkGrantable(ctx, nil, append(slices.Clone(perms), old[role.Name]...)...); err != nil {
			return nil, err
		}
	}
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpdateRole(ctx, db.UpdateRoleParams{Description: desc, UpdatedAt: a.Now().Unix(), Name: role.Name}); err != nil {
			return err
		}
		if role.Name == authz.AdminRole {
			return nil
		}
		if err := q.ClearRolePermissions(ctx, role.Name); err != nil {
			return err
		}
		for _, p := range perms {
			if err := q.AddRolePermission(ctx, db.AddRolePermissionParams{Role: role.Name, Permission: string(p)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "role updated", "role", role.Name, "permissions", perms, "by", me(ctx).ID)
	out, err := a.getRoleInfo(ctx, role.Name)
	if err != nil {
		return nil, err
	}
	return gen.UpdateRole200JSONResponse(out), nil
}

// DeleteRole implements gen.StrictServerInterface.
func (a *API) DeleteRole(ctx context.Context, req gen.DeleteRoleRequestObject) (gen.DeleteRoleResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	role, err := a.Store.GetRole(ctx, req.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	} else if err != nil {
		return nil, err
	}
	if role.Builtin != 0 {
		return nil, errStatus(http.StatusConflict, "built-in roles cannot be deleted")
	}
	if err := a.checkGrantable(ctx, []string{role.Name}); err != nil {
		return nil, err
	}
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.DeleteManualRoleGrants(ctx, role.Name); err != nil {
			return err
		}
		_, err := q.DeleteRole(ctx, role.Name) // cascades to role_permissions and team_roles
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "role deleted", "role", role.Name, "by", me(ctx).ID)
	return gen.DeleteRole204Response{}, nil
}

// teams lists every team with its role grants and agent counts.
func (a *API) teams(ctx context.Context) ([]gen.Team, error) {
	teams, err := a.Store.ListTeams(ctx)
	if err != nil {
		return nil, err
	}
	grants, err := a.Store.ListTeamRoles(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := a.Store.CountTeamAgents(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]gen.Team, 0, len(teams))
	for _, t := range teams {
		team := gen.Team{Id: t.ID, Name: t.Name, Description: t.Description, Roles: []gen.TeamRoleGrant{}, CreatedAt: ts(t.CreatedAt)}
		for _, g := range grants {
			if g.TeamID == t.ID {
				team.Roles = append(team.Roles, gen.TeamRoleGrant{Role: g.Role, Access: gen.TeamAccess(g.Access)})
			}
		}
		for _, c := range counts {
			if c.TeamID == t.ID {
				team.Agents = int(c.Agents)
			}
		}
		out = append(out, team)
	}
	return out, nil
}

func (a *API) team(ctx context.Context, teamID string) (gen.Team, error) {
	all, err := a.teams(ctx)
	if err != nil {
		return gen.Team{}, err
	}
	for _, t := range all {
		if t.Id == teamID {
			return t, nil
		}
	}
	return gen.Team{}, errNotFound
}

// ListAdminTeams implements gen.StrictServerInterface.
func (a *API) ListAdminTeams(ctx context.Context, _ gen.ListAdminTeamsRequestObject) (gen.ListAdminTeamsResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	out, err := a.teams(ctx)
	if err != nil {
		return nil, err
	}
	return gen.ListAdminTeams200JSONResponse(out), nil
}

// teamInput validates a team's name, description and role grants.
func (a *API) teamInput(ctx context.Context, in gen.TeamInput) (name, desc string, grants []gen.TeamRoleGrant, err error) {
	if name, err = validName(in.Name); err != nil {
		return "", "", nil, err
	}
	if desc, err = validDescription(in.Description); err != nil {
		return "", "", nil, err
	}
	seen := map[string]bool{}
	for _, g := range in.Roles {
		r, ok := authz.ParseRoleName(g.Role)
		if !ok {
			return "", "", nil, badRequest("invalid role name " + strconv.Quote(g.Role))
		}
		if !authz.ValidTeamAccess(string(g.Access)) {
			return "", "", nil, badRequest("access must be member or maintainer")
		}
		if seen[r] {
			return "", "", nil, badRequest("role " + r + " is listed twice")
		}
		seen[r] = true
		if _, err := a.Store.GetRole(ctx, r); errors.Is(err, sql.ErrNoRows) {
			return "", "", nil, badRequest("no role " + strconv.Quote(r) + "; define it first")
		} else if err != nil {
			return "", "", nil, err
		}
		grants = append(grants, gen.TeamRoleGrant{Role: r, Access: g.Access})
	}
	return name, desc, grants, nil
}

func setTeamRoles(ctx context.Context, q *db.Queries, teamID string, grants []gen.TeamRoleGrant) error {
	if err := q.ClearTeamRoles(ctx, teamID); err != nil {
		return err
	}
	for _, g := range grants {
		if err := q.AddTeamRole(ctx, db.AddTeamRoleParams{TeamID: teamID, Role: g.Role, Access: string(g.Access)}); err != nil {
			return err
		}
	}
	return nil
}

// CreateTeam implements gen.StrictServerInterface.
func (a *API) CreateTeam(ctx context.Context, req gen.CreateTeamRequestObject) (gen.CreateTeamResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	name, desc, grants, err := a.teamInput(ctx, *req.Body)
	if err != nil {
		return nil, err
	}
	teamID := id.New("team")
	now := a.Now().Unix()
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.CreateTeam(ctx, db.CreateTeamParams{ID: teamID, Name: name, Description: desc, CreatedAt: now, UpdatedAt: now}); err != nil {
			return err
		}
		return setTeamRoles(ctx, q, teamID, grants)
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "team created", "team", teamID, "name", name, "by", me(ctx).ID)
	out, err := a.team(ctx, teamID)
	if err != nil {
		return nil, err
	}
	return gen.CreateTeam201JSONResponse(out), nil
}

// UpdateTeam implements gen.StrictServerInterface.
func (a *API) UpdateTeam(ctx context.Context, req gen.UpdateTeamRequestObject) (gen.UpdateTeamResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	if _, err := a.Store.GetTeam(ctx, req.TeamId); errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	} else if err != nil {
		return nil, err
	}
	name, desc, grants, err := a.teamInput(ctx, *req.Body)
	if err != nil {
		return nil, err
	}
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.UpdateTeam(ctx, db.UpdateTeamParams{Name: name, Description: desc, UpdatedAt: a.Now().Unix(), ID: req.TeamId}); err != nil {
			return err
		}
		return setTeamRoles(ctx, q, req.TeamId, grants)
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "team updated", "team", req.TeamId, "by", me(ctx).ID)
	out, err := a.team(ctx, req.TeamId)
	if err != nil {
		return nil, err
	}
	return gen.UpdateTeam200JSONResponse(out), nil
}

// DeleteTeam implements gen.StrictServerInterface.
func (a *API) DeleteTeam(ctx context.Context, req gen.DeleteTeamRequestObject) (gen.DeleteTeamResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	var n int64
	err := a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.UnassignTeamAgents(ctx, req.TeamId); err != nil {
			return err
		}
		var err error
		n, err = q.DeleteTeam(ctx, req.TeamId)
		return err
	})
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errNotFound
	}
	if a.Egress != nil {
		a.Egress.Invalidate()
	}
	slog.InfoContext(ctx, "team deleted", "team", req.TeamId, "by", me(ctx).ID)
	return gen.DeleteTeam204Response{}, nil
}

// myTeams lists the teams userID is in. A user who is not active is in none.
func (a *API) myTeams(ctx context.Context, userID string, acc authz.Access) ([]gen.TeamMembership, error) {
	out := []gen.TeamMembership{}
	if !acc.Active() {
		return out, nil
	}
	rows, err := a.Store.UserTeams(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out = append(out, gen.TeamMembership{Id: r.ID, Name: r.Name, Description: r.Description, Access: gen.TeamAccess(r.Access)})
	}
	return out, nil
}

// ListMyTeams implements gen.StrictServerInterface.
func (a *API) ListMyTeams(ctx context.Context, _ gen.ListMyTeamsRequestObject) (gen.ListMyTeamsResponseObject, error) {
	acc, err := a.access(ctx)
	if err != nil {
		return nil, err
	}
	out, err := a.myTeams(ctx, me(ctx).ID, acc)
	if err != nil {
		return nil, err
	}
	return gen.ListMyTeams200JSONResponse(out), nil
}

// checkTeam verifies that userID may put an agent into teamID: the team
// exists and the user is in it.
func (a *API) checkTeam(ctx context.Context, userID, teamID string) error {
	if _, err := a.Store.GetTeam(ctx, teamID); errors.Is(err, sql.ErrNoRows) {
		return badRequest("no such team")
	} else if err != nil {
		return err
	}
	access, err := a.authz.TeamAccess(ctx, userID, teamID)
	if err != nil {
		return err
	}
	if access == "" {
		return errStatus(http.StatusForbidden, "you are not in this team")
	}
	return nil
}
