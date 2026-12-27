package clis

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

const (
	oauthFlowTTL        = 10 * time.Minute
	oauthRefreshHorizon = 10 * time.Minute
	oidcCacheTTL        = 15 * time.Minute
)

// OAuthEndpoints are the resolved OAuth2/OIDC endpoint URLs for a CLI tool.
type OAuthEndpoints struct {
	AuthorizeURL  string
	TokenURL      string
	DeviceAuthURL string
	UserinfoURL   string
}

type oidcDiscoveryDoc struct {
	AuthorizationEndpoint       string `json:"authorization_endpoint"`
	TokenEndpoint               string `json:"token_endpoint"`
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
	UserinfoEndpoint            string `json:"userinfo_endpoint"`
}

type cachedOIDC struct {
	doc oidcDiscoveryDoc
	at  time.Time
}

type pendingAuthCode struct {
	userID       string
	toolID       string
	codeVerifier string
	redirectURI  string
	expiresAt    time.Time
}

type pendingDeviceFlow struct {
	id         string
	userID     string
	toolID     string
	deviceCode string
	interval   int
	expiresAt  time.Time
}

// DeviceFlowStart is returned when initiating an OAuth2 Device Authorization flow.
type DeviceFlowStart struct {
	FlowID                  string `json:"flowId"`
	UserCode                string `json:"userCode"`
	VerificationURI         string `json:"verificationUri"`
	VerificationURIComplete string `json:"verificationUriComplete,omitempty"`
	ExpiresIn               int    `json:"expiresIn"`
	Interval                int    `json:"interval"`
}

// DeviceFlowPoll is returned when polling a pending device authorization flow.
type DeviceFlowPoll struct {
	Status   string `json:"status"` // pending | connected | expired | denied
	Label    string `json:"label,omitempty"`
	Interval int    `json:"interval,omitempty"`
	Message  string `json:"message,omitempty"`
}

type oauthTokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	TokenType        string `json:"token_type"`
	Scope            string `json:"scope"`
	ExpiresIn        int64  `json:"expires_in"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (s *Service) resolveOAuthEndpoints(ctx context.Context, ownerID string, cfg OAuth2Config) (OAuthEndpoints, error) {
	ep := OAuthEndpoints{
		AuthorizeURL:  cfg.AuthorizeURL,
		TokenURL:      cfg.TokenURL,
		DeviceAuthURL: cfg.DeviceAuthURL,
		UserinfoURL:   cfg.UserinfoURL,
	}
	if cfg.Issuer == "" {
		return ep, nil
	}
	doc, err := s.discoverOIDC(ctx, ownerID, cfg.Issuer)
	if err != nil {
		// If explicit URLs are present, fall back to them; otherwise fail.
		if ep.TokenURL == "" || (cfg.Flow != OAuthFlowDevice && ep.AuthorizeURL == "") || (cfg.Flow == OAuthFlowDevice && ep.DeviceAuthURL == "") {
			return ep, fmt.Errorf("OIDC discovery for %s: %w", cfg.Issuer, err)
		}
		return ep, nil
	}
	if ep.AuthorizeURL == "" {
		ep.AuthorizeURL = doc.AuthorizationEndpoint
	}
	if ep.TokenURL == "" {
		ep.TokenURL = doc.TokenEndpoint
	}
	if ep.DeviceAuthURL == "" {
		ep.DeviceAuthURL = doc.DeviceAuthorizationEndpoint
	}
	if ep.UserinfoURL == "" {
		ep.UserinfoURL = doc.UserinfoEndpoint
	}
	return ep, nil
}

func (s *Service) discoverOIDC(ctx context.Context, ownerID, issuer string) (oidcDiscoveryDoc, error) {
	base := strings.TrimRight(issuer, "/")
	s.mu.Lock()
	if s.oidcCache == nil {
		s.oidcCache = map[string]cachedOIDC{}
	}
	if c, ok := s.oidcCache[base]; ok && s.now().Sub(c.at) < oidcCacheTTL {
		s.mu.Unlock()
		return c.doc, nil
	}
	s.mu.Unlock()

	wellKnown := base + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wellKnown, nil)
	if err != nil {
		return oidcDiscoveryDoc{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.clientForOwner(ownerID).Do(req)
	if err != nil {
		return oidcDiscoveryDoc{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return oidcDiscoveryDoc{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return oidcDiscoveryDoc{}, fmt.Errorf("HTTP %d from %s", resp.StatusCode, wellKnown)
	}
	var doc oidcDiscoveryDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return oidcDiscoveryDoc{}, err
	}
	s.mu.Lock()
	s.oidcCache[base] = cachedOIDC{doc: doc, at: s.now()}
	s.mu.Unlock()
	return doc, nil
}

func randomBase64URL(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Service) oauthClientSecret(row db.CliTool) (string, error) {
	if len(row.OauthClientSecretCiphertext) == 0 {
		return "", nil
	}
	b, err := s.Box.Open(row.OauthClientSecretCiphertext, oauthSecretAAD(row.ID))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// StartOAuthAuthCode starts an OAuth2 Authorization Code + PKCE (S256) flow.
func (s *Service) StartOAuthAuthCode(ctx context.Context, userID string, userRoles []string, toolID, redirectURI string) (string, error) {
	row, cfg, err := s.loadAllowedTool(ctx, userID, userRoles, toolID)
	if err != nil {
		return "", err
	}
	cfg = cfg.ForMode(AuthModeOAuth2)
	if cfg.Auth.Mode != AuthModeOAuth2 || cfg.Auth.OAuth == nil {
		return "", fmt.Errorf("%w: tool does not use OAuth2 authentication", ErrValidation)
	}
	if cfg.Auth.OAuth.Flow == OAuthFlowDevice {
		return "", fmt.Errorf("%w: tool uses OAuth2 device flow, not browser redirect", ErrValidation)
	}
	ep, err := s.resolveOAuthEndpoints(ctx, row.OwnerID, *cfg.Auth.OAuth)
	if err != nil {
		return "", err
	}
	if ep.AuthorizeURL == "" || ep.TokenURL == "" {
		return "", fmt.Errorf("%w: OAuth2 authorize and token endpoints could not be resolved", ErrValidation)
	}

	state := randomBase64URL(24)
	verifier := randomBase64URL(32)
	u, err := url.Parse(ep.AuthorizeURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.Auth.OAuth.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", pkceS256(verifier))
	q.Set("code_challenge_method", "S256")
	if len(cfg.Auth.OAuth.Scopes) > 0 {
		q.Set("scope", strings.Join(cfg.Auth.OAuth.Scopes, " "))
	}
	u.RawQuery = q.Encode()

	s.mu.Lock()
	if s.oauthStates == nil {
		s.oauthStates = map[string]pendingAuthCode{}
	}
	s.pruneOAuthLocked()
	s.oauthStates[state] = pendingAuthCode{
		userID:       userID,
		toolID:       row.ID,
		codeVerifier: verifier,
		redirectURI:  redirectURI,
		expiresAt:    s.now().Add(oauthFlowTTL),
	}
	s.mu.Unlock()
	return u.String(), nil
}

// FinishOAuthAuthCode validates state, exchanges code for tokens, and stores the credential.
func (s *Service) FinishOAuthAuthCode(ctx context.Context, userID, state, code string) (toolID, label string, err error) {
	if strings.TrimSpace(state) == "" || strings.TrimSpace(code) == "" {
		return "", "", fmt.Errorf("%w: missing OAuth code or state", ErrValidation)
	}
	s.mu.Lock()
	p, ok := s.oauthStates[state]
	if ok {
		delete(s.oauthStates, state)
	}
	s.mu.Unlock()
	if !ok || s.now().After(p.expiresAt) {
		return "", "", ErrFlowNotFound
	}
	if userID != "" && p.userID != userID {
		return "", "", ErrFlowNotFound
	}

	row, err := s.Store.GetCLITool(ctx, p.toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	cfg, _, err := ParseToolConfig(row)
	cfg = cfg.ForMode(AuthModeOAuth2)
	if err != nil || cfg.Auth.OAuth == nil {
		return "", "", fmt.Errorf("%w: tool OAuth2 config unavailable", ErrValidation)
	}
	ep, err := s.resolveOAuthEndpoints(ctx, row.OwnerID, *cfg.Auth.OAuth)
	if err != nil {
		return "", "", err
	}
	secret, err := s.oauthClientSecret(row)
	if err != nil {
		return "", "", err
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {cfg.Auth.OAuth.ClientID},
		"code":          {code},
		"redirect_uri":  {p.redirectURI},
		"code_verifier": {p.codeVerifier},
	}
	if secret != "" {
		form.Set("client_secret", secret)
	}
	tok, err := s.postOAuthToken(ctx, row.OwnerID, ep.TokenURL, form)
	if err != nil {
		return "", "", err
	}
	label = s.resolveOAuthLabel(ctx, row.OwnerID, ep.UserinfoURL, cfg.Auth.OAuth.LabelJSONPath, tok.AccessToken)
	if err := s.saveOAuthCredential(ctx, p.userID, row, tok, label); err != nil {
		return "", "", err
	}
	return row.ID, label, nil
}

// StartOAuthDeviceFlow initiates an OAuth2 Device Authorization flow (RFC 8628).
func (s *Service) StartOAuthDeviceFlow(ctx context.Context, userID string, userRoles []string, toolID string) (DeviceFlowStart, error) {
	row, cfg, err := s.loadAllowedTool(ctx, userID, userRoles, toolID)
	if err != nil {
		return DeviceFlowStart{}, err
	}
	cfg = cfg.ForMode(AuthModeOAuth2)
	if cfg.Auth.Mode != AuthModeOAuth2 || cfg.Auth.OAuth == nil {
		return DeviceFlowStart{}, fmt.Errorf("%w: tool does not use OAuth2 authentication", ErrValidation)
	}
	ep, err := s.resolveOAuthEndpoints(ctx, row.OwnerID, *cfg.Auth.OAuth)
	if err != nil {
		return DeviceFlowStart{}, err
	}
	if ep.DeviceAuthURL == "" || ep.TokenURL == "" {
		return DeviceFlowStart{}, fmt.Errorf("%w: OAuth2 device_authorization_endpoint and token_endpoint are required", ErrValidation)
	}

	form := url.Values{"client_id": {cfg.Auth.OAuth.ClientID}}
	if len(cfg.Auth.OAuth.Scopes) > 0 {
		form.Set("scope", strings.Join(cfg.Auth.OAuth.Scopes, " "))
	}
	secret, err := s.oauthClientSecret(row)
	if err != nil {
		return DeviceFlowStart{}, err
	}
	if secret != "" {
		form.Set("client_secret", secret)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.DeviceAuthURL, strings.NewReader(form.Encode()))
	if err != nil {
		return DeviceFlowStart{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.clientForOwner(row.OwnerID).Do(req)
	if err != nil {
		return DeviceFlowStart{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil {
		return DeviceFlowStart{}, err
	}
	if resp.StatusCode >= 400 {
		return DeviceFlowStart{}, fmt.Errorf("device authorization failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var dr struct {
		DeviceCode              string `json:"device_code"`
		UserCode                string `json:"user_code"`
		VerificationURI         string `json:"verification_uri"`
		VerificationURIComplete string `json:"verification_uri_complete"`
		ExpiresIn               int    `json:"expires_in"`
		Interval                int    `json:"interval"`
	}
	if err := json.Unmarshal(body, &dr); err != nil {
		return DeviceFlowStart{}, fmt.Errorf("parse device authorization response: %w", err)
	}
	if dr.DeviceCode == "" || dr.UserCode == "" || dr.VerificationURI == "" {
		return DeviceFlowStart{}, errors.New("device authorization response missing required fields")
	}
	if dr.ExpiresIn <= 0 {
		dr.ExpiresIn = 600
	}
	if dr.Interval <= 0 {
		dr.Interval = 5
	}

	flowID := id.New("clidev")
	s.mu.Lock()
	if s.deviceFlows == nil {
		s.deviceFlows = map[string]pendingDeviceFlow{}
	}
	s.pruneOAuthLocked()
	s.deviceFlows[flowID] = pendingDeviceFlow{
		id:         flowID,
		userID:     userID,
		toolID:     row.ID,
		deviceCode: dr.DeviceCode,
		interval:   dr.Interval,
		expiresAt:  s.now().Add(time.Duration(dr.ExpiresIn) * time.Second),
	}
	s.mu.Unlock()

	return DeviceFlowStart{
		FlowID:                  flowID,
		UserCode:                dr.UserCode,
		VerificationURI:         dr.VerificationURI,
		VerificationURIComplete: dr.VerificationURIComplete,
		ExpiresIn:               dr.ExpiresIn,
		Interval:                dr.Interval,
	}, nil
}

// PollOAuthDeviceFlow polls the token endpoint for a pending device flow.
func (s *Service) PollOAuthDeviceFlow(ctx context.Context, userID, toolID, flowID string) (DeviceFlowPoll, error) {
	s.mu.Lock()
	df, ok := s.deviceFlows[flowID]
	s.mu.Unlock()
	if !ok || df.userID != userID || df.toolID != toolID {
		return DeviceFlowPoll{}, ErrFlowNotFound
	}
	if s.now().After(df.expiresAt) {
		s.mu.Lock()
		delete(s.deviceFlows, flowID)
		s.mu.Unlock()
		return DeviceFlowPoll{Status: "expired", Message: "Device code expired; start again."}, nil
	}

	row, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceFlowPoll{}, ErrNotFound
	}
	if err != nil {
		return DeviceFlowPoll{}, err
	}
	cfg, _, err := ParseToolConfig(row)
	cfg = cfg.ForMode(AuthModeOAuth2)
	if err != nil || cfg.Auth.OAuth == nil {
		return DeviceFlowPoll{}, fmt.Errorf("%w: tool OAuth2 config unavailable", ErrValidation)
	}
	ep, err := s.resolveOAuthEndpoints(ctx, row.OwnerID, *cfg.Auth.OAuth)
	if err != nil {
		return DeviceFlowPoll{}, err
	}
	secret, err := s.oauthClientSecret(row)
	if err != nil {
		return DeviceFlowPoll{}, err
	}

	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"client_id":   {cfg.Auth.OAuth.ClientID},
		"device_code": {df.deviceCode},
	}
	if secret != "" {
		form.Set("client_secret", secret)
	}
	tok, err := s.postOAuthTokenRaw(ctx, row.OwnerID, ep.TokenURL, form)
	if err != nil {
		return DeviceFlowPoll{}, err
	}
	switch tok.Error {
	case "authorization_pending":
		return DeviceFlowPoll{Status: "pending", Interval: df.interval}, nil
	case "slow_down":
		df.interval += 5
		s.mu.Lock()
		if cur, exists := s.deviceFlows[flowID]; exists {
			cur.interval = df.interval
			s.deviceFlows[flowID] = cur
		}
		s.mu.Unlock()
		return DeviceFlowPoll{Status: "pending", Interval: df.interval}, nil
	case "expired_token":
		s.mu.Lock()
		delete(s.deviceFlows, flowID)
		s.mu.Unlock()
		return DeviceFlowPoll{Status: "expired", Message: "Device code expired; start again."}, nil
	case "access_denied":
		s.mu.Lock()
		delete(s.deviceFlows, flowID)
		s.mu.Unlock()
		return DeviceFlowPoll{Status: "denied", Message: "Authorization was denied."}, nil
	case "":
		if tok.AccessToken == "" {
			return DeviceFlowPoll{}, errors.New("token endpoint returned no access_token")
		}
		s.mu.Lock()
		delete(s.deviceFlows, flowID)
		s.mu.Unlock()
		label := s.resolveOAuthLabel(ctx, row.OwnerID, ep.UserinfoURL, cfg.Auth.OAuth.LabelJSONPath, tok.AccessToken)
		if err := s.saveOAuthCredential(ctx, userID, row, tok, label); err != nil {
			return DeviceFlowPoll{}, err
		}
		return DeviceFlowPoll{Status: "connected", Label: label}, nil
	default:
		msg := tok.ErrorDescription
		if msg == "" {
			msg = tok.Error
		}
		return DeviceFlowPoll{}, fmt.Errorf("OAuth2 device token exchange failed: %s", msg)
	}
}

func (s *Service) postOAuthToken(ctx context.Context, ownerID, tokenURL string, form url.Values) (oauthTokenResponse, error) {
	tok, err := s.postOAuthTokenRaw(ctx, ownerID, tokenURL, form)
	if err != nil {
		return oauthTokenResponse{}, err
	}
	if tok.Error != "" {
		msg := tok.ErrorDescription
		if msg == "" {
			msg = tok.Error
		}
		return oauthTokenResponse{}, fmt.Errorf("OAuth2 error (%s): %s", tok.Error, msg)
	}
	if tok.AccessToken == "" {
		return oauthTokenResponse{}, errors.New("OAuth2 token endpoint returned an empty access_token")
	}
	return tok, nil
}

func (s *Service) postOAuthTokenRaw(ctx context.Context, ownerID, tokenURL string, form url.Values) (oauthTokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthTokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := s.clientForOwner(ownerID).Do(req)
	if err != nil {
		return oauthTokenResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return oauthTokenResponse{}, err
	}
	var tok oauthTokenResponse
	if err := json.Unmarshal(body, &tok); err != nil {
		if resp.StatusCode >= 400 {
			return oauthTokenResponse{}, fmt.Errorf("token endpoint returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return oauthTokenResponse{}, fmt.Errorf("parse token response: %w", err)
	}
	if resp.StatusCode >= 400 && tok.Error == "" {
		tok.Error = fmt.Sprintf("http_%d", resp.StatusCode)
		tok.ErrorDescription = strings.TrimSpace(string(body))
	}
	return tok, nil
}

func (s *Service) resolveOAuthLabel(ctx context.Context, ownerID, userinfoURL, labelPath, accessToken string) string {
	if userinfoURL == "" || accessToken == "" {
		return "OAuth2 connected"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userinfoURL, nil)
	if err != nil {
		return "OAuth2 connected"
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := s.clientForOwner(ownerID).Do(req)
	if err != nil {
		return "OAuth2 connected"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "OAuth2 connected"
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil {
		return "OAuth2 connected"
	}
	for _, p := range []string{labelPath, "email", "preferred_username", "login", "name", "sub"} {
		if v := JSONPathString(body, p); v != "" {
			return v
		}
	}
	return "OAuth2 connected"
}

func (s *Service) saveOAuthCredential(ctx context.Context, userID string, row db.CliTool, tok oauthTokenResponse, label string) error {
	now := s.now().Unix()
	var expiresAt int64
	if tok.ExpiresIn > 0 {
		expiresAt = now + tok.ExpiresIn
	}
	payload := OAuth2Payload{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		TokenType:    tok.TokenType,
		Scope:        tok.Scope,
		ExpiresAt:    expiresAt,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	credID := id.New("clicred")
	ct, err := s.Box.Seal(raw, userCredAAD(credID))
	if err != nil {
		return err
	}
	if err := s.Store.UpsertUserCLICredential(ctx, db.UpsertUserCLICredentialParams{
		ID: credID, UserID: userID, CliToolID: row.ID, Mode: AuthModeOAuth2,
		Ciphertext: ct, Label: label, ExpiresAt: expiresAt, RefreshError: "",
		CreatedAt: now, UpdatedAt: now, LastUsedAt: 0,
	}); err != nil {
		return err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: userID, Action: audit.CLICredConnect, Target: row.Slug,
		Details: map[string]any{"mode": AuthModeOAuth2, "label": label},
	})
	s.changed(ctx, userID)
	return nil
}

// refreshOAuthCredential refreshes one expiring OAuth2 credential with a per-credential lock.
func (s *Service) refreshOAuthCredential(ctx context.Context, cred db.UserCliCredential, tool db.CliTool) (OAuth2Payload, bool, error) {
	unlock := s.lock(cred.ID)
	defer unlock()

	// Re-read in case another goroutine already refreshed it.
	latest, err := s.Store.GetUserCLICredentialByID(ctx, cred.ID)
	if err != nil {
		return OAuth2Payload{}, false, err
	}
	raw, err := s.Box.Open(latest.Ciphertext, userCredAAD(latest.ID))
	if err != nil {
		return OAuth2Payload{}, false, err
	}
	var payload OAuth2Payload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return OAuth2Payload{}, false, err
	}
	if latest.ExpiresAt == 0 || time.Unix(latest.ExpiresAt, 0).After(s.now().Add(oauthRefreshHorizon)) {
		return payload, false, nil
	}
	if payload.RefreshToken == "" {
		return payload, false, nil
	}

	cfg, _, err := ParseToolConfig(tool)
	cfg = cfg.ForMode(AuthModeOAuth2)
	if err != nil || cfg.Auth.OAuth == nil {
		return payload, false, nil
	}
	ep, err := s.resolveOAuthEndpoints(ctx, tool.OwnerID, *cfg.Auth.OAuth)
	if err != nil || ep.TokenURL == "" {
		return payload, false, err
	}
	secret, err := s.oauthClientSecret(tool)
	if err != nil {
		return payload, false, err
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {cfg.Auth.OAuth.ClientID},
		"refresh_token": {payload.RefreshToken},
	}
	if secret != "" {
		form.Set("client_secret", secret)
	}
	tok, err := s.postOAuthTokenRaw(ctx, tool.OwnerID, ep.TokenURL, form)
	if err != nil {
		return payload, false, err
	}
	now := s.now().Unix()
	if tok.Error != "" {
		msg := tok.ErrorDescription
		if msg == "" {
			msg = tok.Error
		}
		_ = s.Store.SetUserCLICredentialRefreshError(ctx, db.SetUserCLICredentialRefreshErrorParams{
			RefreshError: msg, UpdatedAt: now, ID: latest.ID,
		})
		s.Audit.Record(ctx, audit.Entry{
			UserID: latest.UserID, Action: audit.CLICredRefreshError, Target: tool.Slug,
			Details: map[string]any{"error": msg},
		})
		return payload, false, fmt.Errorf("refresh %s: %s", tool.Slug, msg)
	}
	if tok.AccessToken == "" {
		return payload, false, errors.New("refresh response returned empty access_token")
	}

	next := OAuth2Payload{
		AccessToken:  tok.AccessToken,
		RefreshToken: tok.RefreshToken,
		TokenType:    tok.TokenType,
		Scope:        tok.Scope,
	}
	if next.RefreshToken == "" {
		next.RefreshToken = payload.RefreshToken
	}
	if next.TokenType == "" {
		next.TokenType = payload.TokenType
	}
	if tok.ExpiresIn > 0 {
		next.ExpiresAt = now + tok.ExpiresIn
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return next, false, err
	}
	ct, err := s.Box.Seal(encoded, userCredAAD(latest.ID))
	if err != nil {
		return next, false, err
	}
	n, err := s.Store.RefreshUserCLICredential(ctx, db.RefreshUserCLICredentialParams{
		Ciphertext:    ct,
		Label:         latest.Label,
		ExpiresAt:     next.ExpiresAt,
		UpdatedAt:     now,
		ID:            latest.ID,
		PrevUpdatedAt: latest.UpdatedAt,
	})
	if err != nil {
		return next, false, err
	}
	return next, n > 0, nil
}

// RefreshDue refreshes all OAuth2 CLI credentials expiring within oauthRefreshHorizon.
func (s *Service) RefreshDue(ctx context.Context) {
	cutoff := s.now().Add(oauthRefreshHorizon).Unix()
	creds, err := s.Store.ListRefreshableUserCLICredentials(ctx, cutoff)
	if err != nil {
		s.log().Warn("clis: list refreshable credentials", "err", err)
		return
	}
	changed := false
	for _, c := range creds {
		tool, err := s.Store.GetCLITool(ctx, c.CliToolID)
		if err != nil {
			continue
		}
		_, updated, err := s.refreshOAuthCredential(ctx, c, tool)
		changed = changed || updated
		if err != nil {
			s.log().Warn("clis: refresh oauth credential", "tool", tool.Slug, "user", c.UserID, "err", err)
		}
	}
	// Invalidation synchronously rebuilds egress, which can itself refresh a
	// credential. Only the background sweep should trigger that rebuild.
	if changed && s.Invalidate != nil {
		s.Invalidate()
	}
}

func (s *Service) pruneOAuthLocked() {
	now := s.now()
	for k, v := range s.oauthStates {
		if now.After(v.expiresAt) {
			delete(s.oauthStates, k)
		}
	}
	for k, v := range s.deviceFlows {
		if now.After(v.expiresAt) {
			delete(s.deviceFlows, k)
		}
	}
}
