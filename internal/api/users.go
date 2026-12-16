package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/store/db"
)

// maxAgents is a user's agent quota: nil for no limit, 0 for a user who
// may not create agents.
func (a *API) maxAgents(acc authz.Access) *int {
	if !acc.Has(authz.PermAgentsCreate) {
		n := 0
		return &n
	}
	if acc.Has(authz.PermAgentsUnlimited) || a.UserMaxAgents == nil {
		return nil
	}
	n := *a.UserMaxAgents
	return &n
}

// checkAgentQuota refuses another agent to a user without the
// agents.create permission or past auth.user_max_agents. It runs in the
// creating transaction, under agentLock, so parallel creates by one user
// cannot both pass.
func (a *API) checkAgentQuota(ctx context.Context, q *db.Queries, u db.User) error {
	acc, err := authz.Checker{Q: q}.UserAccess(ctx, u) // in the transaction
	if err != nil {
		return err
	}
	if !acc.Has(authz.PermAgentsCreate) {
		return errStatus(http.StatusForbidden, "your account cannot create agents (it needs the agents.create permission); ask an admin")
	}
	limit := a.maxAgents(acc)
	if limit == nil {
		return nil
	}
	// Other API processes (PostgreSQL) wait here until this transaction ends.
	if err := q.LockUser(ctx, u.ID); err != nil {
		return err
	}
	n, err := q.CountOwnedAgents(ctx, u.ID)
	if err != nil {
		return err
	}
	if n >= int64(*limit) {
			if *limit == 0 {
			return errStatus(http.StatusForbidden, "your account cannot create agents; ask an admin")
		}
		return errStatus(http.StatusForbidden, fmt.Sprintf("you already have %d of %d agents (templates and clones count); delete one or ask an admin for more", n, *limit))
	}
	return nil
}

// keyedLocks is one mutex per key, created on demand.
type keyedLocks struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// agentLock serializes agent creation per owner; it returns the unlock.
func (a *API) agentLock(ownerID string) func() {
	k := &a.agentLocks
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*sync.Mutex{}
	}
	m := k.locks[ownerID]
	if m == nil {
		m = &sync.Mutex{}
		k.locks[ownerID] = m
	}
	k.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// apiAdminUser is a user for the admin users list. grants are its
// user_roles rows; defined is the set of roles that exist.
func apiAdminUser(r db.ListUsersWithIdentityRow, grants []db.UserRole, acc authz.Access) gen.AdminUser {
	u := db.User{
		ID: r.ID, Email: r.Email, EmailVerified: r.EmailVerified, Name: r.Name, AvatarUrl: r.AvatarUrl,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	out := gen.AdminUser{
		User: apiUser(u), Roles: []string{}, ConfigRoles: []string{}, ManualRoles: []string{},
		Disabled: r.Disabled != 0, Active: acc.Active(),
		Provider: r.Provider, Username: r.Username, Agents: int(r.Agents),
		Local: r.Provider == config.LocalProviderID, CreatedAt: ts(r.CreatedAt),
	}
	for _, g := range grants {
		switch g.Source {
		case authz.SourceConfig:
			out.ConfigRoles = append(out.ConfigRoles, g.Role)
		case authz.SourceManual:
			out.ManualRoles = append(out.ManualRoles, g.Role)
		}
		if !slices.Contains(out.Roles, g.Role) {
			out.Roles = append(out.Roles, g.Role)
		}
	}
	slices.Sort(out.Roles)
	if r.LastLoginAt > 0 {
		t := ts(r.LastLoginAt)
		out.LastLoginAt = &t
	}
	return out
}

// adminUsers lists users for the admin page; only is "" for all of them.
func (a *API) adminUsers(ctx context.Context, only string) ([]gen.AdminUser, error) {
	rows, err := a.Store.ListUsersWithIdentity(ctx)
	if err != nil {
		return nil, err
	}
	all, err := a.Store.ListAllUserRoles(ctx)
	if err != nil {
		return nil, err
	}
	grants := map[string][]db.UserRole{}
	for _, g := range all {
		grants[g.UserID] = append(grants[g.UserID], g)
	}
	out := make([]gen.AdminUser, 0, len(rows))
	for _, r := range rows {
		if only != "" && r.ID != only {
			continue
		}
		acc, err := a.authz.UserAccess(ctx, db.User{ID: r.ID, Disabled: r.Disabled})
		if err != nil {
			return nil, err
		}
		out = append(out, apiAdminUser(r, grants[r.ID], acc))
	}
	return out, nil
}

// ListAdminUsers implements gen.StrictServerInterface.
func (a *API) ListAdminUsers(ctx context.Context, _ gen.ListAdminUsersRequestObject) (gen.ListAdminUsersResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	out, err := a.adminUsers(ctx, "")
	if err != nil {
		return nil, err
	}
	return gen.ListAdminUsers200JSONResponse(out), nil
}

// SetUserRoles implements gen.StrictServerInterface.
func (a *API) SetUserRoles(ctx context.Context, req gen.SetUserRolesRequestObject) (gen.SetUserRolesResponseObject, error) {
	if err := a.requireUsersManage(ctx); err != nil {
		return nil, err
	}
	if req.UserId == me(ctx).ID {
		return nil, errStatus(http.StatusConflict, "you cannot change your own roles; ask another admin")
	}
	if _, err := a.Store.GetUser(ctx, req.UserId); errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	} else if err != nil {
		return nil, err
	}
	local, err := a.Auth.IsLocalAdmin(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	if local && req.Body.Disabled {
		return nil, errStatus(http.StatusConflict, "the local admin (auth.local) cannot be disabled")
	}
	var roles []string
	for _, name := range req.Body.Roles {
		r, ok := authz.ParseRoleName(name)
		if !ok || r == authz.DisabledRole {
			return nil, badRequest("invalid role name " + strconv.Quote(name))
		}
		if _, err := a.Store.GetRole(ctx, r); errors.Is(err, sql.ErrNoRows) {
			return nil, badRequest("no role " + strconv.Quote(r) + "; define it first")
		} else if err != nil {
			return nil, err
		}
		if !slices.Contains(roles, r) {
			roles = append(roles, r)
		}
	}
	// Giving or taking a role grants or revokes its permissions: only by
	// somebody who has them all, so users.manage alone cannot make anybody
	// an admin (or take admin away).
	old, err := a.Store.ListUserRoles(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	changed := []string{}
	for _, g := range old {
		if g.Source == authz.SourceManual && !slices.Contains(roles, g.Role) {
			changed = append(changed, g.Role)
		}
	}
	for _, r := range roles {
		if !slices.ContainsFunc(old, func(g db.UserRole) bool { return g.Source == authz.SourceManual && g.Role == r }) {
			changed = append(changed, r)
		}
	}
	if err := a.checkGrantable(ctx, changed); err != nil {
		return nil, err
	}
	err = a.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.ClearUserRoles(ctx, db.ClearUserRolesParams{UserID: req.UserId, Source: authz.SourceManual}); err != nil {
			return err
		}
		for _, r := range roles {
			if err := q.AddUserRole(ctx, db.AddUserRoleParams{UserID: req.UserId, Source: authz.SourceManual, Role: r}); err != nil {
				return err
			}
		}
		return q.SetUserDisabled(ctx, db.SetUserDisabledParams{Disabled: b2i(req.Body.Disabled), UpdatedAt: a.Now().Unix(), ID: req.UserId})
	})
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "user roles set", "user", req.UserId, "roles", roles, "disabled", req.Body.Disabled, "by", me(ctx).ID)
	out, err := a.adminUsers(ctx, req.UserId)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errNotFound
	}
	return gen.SetUserRoles200JSONResponse(out[0]), nil
}
