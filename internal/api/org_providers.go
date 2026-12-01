package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/logins"
	"github.com/gempir/agenthold/internal/store/db"
)

func apiOrgProviderLogin(provider string, row *db.OrgProviderLogin) gen.OrgProviderLogin {
	if row == nil {
		return gen.OrgProviderLogin{
			Provider:   provider,
			Configured: false,
			Enabled:    false,
		}
	}
	kind := gen.OrgProviderLoginKind(row.Kind)
	label := row.Label
	updatedAt := ts(row.UpdatedAt)
	out := gen.OrgProviderLogin{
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

// ListOrgProviders implements gen.StrictServerInterface.
func (a *API) ListOrgProviders(ctx context.Context, _ gen.ListOrgProvidersRequestObject) (gen.ListOrgProvidersResponseObject, error) {
	rows, err := a.Store.ListOrgProviderLogins(ctx)
	if err != nil {
		return nil, err
	}
	byProvider := make(map[string]db.OrgProviderLogin, len(rows))
	for _, r := range rows {
		byProvider[r.Provider] = r
	}
	providers := append([]string{}, logins.SupportedOrgProviders...)
	if a.ShowTestHarness {
		providers = append(providers, "fake")
	}
	out := gen.ListOrgProviders200JSONResponse{}
	for _, p := range providers {
		if row, ok := byProvider[p]; ok {
			out = append(out, apiOrgProviderLogin(p, &row))
		} else {
			out = append(out, apiOrgProviderLogin(p, nil))
		}
	}
	return out, nil
}

// UpsertOrgProvider implements gen.StrictServerInterface.
func (a *API) UpsertOrgProvider(ctx context.Context, req gen.UpsertOrgProviderRequestObject) (gen.UpsertOrgProviderResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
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
	row, err := a.Logins.SetOrgLogin(ctx, me(ctx).ID, req.Provider, in, a.ShowTestHarness)
	var inputErr *logins.InputError
	switch {
	case errors.Is(err, logins.ErrUnknownProvider):
		return nil, errNotFound
	case errors.Is(err, logins.ErrUnknownKind):
		return nil, badRequest("kind must be api_key, oauth_token or gateway")
	case errors.As(err, &inputErr):
		return nil, badRequest(inputErr.Error())
	case err != nil:
		return nil, err
	}
	return gen.UpsertOrgProvider200JSONResponse(apiOrgProviderLogin(req.Provider, &row)), nil
}

// DeleteOrgProvider implements gen.StrictServerInterface.
func (a *API) DeleteOrgProvider(ctx context.Context, req gen.DeleteOrgProviderRequestObject) (gen.DeleteOrgProviderResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.Logins == nil {
		return nil, errStatus(http.StatusServiceUnavailable, "provider logins service unavailable")
	}
	if err := a.Logins.DeleteOrgLogin(ctx, me(ctx).ID, req.Provider, a.ShowTestHarness); err != nil {
		if errors.Is(err, logins.ErrUnknownProvider) || errors.Is(err, logins.ErrNotConnected) {
			return nil, errNotFound
		}
		return nil, err
	}
	return gen.DeleteOrgProvider204Response{}, nil
}
