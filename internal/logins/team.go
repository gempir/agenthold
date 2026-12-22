package logins

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

// TeamProviderAAD returns the AEAD associated data for a team provider login row.
func TeamProviderAAD(teamID, provider string) []byte {
	return []byte("team-provider:" + teamID + ":" + provider)
}

// SetTeamLogin creates or updates a team's API credential for provider.
// Team agents only ever use API credentials (api_key or gateway), never
// personal subscriptions or OAuth tokens.
func (s *Service) SetTeamLogin(ctx context.Context, actorID, teamID, provider string, in OrgLoginInput, allowTestHarness bool) (db.TeamProviderLogin, error) {
	if !ValidOrgProvider(provider, allowTestHarness) {
		return db.TeamProviderLogin{}, ErrUnknownProvider
	}
	if !ValidTeamLoginKind(in.Kind) {
		return db.TeamProviderLogin{}, ErrUnknownKind
	}

	var prevPayload OrgProviderPayload
	existing, err := s.Store.GetTeamProviderLogin(ctx, db.GetTeamProviderLoginParams{TeamID: teamID, Provider: provider})
	hasExisting := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return db.TeamProviderLogin{}, err
	}
	if hasExisting {
		prevPayload, err = s.openTeam(existing)
		if err != nil {
			return db.TeamProviderLogin{}, err
		}
	}

	cred := strings.TrimSpace(in.Credential)
	if cred == "" {
		if !hasExisting || prevPayload.Credential == "" {
			return db.TeamProviderLogin{}, &InputError{errors.New("credential is required")}
		}
		cred = prevPayload.Credential
	}
	if len(cred) > 64*1024 {
		return db.TeamProviderLogin{}, &InputError{errors.New("credential too long")}
	}
	if strings.ContainsAny(cred, "\r\n") {
		return db.TeamProviderLogin{}, &InputError{errors.New("credential must not contain line breaks")}
	}

	baseURL := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if in.Kind == OrgKindGateway {
		if baseURL == "" {
			return db.TeamProviderLogin{}, &InputError{errors.New("baseUrl is required for gateway logins")}
		}
		u, err := url.Parse(baseURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return db.TeamProviderLogin{}, &InputError{errors.New("baseUrl must be an http(s) URL")}
		}
	}
	header := strings.TrimSpace(in.Header)
	if header != "" && strings.ContainsAny(header, " :\r\n") {
		return db.TeamProviderLogin{}, &InputError{errors.New("header must be a valid HTTP header name")}
	}

	hosts := make([]string, 0, len(in.Hosts))
	for _, h := range in.Hosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 && baseURL != "" {
		if u, err := url.Parse(baseURL); err == nil && u.Hostname() != "" {
			hosts = []string{strings.ToLower(u.Hostname())}
		}
	}

	seed := prevPayload.Seed
	if seed == "" {
		seed = id.Random(16)
	}
	payload := OrgProviderPayload{
		Credential: cred,
		BaseURL:    baseURL,
		Header:     header,
		Hosts:      hosts,
		Seed:       seed,
	}
	if _, err := deliverOrgProvider(provider, in.Kind, payload); err != nil {
		return db.TeamProviderLogin{}, &InputError{err}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return db.TeamProviderLogin{}, err
	}
	enc, err := s.Box.Seal(raw, TeamProviderAAD(teamID, provider))
	if err != nil {
		return db.TeamProviderLogin{}, err
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = defaultOrgLabel(in.Kind, cred, baseURL)
	}
	enabled := int64(0)
	if in.Enabled {
		enabled = 1
	}
	now := s.now().Unix()
	row := db.TeamProviderLogin{
		TeamID:           teamID,
		Provider:         provider,
		Kind:             in.Kind,
		Label:            label,
		EncryptedPayload: enc,
		Enabled:          enabled,
		UpdatedBy:        sql.NullString{String: actorID, Valid: actorID != ""},
		UpdatedAt:        now,
	}
	if err := s.Store.UpsertTeamProviderLogin(ctx, db.UpsertTeamProviderLoginParams(row)); err != nil {
		return db.TeamProviderLogin{}, err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: actorID, Action: audit.TeamProviderPut, Target: teamID + "/" + provider,
		Details: map[string]any{"teamId": teamID, "provider": provider, "kind": in.Kind, "enabled": in.Enabled},
	})
	s.teamChanged(ctx, teamID, provider)
	return row, nil
}

// DeleteTeamLogin removes a team's API credential for provider.
func (s *Service) DeleteTeamLogin(ctx context.Context, actorID, teamID, provider string, allowTestHarness bool) error {
	if !ValidOrgProvider(provider, allowTestHarness) {
		return ErrUnknownProvider
	}
	n, err := s.Store.DeleteTeamProviderLogin(ctx, db.DeleteTeamProviderLoginParams{TeamID: teamID, Provider: provider})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotConnected
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: actorID, Action: audit.TeamProviderDelete, Target: teamID + "/" + provider,
		Details: map[string]any{"teamId": teamID, "provider": provider},
	})
	s.teamChanged(ctx, teamID, provider)
	return nil
}

func (s *Service) teamChanged(ctx context.Context, teamID, provider string) {
	if s.Invalidate != nil {
		s.Invalidate()
	}
	if s.Restart == nil {
		return
	}
	agents, err := s.Store.ListAgentsByTeam(ctx, teamID)
	if err != nil {
		return
	}
	for _, ag := range agents {
		if provider == "" || ag.Harness == provider {
			s.Restart(ag.ID)
		}
	}
}

func (s *Service) openTeam(l db.TeamProviderLogin) (OrgProviderPayload, error) {
	b, err := s.Box.Open(l.EncryptedPayload, TeamProviderAAD(l.TeamID, l.Provider))
	if err != nil {
		return OrgProviderPayload{}, err
	}
	var p OrgProviderPayload
	if err := json.Unmarshal(b, &p); err != nil {
		return OrgProviderPayload{}, fmt.Errorf("decode team provider payload: %w", err)
	}
	if p.Seed == "" {
		p.Seed = id.Random(16)
	}
	return p, nil
}
