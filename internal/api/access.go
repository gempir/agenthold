package api

import (
	"context"
	"net/http"

	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/store/db"
)

// access is the signed-in user's access: loaded once per request (requireUser
// stores it) or now, for callers that reach the handlers another way.
func (a *API) access(ctx context.Context) (authz.Access, error) {
	if acc, ok := auth.AccessFrom(ctx); ok {
		return acc, nil
	}
	u := me(ctx)
	if u == nil {
		return authz.Access{}, errUnauthorized
	}
	return a.Auth.Access(ctx, *u)
}

// can reports whether the signed-in user has permission p (false on errors).
func (a *API) can(ctx context.Context, p authz.Permission) bool {
	acc, err := a.access(ctx)
	return err == nil && acc.Has(p)
}

// require allows only users with permission p.
func (a *API) require(ctx context.Context, p authz.Permission, msg string) error {
	acc, err := a.access(ctx)
	if err != nil {
		return err
	}
	if !acc.Has(p) {
		return errStatus(http.StatusForbidden, msg)
	}
	return nil
}

// requireAdmin allows only users who manage the installation
// (installation.manage).
func (a *API) requireAdmin(ctx context.Context) error {
	return a.require(ctx, authz.PermInstallationManage, "this is for admins only")
}

// requireUsersManage allows only users who manage users, roles and teams.
func (a *API) requireUsersManage(ctx context.Context) error {
	return a.require(ctx, authz.PermUsersManage, "managing users, roles and teams needs the users.manage permission")
}

// myRoles are the signed-in user's roles (none on errors).
func (a *API) myRoles(ctx context.Context) []string {
	acc, err := a.access(ctx)
	if err != nil {
		return nil
	}
	return acc.Roles
}

// userActive reports whether u may use agenthold (false on errors), for
// requests that identify their user outside the API middleware.
func (a *API) userActive(ctx context.Context, u db.User) bool {
	acc, err := a.authz.UserAccess(ctx, u)
	return err == nil && acc.Active()
}
