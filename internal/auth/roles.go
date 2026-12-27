package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"

	"github.com/jmespath-community/go-jmespath"

	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/store/db"
)

// Role precedence (docs/auth explains it to operators). A user has any
// number of roles: the ones sign-in configuration gives it (user_roles
// source config) and the ones admins give it (source manual). The
// configured ones:
//
//  1. The local admin (auth.local) always has admin.
//  2. The provider's gate: a strict provider (role_attribute_strict, or a
//     GitHub provider with github_allowed_ids) refuses a user its mapping
//     gives no role, unless an admin gave the user a role.
//  3. The provider's own mapping: GitHub github_roles by user id (an id in
//     github_allowed_ids gets at least user); OIDC role_attribute_path,
//     which may yield one role or a list (Keycloak client roles). A mapping
//     that yields disabled gives no roles at all.
//  4. Nothing matched: the provider's default_role, else auth.default_role
//     (default disabled: none).
//  5. A verified e-mail address in auth.admins adds admin, unless the
//     mapping yielded disabled.
//
// An admin's Disable wins over all roles. Steps 2 to 5 run at every sign-in
// and again for every user at server start (configuration only changes with
// a restart). OIDC claims are not kept, so a start re-uses the result the
// mapping had at the user's last sign-in, as long as the mapping itself (its
// hash in identities.role_config) is the same.

// roleExpr evaluates an OIDC role_attribute_path.
type roleExpr struct {
	src string
	jp  jmespath.JMESPath
}

func compileRoleExpr(src string) (*roleExpr, error) {
	if strings.TrimSpace(src) == "" {
		return nil, nil
	}
	jp, err := jmespath.Compile(src, lenientContains)
	if err != nil {
		return nil, fmt.Errorf("role_attribute_path: %w", err)
	}
	return &roleExpr{src: src, jp: jp}, nil
}

// lenientContains is JMESPath's contains() that answers false for a missing
// claim (null) instead of failing the whole expression, so
// "contains(realm_access.roles[*], 'ops') && 'Admin' || contains(groups[*], 'x') && 'User'"
// still reaches its second branch for a token without realm_access. Items
// are compared with reflect.DeepEqual: == on two maps or slices panics.
var lenientContains = jmespath.FunctionEntry{
	Name:      "contains",
	Arguments: []jmespath.ArgSpec{{Types: []jmespath.JpType{jmespath.JpAny}}, {Types: []jmespath.JpType{jmespath.JpAny}}},
	Handler: func(args []any) (any, error) {
		switch subject := args[0].(type) {
		case string:
			el, ok := args[1].(string)
			return ok && strings.Contains(subject, el), nil
		case []any:
			for _, item := range subject {
				if reflect.DeepEqual(item, args[1]) {
					return true, nil
				}
			}
		}
		return false, nil
	},
}

// errRoleEval is a role_attribute_path that could not be evaluated. The
// sign-in is refused: an expression that denies (… && 'Disabled' || 'User')
// must not fail open.
var errRoleEval = errors.New("role_attribute_path could not be evaluated")

// eval returns the roles the expression yields for claims: a string is one
// role, a list of strings is several. Values that are not role names are
// skipped; nil when it yields nothing usable.
func (e *roleExpr) eval(claims map[string]any) (roles []config.Role, err error) {
	if e == nil {
		return nil, nil
	}
	defer func() {
		if r := recover(); r != nil {
			roles, err = nil, fmt.Errorf("%w: %v", errRoleEval, r)
		}
	}()
	out, err := e.jp.Search(claims)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errRoleEval, err)
	}
	var values []any
	switch v := out.(type) {
	case string:
		values = []any{v}
	case []any:
		values = v
	default:
		return nil, nil
	}
	for _, v := range values {
		s, ok := v.(string)
		if !ok {
			continue
		}
		r, ok := config.ParseRole(s)
		if !ok {
			slog.Warn("role_attribute_path yields a value that is not a role name", "expr", e.src, "value", s)
			continue
		}
		roles = append(roles, r)
	}
	return normalizeRoles(roles), nil
}

// normalizeRoles sorts and de-duplicates roles; a set holding disabled is
// just disabled (no roles, explicitly).
func normalizeRoles(roles []config.Role) []config.Role {
	if len(roles) == 0 {
		return nil
	}
	if slices.Contains(roles, config.RoleDisabled) {
		return []config.Role{config.RoleDisabled}
	}
	out := slices.Clone(roles)
	slices.Sort(out)
	return slices.Compact(out)
}

// encodeRoles stores a mapping result in identities.provider_role.
func encodeRoles(roles []config.Role) string {
	parts := make([]string, len(roles))
	for i, r := range roles {
		parts[i] = string(r)
	}
	return strings.Join(parts, ",")
}

// decodeRoles reads identities.provider_role: comma-separated role names
// (a single name before roles were sets).
func decodeRoles(s string) []config.Role {
	var out []config.Role
	for _, part := range strings.Split(s, ",") {
		if r, ok := config.ParseRole(part); ok {
			out = append(out, r)
		}
	}
	return normalizeRoles(out)
}

// mergeClaims overlays the ID token's claims on the userinfo response's,
// like Grafana: both are searched together, and the ID token wins a conflict.
func mergeClaims(idToken, userinfo map[string]any) map[string]any {
	out := make(map[string]any, len(idToken)+len(userinfo))
	for k, v := range userinfo {
		out[k] = v
	}
	for k, v := range idToken {
		out[k] = v
	}
	return out
}

// claimsMap decodes a JSON claims object for JMESPath.
func claimsMap(raw []byte) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

// roleConfigHash identifies the role mapping a stored provider_role came
// from: "" when the provider has none (so rows from before the hash existed
// match an unchanged empty configuration).
func roleConfigHash(p config.Provider) string {
	if p.Type != config.ProviderOIDC || strings.TrimSpace(p.RoleAttributePath) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(p.RoleAttributePath))
	return hex.EncodeToString(sum[:8])
}

// githubRoles is the mapping for a GitHub account id: every github_roles
// entry that lists it, and user for an id in github_allowed_ids.
func githubRoles(p config.Provider, id string) []config.Role {
	var out []config.Role
	for role, ids := range p.GitHubRoles {
		if contains(ids, id) {
			out = append(out, role)
		}
	}
	if len(out) == 0 && contains(p.GitHubAllowedIDs, id) {
		out = append(out, config.RoleUser)
	}
	return normalizeRoles(out)
}

// strict reports whether a user nothing matched may not sign in at all.
func strict(p config.Provider) bool {
	return p.RoleAttributeStrict || (p.Type == config.ProviderGitHub && len(p.GitHubAllowedIDs) > 0)
}

// configRoles applies steps 2 to 5 to what the provider's mapping yielded.
// allowed is false when the gate refuses the user.
func (s *Service) configRoles(p config.Provider, providerRoles []config.Role, email string, emailVerified bool) (roles []config.Role, allowed bool) {
	// The provider's gate comes first: auth.admins does not open it.
	if len(providerRoles) == 0 && strict(p) {
		return nil, false
	}
	if slices.Equal(providerRoles, []config.Role{config.RoleDisabled}) {
		return nil, true
	}
	roles = slices.Clone(providerRoles)
	if len(roles) == 0 {
		def := p.DefaultRole
		if def == "" {
			def = s.admins.DefaultRole
		}
		if def != "" && def != config.RoleDisabled {
			roles = append(roles, def)
		}
	}
	if emailVerified && s.admins.IsAdminEmail(email) {
		roles = append(roles, config.RoleAdmin)
	}
	return normalizeRoles(roles), true
}

// setConfigRoles replaces the roles configuration gives userID.
func setConfigRoles(ctx context.Context, q *db.Queries, userID string, roles []config.Role) error {
	if err := q.ClearUserRoles(ctx, db.ClearUserRolesParams{UserID: userID, Source: authz.SourceConfig}); err != nil {
		return err
	}
	for _, r := range roles {
		if r == config.RoleDisabled {
			continue
		}
		if err := q.AddUserRole(ctx, db.AddUserRoleParams{UserID: userID, Source: authz.SourceConfig, Role: string(r)}); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileRoles re-evaluates every user's configured roles against the
// current configuration. The server calls it at start, before serving, so a
// role removed from the config file takes effect with the restart that
// loads it, not at the user's next sign-in. An OIDC identity whose
// role_attribute_path changed since its last sign-in loses its stored
// mapping result and its sessions: the next sign-in evaluates the new one.
func (s *Service) ReconcileRoles(ctx context.Context) error {
	rows, err := s.store.ListIdentities(ctx)
	if err != nil {
		return err
	}
	current := map[string][]config.Role{}
	all, err := s.store.ListAllUserRoles(ctx)
	if err != nil {
		return err
	}
	for _, r := range all {
		if r.Source == authz.SourceConfig {
			current[r.UserID] = append(current[r.UserID], config.Role(r.Role))
		}
	}
	type user struct {
		roles   []config.Role
		updates []db.SetIdentityProviderRoleParams
	}
	users := map[string]*user{}
	var order []string
	for _, r := range rows {
		u := users[r.UserID]
		if u == nil {
			u = &user{}
			users[r.UserID] = u
			order = append(order, r.UserID)
		}
		if p, ok := s.providers[r.Provider]; ok && p.Info().Type == config.ProviderOIDC {
			if h := roleConfigHash(p.Info()); h != r.RoleConfig {
				u.updates = append(u.updates, db.SetIdentityProviderRoleParams{RoleConfig: h, Provider: r.Provider, Subject: r.Subject})
				r.ProviderRole, r.RoleConfig = "", h

			}
		}
		u.roles = append(u.roles, s.identityRoles(r)...)
	}
	changed, signedOut := 0, 0
	for _, id := range order {
		u := users[id]
		roles := normalizeRoles(u.roles)
		old := normalizeRoles(current[id])
		changedRoles := !slices.Equal(roles, old)
		if len(u.updates) == 0 && !changedRoles {
			continue
		}
		// Persist the mapping hash and sign-out together so a failed restart can retry.
		if err := s.store.Tx(ctx, func(q *db.Queries) error {
			for _, update := range u.updates {
				if err := q.SetIdentityProviderRole(ctx, update); err != nil {
					return err
				}
			}
			if len(u.updates) > 0 {
				if err := q.DeleteUserSessions(ctx, id); err != nil {
					return err
				}
			}
			if changedRoles {
				return setConfigRoles(ctx, q, id, roles)
			}
			return nil
		}); err != nil {
			return err
		}
		if len(u.updates) > 0 {
			signedOut++
		}
		if !changedRoles {
			continue
		}
		changed++
		slog.Info("user roles changed by configuration", "user", id, "from", encodeRoles(old), "to", encodeRoles(roles))
	}
	if changed > 0 || signedOut > 0 {
		slog.Info("re-evaluated user roles", "users", len(order), "changed", changed, "signedOutForNewRoleMapping", signedOut)
	}
	return nil
}

// identityRoles are the roles configuration gives one identity of a user
// (the user has the union of all its identities' roles).
func (s *Service) identityRoles(r db.ListIdentitiesRow) []config.Role {
	if r.Provider == config.LocalProviderID {
		if s.local != nil && r.Subject == s.local.username {
			return []config.Role{config.RoleAdmin}
		}
		return nil
	}
	p, ok := s.providers[r.Provider]
	if !ok {
		return nil // the provider is gone: nobody signs in with it
	}
	info := p.Info()
	var providerRoles []config.Role
	switch info.Type {
	case config.ProviderGitHub:
		providerRoles = githubRoles(info, r.Subject)
	default:
		if info.RoleAttributePath != "" {
			providerRoles = decodeRoles(r.ProviderRole)
		}
	}
	roles, allowed := s.configRoles(info, providerRoles, r.UserEmail, r.UserEmailVerified == 1)
	if !allowed {
		return nil
	}
	return roles
}
