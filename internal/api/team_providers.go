package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/logins"
	"github.com/gempir/agenthold/internal/store/db"
)

func apiTeamProviderLogin(provider string, row *db.TeamProviderLogin) gen.TeamProviderLogin {
	if row == nil {
		return gen.TeamProviderLogin{
			Provider:   provider,
			Configured: false,
			Enabled:    false,
		}
	}
	kind := gen.TeamProviderLoginKind(row.Kind)
	label := row.Label
	updatedAt := ts(row.UpdatedAt)
	out := gen.TeamProviderLogin{
		Provider:   row.Provider,
		Configured: true,
		Kind:       &kind,
		Label:      &label,
		Enabled:    row.Enabled != 0,
		UpdatedAt:  &updatedAt,
	}
	if row.UpdatedBy.Valid && row.UpdatedBy.String != "" {
		ub := row.UpdatedBy.String
		out.UpdatedBy = &ub
	}
	return out
}

func (a *API) requireTeamProviderAccess(ctx context.Context, teamID string, write bool) error {
	if _, err := a.Store.GetTeam(ctx, teamID); errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	} else if err != nil {
		return err
	}
	if a.can(ctx, authz.PermInstallationManage) {
		return nil
	}
	if !write && a.can(ctx, authz.PermUsersManage) {
		return nil
	}
	access, err := a.authz.TeamAccess(ctx, me(ctx).ID, teamID)
	if err != nil {
		return err
	}
	if write {
		if access != authz.TeamMaintainer {
			return errStatus(http.StatusForbidden, "only team maintainers and installation admins can manage team API credentials")
		}
		return nil
	}
	if access == "" {
		return errStatus(http.StatusForbidden, "you are not in this team")
	}
	return nil
}

// ListTeamProviders implements gen.StrictServerInterface.
func (a *API) ListTeamProviders(ctx context.Context, req gen.ListTeamProvidersRequestObject) (gen.ListTeamProvidersResponseObject, error) {
	if err := a.requireTeamProviderAccess(ctx, req.TeamId, false); err != nil {
		return nil, err
	}
	rows, err := a.Store.ListTeamProviderLogins(ctx, req.TeamId)
	if err != nil {
		return nil, err
	}
	byProvider := make(map[string]db.TeamProviderLogin, len(rows))
	for _, r := range rows {
		byProvider[r.Provider] = r
	}
	providers := append([]string{}, logins.SupportedOrgProviders...)
	if a.ShowTestHarness {
		providers = append(providers, "fake")
	}
	out := gen.ListTeamProviders200JSONResponse{}
	for _, p := range providers {
		if row, ok := byProvider[p]; ok {
			out = append(out, apiTeamProviderLogin(p, &row))
		} else {
			out = append(out, apiTeamProviderLogin(p, nil))
		}
	}
	return out, nil
}

// UpsertTeamProvider implements gen.StrictServerInterface.
func (a *API) UpsertTeamProvider(ctx context.Context, req gen.UpsertTeamProviderRequestObject) (gen.UpsertTeamProviderResponseObject, error) {
	if err := a.requireTeamProviderAccess(ctx, req.TeamId, true); err != nil {
		return nil, err
	}
	if a.Logins == nil {
		return nil, errStatus(http.StatusServiceUnavailable, "provider logins service unavailable")
	}
	b := req.Body
	in := logins.OrgLoginInput{
		Kind:    string(b.Kind),
		Enabled: true,
	}
	if b.Label != nil {
		in.Label = *b.Label
	}
	if b.Credential != nil {
		in.Credential = *b.Credential
	}
	if b.BaseUrl != nil {
		in.BaseURL = *b.BaseUrl
	}
	if b.Header != nil {
		in.Header = *b.Header
	}
	if b.Hosts != nil {
		in.Hosts = *b.Hosts
	}
	if b.Enabled != nil {
		in.Enabled = *b.Enabled
	}
	row, err := a.Logins.SetTeamLogin(ctx, me(ctx).ID, req.TeamId, req.Provider, in, a.ShowTestHarness)
	var inputErr *logins.InputError
	switch {
	case errors.Is(err, logins.ErrUnknownProvider):
		return nil, errNotFound
	case errors.Is(err, logins.ErrUnknownKind):
		return nil, badRequest("kind must be api_key or gateway; team agents only use API credentials")
	case errors.As(err, &inputErr):
		return nil, badRequest(inputErr.Error())
	case err != nil:
		return nil, err
	}
	return gen.UpsertTeamProvider200JSONResponse(apiTeamProviderLogin(req.Provider, &row)), nil
}

// DeleteTeamProvider implements gen.StrictServerInterface.
func (a *API) DeleteTeamProvider(ctx context.Context, req gen.DeleteTeamProviderRequestObject) (gen.DeleteTeamProviderResponseObject, error) {
	if err := a.requireTeamProviderAccess(ctx, req.TeamId, true); err != nil {
		return nil, err
	}
	if a.Logins == nil {
		return nil, errStatus(http.StatusServiceUnavailable, "provider logins service unavailable")
	}
	if err := a.Logins.DeleteTeamLogin(ctx, me(ctx).ID, req.TeamId, req.Provider, a.ShowTestHarness); err != nil {
		if errors.Is(err, logins.ErrUnknownProvider) || errors.Is(err, logins.ErrNotConnected) {
			return nil, errNotFound
		}
		return nil, err
	}
	return gen.DeleteTeamProvider204Response{}, nil
}
