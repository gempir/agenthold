package clis

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/egress"
	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/secrets"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

// ToolInput is the create/update payload for an admin-managed CLI tool.
type ToolInput struct {
	Slug              string
	Name              string
	Description       string
	Config            ToolConfig
	OAuthClientSecret *string // nil: keep existing on update; "": clear; non-empty: set
	AllowedRoles      []string
	Enabled           *bool
}

// Service manages CLI tool definitions, user/org credentials, egress injection,
// sandbox file delivery, and background OAuth2 token refresh.
type Service struct {
	Store *store.Store
	Box   *secrets.Box
	Audit *audit.Log
	// HTTP calls external endpoints (verify URLs, OAuth2 token/userinfo endpoints).
	// Must not go through the sandbox egress proxy.
	HTTP *http.Client
	Log  *slog.Logger
	Now  func() time.Time
	// Invalidate drops cached egress proxy injections.
	Invalidate func()
	// PushAgentFiles pushes updated CLI files to running sandboxes of userID
	// ("" means all running sandboxes, e.g. after admin tool updates).
	PushAgentFiles func(ctx context.Context, userID string)
	// RefreshInterval controls how often expiring OAuth2 credentials are refreshed.
	RefreshInterval time.Duration

	mu          sync.Mutex
	locks       map[string]*sync.Mutex
	oauthStates map[string]pendingAuthCode
	deviceFlows map[string]pendingDeviceFlow
	oidcCache   map[string]cachedOIDC
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (s *Service) lock(key string) func() {
	s.mu.Lock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	l := s.locks[key]
	if l == nil {
		l = &sync.Mutex{}
		s.locks[key] = l
	}
	s.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func oauthSecretAAD(toolID string) []byte { return []byte("cli-oauth-secret:" + toolID) }
func orgCredAAD(toolID string) []byte     { return []byte("cli-org-cred:" + toolID) }
func userCredAAD(credID string) []byte    { return []byte("cli-user-cred:" + credID) }

func (s *Service) changed(ctx context.Context, userID string) {
	if s.Invalidate != nil {
		s.Invalidate()
	}
	if s.PushAgentFiles != nil {
		go s.PushAgentFiles(context.WithoutCancel(ctx), userID)
	}
}

// Run periodically refreshes expiring OAuth2 CLI credentials until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	interval := s.RefreshInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.RefreshDue(ctx)
		}
	}
}

// ListTools returns all CLI tools (admin view).
func (s *Service) ListTools(ctx context.Context) ([]ToolSummary, error) {
	rows, err := s.Store.ListCLITools(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ToolSummary, 0, len(rows))
	for _, r := range rows {
		sum, err := s.summarizeTool(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	return out, nil
}

// GetTool returns one CLI tool by ID.
func (s *Service) GetTool(ctx context.Context, toolID string) (ToolSummary, error) {
	r, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return ToolSummary{}, ErrNotFound
	}
	if err != nil {
		return ToolSummary{}, err
	}
	return s.summarizeTool(ctx, r)
}

func (s *Service) summarizeTool(ctx context.Context, r db.CliTool) (ToolSummary, error) {
	cfg, roles, err := ParseToolConfig(r)
	if err != nil {
		return ToolSummary{}, err
	}
	cnt, err := s.Store.CountUserCLICredentialsByTool(ctx, r.ID)
	if err != nil {
		return ToolSummary{}, err
	}
	return ToolSummary{
		Row:              r,
		Config:           cfg,
		AllowedRoles:     roles,
		HasClientSecret:  len(r.OauthClientSecretCiphertext) > 0,
		HasOrgCredential: len(r.OrgCredentialCiphertext) > 0,
		ConnectedUsers:   cnt,
	}, nil
}

// CreateTool creates a new CLI tool definition.
func (s *Service) CreateTool(ctx context.Context, userID string, in ToolInput) (ToolSummary, error) {
	roles := in.AllowedRoles
	if err := ValidateTool(&in.Slug, &in.Name, &in.Description, &in.Config, &roles); err != nil {
		return ToolSummary{}, err
	}
	toolID := id.New("cli")
	cfgJSON, err := json.Marshal(in.Config)
	if err != nil {
		return ToolSummary{}, err
	}
	rolesJSON, _ := json.Marshal(roles)
	enabled := int64(1)
	if in.Enabled != nil && !*in.Enabled {
		enabled = 0
	}
	oauthSecretCT := []byte{}
	if in.OAuthClientSecret != nil && strings.TrimSpace(*in.OAuthClientSecret) != "" {
		oauthSecretCT, err = s.Box.Seal([]byte(strings.TrimSpace(*in.OAuthClientSecret)), oauthSecretAAD(toolID))
		if err != nil {
			return ToolSummary{}, err
		}
	}
	now := s.now().Unix()
	err = s.Store.Tx(ctx, func(q *db.Queries) error {
		if _, err := q.GetCLIToolBySlug(ctx, in.Slug); err == nil {
			return ErrSlugTaken
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return q.CreateCLITool(ctx, db.CreateCLIToolParams{
			ID:                          toolID,
			Slug:                        in.Slug,
			Name:                        in.Name,
			Description:                 in.Description,
			ConfigJson:                  string(cfgJSON),
			OauthClientSecretCiphertext: oauthSecretCT,
			OrgCredentialCiphertext:     []byte{},
			OrgCredentialLabel:          "",
			AllowedRolesJson:            string(rolesJSON),
			Enabled:                     enabled,
			CreatedBy:                   userID,
			CreatedAt:                   now,
			UpdatedAt:                   now,
		})
	})
	if err != nil {
		return ToolSummary{}, err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: userID, Action: audit.CLIToolCreate, Target: in.Slug,
		Details: map[string]any{"id": toolID, "authMode": in.Config.Auth.Mode},
	})
	s.changed(ctx, "")
	return s.GetTool(ctx, toolID)
}

// UpdateTool updates an existing CLI tool definition.
func (s *Service) UpdateTool(ctx context.Context, userID, toolID string, in ToolInput) (ToolSummary, error) {
	roles := in.AllowedRoles
	if err := ValidateTool(&in.Slug, &in.Name, &in.Description, &in.Config, &roles); err != nil {
		return ToolSummary{}, err
	}
	cfgJSON, err := json.Marshal(in.Config)
	if err != nil {
		return ToolSummary{}, err
	}
	rolesJSON, _ := json.Marshal(roles)
	now := s.now().Unix()
	err = s.Store.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetCLITool(ctx, toolID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if other, err := q.GetCLIToolBySlug(ctx, in.Slug); err == nil && other.ID != toolID {
			return ErrSlugTaken
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		oauthSecretCT := cur.OauthClientSecretCiphertext
		if oauthSecretCT == nil {
			oauthSecretCT = []byte{}
		}
		if in.OAuthClientSecret != nil {
			trimmed := strings.TrimSpace(*in.OAuthClientSecret)
			if trimmed == "" {
				oauthSecretCT = []byte{}
			} else {
				oauthSecretCT, err = s.Box.Seal([]byte(trimmed), oauthSecretAAD(toolID))
				if err != nil {
					return err
				}
			}
		}
		enabled := cur.Enabled
		if in.Enabled != nil {
			if *in.Enabled {
				enabled = 1
			} else {
				enabled = 0
			}
		}
		return q.UpdateCLITool(ctx, db.UpdateCLIToolParams{
			Slug:                        in.Slug,
			Name:                        in.Name,
			Description:                 in.Description,
			ConfigJson:                  string(cfgJSON),
			OauthClientSecretCiphertext: oauthSecretCT,
			AllowedRolesJson:            string(rolesJSON),
			Enabled:                     enabled,
			UpdatedAt:                   now,
			ID:                          toolID,
		})
	})
	if err != nil {
		return ToolSummary{}, err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: userID, Action: audit.CLIToolUpdate, Target: in.Slug,
		Details: map[string]any{"id": toolID, "authMode": in.Config.Auth.Mode},
	})
	s.changed(ctx, "")
	return s.GetTool(ctx, toolID)
}

// DeleteTool removes a CLI tool and all associated user credentials.
func (s *Service) DeleteTool(ctx context.Context, userID, toolID string) error {
	row, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	n, err := s.Store.DeleteCLITool(ctx, toolID)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	s.Audit.Record(ctx, audit.Entry{UserID: userID, Action: audit.CLIToolDelete, Target: row.Slug})
	s.changed(ctx, "")
	return nil
}

// SetOrgCredential stores a shared org-fallback token credential for toolID.
func (s *Service) SetOrgCredential(ctx context.Context, userID, toolID string, fields map[string]string) (ToolSummary, error) {
	row, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return ToolSummary{}, ErrNotFound
	}
	if err != nil {
		return ToolSummary{}, err
	}
	cfg, _, err := ParseToolConfig(row)
	if err != nil {
		return ToolSummary{}, err
	}
	if cfg.Auth.Mode != AuthModeToken {
		return ToolSummary{}, fmt.Errorf("%w: org fallback credentials are only supported for token auth mode", ErrValidation)
	}
	clean, label, err := s.validateAndVerifyTokenFields(ctx, row.Slug, cfg, fields)
	if err != nil {
		return ToolSummary{}, err
	}
	raw, err := json.Marshal(TokenPayload{Fields: clean})
	if err != nil {
		return ToolSummary{}, err
	}
	ct, err := s.Box.Seal(raw, orgCredAAD(toolID))
	if err != nil {
		return ToolSummary{}, err
	}
	if err := s.Store.SetCLIToolOrgCredential(ctx, db.SetCLIToolOrgCredentialParams{
		OrgCredentialCiphertext: ct,
		OrgCredentialLabel:      label,
		UpdatedAt:               s.now().Unix(),
		ID:                      toolID,
	}); err != nil {
		return ToolSummary{}, err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: userID, Action: audit.CLIToolOrgCredPut, Target: row.Slug,
		Details: map[string]any{"label": label},
	})
	s.changed(ctx, "")
	return s.GetTool(ctx, toolID)
}

// ClearOrgCredential removes the shared org-fallback credential from toolID.
func (s *Service) ClearOrgCredential(ctx context.Context, userID, toolID string) error {
	row, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := s.Store.SetCLIToolOrgCredential(ctx, db.SetCLIToolOrgCredentialParams{
		OrgCredentialCiphertext: []byte{},
		OrgCredentialLabel:      "",
		UpdatedAt:               s.now().Unix(),
		ID:                      toolID,
	}); err != nil {
		return err
	}
	s.Audit.Record(ctx, audit.Entry{UserID: userID, Action: audit.CLIToolOrgCredDel, Target: row.Slug})
	s.changed(ctx, "")
	return nil
}

// LayerRecipe combines apt packages and install scripts from all enabled CLI tools
// into one deterministic Firecracker layer recipe.
func (s *Service) LayerRecipe(ctx context.Context) (aptPackages []string, setupScript string, hasInstall bool, err error) {
	rows, err := s.Store.ListEnabledCLITools(ctx)
	if err != nil {
		return nil, "", false, err
	}
	seenPkg := map[string]bool{}
	var scriptParts []string
	for _, r := range rows {
		cfg, _, err := ParseToolConfig(r)
		if err != nil {
			continue
		}
		for _, p := range cfg.Install.AptPackages {
			if !seenPkg[p] {
				seenPkg[p] = true
				aptPackages = append(aptPackages, p)
			}
		}
		if sc := strings.TrimSpace(cfg.Install.Script); sc != "" {
			scriptParts = append(scriptParts, fmt.Sprintf("# --- CLI: %s (%s) ---\n%s", r.Name, r.Slug, sc))
		}
	}
	slices.Sort(aptPackages)
	if len(scriptParts) > 0 {
		setupScript = "set -euo pipefail\n\n" + strings.Join(scriptParts, "\n\n") + "\n"
	}
	hasInstall = len(aptPackages) > 0 || setupScript != ""
	return aptPackages, setupScript, hasInstall, nil
}

// ListForUser lists enabled CLI tools allowed for userRoles along with userID's connection state.
func (s *Service) ListForUser(ctx context.Context, userID string, userRoles []string) ([]UserToolStatus, error) {
	tools, err := s.Store.ListEnabledCLITools(ctx)
	if err != nil {
		return nil, err
	}
	creds, err := s.Store.ListUserCLICredentials(ctx, userID)
	if err != nil {
		return nil, err
	}
	byTool := make(map[string]db.UserCliCredential, len(creds))
	for _, c := range creds {
		byTool[c.CliToolID] = c
	}
	out := make([]UserToolStatus, 0, len(tools))
	for _, r := range tools {
		cfg, roles, err := ParseToolConfig(r)
		if err != nil {
			continue
		}
		if !RoleAllowed(userRoles, roles) {
			continue
		}
		sum := ToolSummary{
			Row:              r,
			Config:           cfg,
			AllowedRoles:     roles,
			HasClientSecret:  len(r.OauthClientSecretCiphertext) > 0,
			HasOrgCredential: len(r.OrgCredentialCiphertext) > 0,
		}
		hasOrg := cfg.Auth.AllowOrgFallback && len(r.OrgCredentialCiphertext) > 0
		st := UserToolStatus{
			Tool:             sum,
			Source:           CredSourceNone,
			InSandbox:        IsInSandbox(cfg),
			HasOrgFallback:   hasOrg,
			OrgFallbackLabel: r.OrgCredentialLabel,
		}
		if cfg.Auth.Mode == AuthModeNone {
			st.Connected = true
			st.Source = CredSourceNone
		} else if c, ok := byTool[r.ID]; ok {
			st.Connected = true
			st.Source = CredSourceUser
			st.Label = c.Label
			st.ExpiresAt = c.ExpiresAt
			st.LastUsedAt = c.LastUsedAt
			st.RefreshError = c.RefreshError
		} else if hasOrg {
			st.Connected = true
			st.Source = CredSourceOrgFallback
			st.Label = r.OrgCredentialLabel
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *Service) loadAllowedTool(ctx context.Context, toolID string, userRoles []string) (db.CliTool, ToolConfig, error) {
	row, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.CliTool{}, ToolConfig{}, ErrNotFound
	}
	if err != nil {
		return db.CliTool{}, ToolConfig{}, err
	}
	if row.Enabled == 0 {
		return db.CliTool{}, ToolConfig{}, ErrNotFound
	}
	cfg, roles, err := ParseToolConfig(row)
	if err != nil {
		return db.CliTool{}, ToolConfig{}, err
	}
	if !RoleAllowed(userRoles, roles) {
		return db.CliTool{}, ToolConfig{}, ErrNotAllowed
	}
	return row, cfg, nil
}

// ConnectToken validates, optionally verifies, encrypts, and stores a user's token credential.
func (s *Service) ConnectToken(ctx context.Context, userID string, userRoles []string, toolID string, fields map[string]string) (UserToolStatus, error) {
	row, cfg, err := s.loadAllowedTool(ctx, toolID, userRoles)
	if err != nil {
		return UserToolStatus{}, err
	}
	if cfg.Auth.Mode != AuthModeToken {
		return UserToolStatus{}, fmt.Errorf("%w: tool does not use token authentication", ErrValidation)
	}
	clean, label, err := s.validateAndVerifyTokenFields(ctx, row.Slug, cfg, fields)
	if err != nil {
		return UserToolStatus{}, err
	}
	raw, err := json.Marshal(TokenPayload{Fields: clean})
	if err != nil {
		return UserToolStatus{}, err
	}
	credID := id.New("clicred")
	ct, err := s.Box.Seal(raw, userCredAAD(credID))
	if err != nil {
		return UserToolStatus{}, err
	}
	now := s.now().Unix()
	if err := s.Store.UpsertUserCLICredential(ctx, db.UpsertUserCLICredentialParams{
		ID: credID, UserID: userID, CliToolID: row.ID, Mode: AuthModeToken,
		Ciphertext: ct, Label: label, ExpiresAt: 0, RefreshError: "",
		CreatedAt: now, UpdatedAt: now, LastUsedAt: 0,
	}); err != nil {
		return UserToolStatus{}, err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: userID, Action: audit.CLICredConnect, Target: row.Slug,
		Details: map[string]any{"mode": AuthModeToken, "label": label},
	})
	s.changed(ctx, userID)
	list, err := s.ListForUser(ctx, userID, userRoles)
	if err != nil {
		return UserToolStatus{}, err
	}
	for _, st := range list {
		if st.Tool.Row.ID == row.ID {
			return st, nil
		}
	}
	return UserToolStatus{}, ErrNotFound
}

// SaveCLILoginFiles encrypts and stores credential files captured from an interactive CLI login.
func (s *Service) SaveCLILoginFiles(ctx context.Context, userID string, userRoles []string, toolID string, files map[string][]byte, label string) (UserToolStatus, error) {
	row, cfg, err := s.loadAllowedTool(ctx, toolID, userRoles)
	if err != nil {
		return UserToolStatus{}, err
	}
	if cfg.Auth.Mode != AuthModeCLILogin {
		return UserToolStatus{}, fmt.Errorf("%w: tool does not use interactive CLI login", ErrValidation)
	}
	if len(files) == 0 {
		return UserToolStatus{}, fmt.Errorf("%w: login finished without writing any credential files", ErrValidation)
	}
	clean := make(map[string][]byte, len(files))
	var total int
	for p, data := range files {
		cp, err := CleanRelPath(p)
		if err != nil {
			return UserToolStatus{}, fmt.Errorf("%w: %w", ErrValidation, err)
		}
		if len(data) > MaxCapturedFileBytes {
			return UserToolStatus{}, fmt.Errorf("%w: captured file %s exceeds limit", ErrValidation, cp)
		}
		total += len(data)
		if total > MaxCapturedTotalBytes {
			return UserToolStatus{}, fmt.Errorf("%w: captured credentials exceed total size limit", ErrValidation)
		}
		clean[cp] = data
	}
	if strings.TrimSpace(label) == "" {
		label = fmt.Sprintf("Signed in (%d file%s)", len(clean), pluralS(len(clean)))
	}
	raw, err := json.Marshal(CLILoginPayload{Files: clean})
	if err != nil {
		return UserToolStatus{}, err
	}
	credID := id.New("clicred")
	ct, err := s.Box.Seal(raw, userCredAAD(credID))
	if err != nil {
		return UserToolStatus{}, err
	}
	now := s.now().Unix()
	if err := s.Store.UpsertUserCLICredential(ctx, db.UpsertUserCLICredentialParams{
		ID: credID, UserID: userID, CliToolID: row.ID, Mode: AuthModeCLILogin,
		Ciphertext: ct, Label: label, ExpiresAt: 0, RefreshError: "",
		CreatedAt: now, UpdatedAt: now, LastUsedAt: 0,
	}); err != nil {
		return UserToolStatus{}, err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: userID, Action: audit.CLICredConnect, Target: row.Slug,
		Details: map[string]any{"mode": AuthModeCLILogin, "files": len(clean)},
	})
	s.changed(ctx, userID)
	list, err := s.ListForUser(ctx, userID, userRoles)
	if err != nil {
		return UserToolStatus{}, err
	}
	for _, st := range list {
		if st.Tool.Row.ID == row.ID {
			return st, nil
		}
	}
	return UserToolStatus{}, ErrNotFound
}

// Disconnect removes a user's personal credential for toolID.
func (s *Service) Disconnect(ctx context.Context, userID, toolID string) error {
	row, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	n, err := s.Store.DeleteUserCLICredential(ctx, db.DeleteUserCLICredentialParams{
		UserID: userID, CliToolID: toolID,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrCredentialNotSet
	}
	s.Audit.Record(ctx, audit.Entry{UserID: userID, Action: audit.CLICredDisconnect, Target: row.Slug})
	s.changed(ctx, userID)
	return nil
}

func (s *Service) validateAndVerifyTokenFields(ctx context.Context, slug string, cfg ToolConfig, input map[string]string) (map[string]string, string, error) {
	clean := make(map[string]string, len(cfg.Auth.Fields))
	var firstSecret, firstNonSecret string
	for _, f := range cfg.Auth.Fields {
		v := strings.TrimSpace(input[f.Name])
		if v == "" {
			v = f.Default
		}
		if f.Required && v == "" {
			return nil, "", fmt.Errorf("%w: %s is required", ErrValidation, f.Label)
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return nil, "", fmt.Errorf("%w: %s must be single-line", ErrValidation, f.Label)
		}
		clean[f.Name] = v
		if f.Secret && firstSecret == "" && v != "" {
			firstSecret = v
		}
		if !f.Secret && firstNonSecret == "" && v != "" {
			firstNonSecret = v
		}
	}

	label := firstNonSecret
	if label == "" && firstSecret != "" {
		label = harness.Hint(firstSecret)
	}
	if label == "" {
		label = "Connected"
	}

	if cfg.Auth.Verify != nil && strings.TrimSpace(cfg.Auth.Verify.URL) != "" {
		vLabel, err := s.verifyTokenCredential(ctx, slug, cfg, clean)
		if err != nil {
			return nil, "", err
		}
		if vLabel != "" {
			label = vLabel
		}
	}
	return clean, label, nil
}

func (s *Service) verifyTokenCredential(ctx context.Context, slug string, cfg ToolConfig, fields map[string]string) (string, error) {
	v := cfg.Auth.Verify
	method := v.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, v.URL, nil)
	if err != nil {
		return "", fmt.Errorf("verify request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if cfg.Auth.Egress != nil {
		inj, err := buildTokenInjection("verify:"+slug, slug, cfg, fields)
		if err != nil {
			return "", err
		}
		// Seed placeholder header when using PlaceholderOnly so Apply swaps it.
		if inj.HeaderOnly && inj.Rule.Header != "" {
			req.Header.Set(inj.Rule.Header, "Bearer "+inj.Placeholder)
		} else if inj.Rule.Header == "" && inj.Placeholder != "" {
			req.Header.Set("Authorization", "Bearer "+inj.Placeholder)
		}
		applied, err := inj.Apply(req)
		if err != nil {
			return "", err
		}
		if !applied && inj.Value != "" {
			// Verification URL host may differ from egress host; apply Authorization directly.
			hdr := cfg.Auth.Egress.Header
			if hdr == "" {
				hdr = "Authorization"
			}
			val := "Bearer " + inj.Value
			if cfg.Auth.Egress.Template != "" {
				if rendered, rerr := RenderHeaderTemplate(cfg.Auth.Egress.Template, templateDataForFields(fields)); rerr == nil {
					val = rendered
				}
			}
			req.Header.Set(hdr, val)
		}
	}
	resp, err := s.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("verification request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return "", fmt.Errorf("%w: credentials were rejected (HTTP %d)", ErrValidation, resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("%w: verification returned HTTP %d", ErrValidation, resp.StatusCode)
	}
	if v.LabelJSONPath != "" {
		if extracted := JSONPathString(body, v.LabelJSONPath); extracted != "" {
			return extracted, nil
		}
	}
	return "", nil
}

func primaryTokenValue(fields map[string]string, specs []FieldSpec) string {
	for _, f := range specs {
		if f.Secret {
			if v := fields[f.Name]; v != "" {
				return v
			}
		}
	}
	if v := fields["token"]; v != "" {
		return v
	}
	for _, v := range fields {
		if v != "" {
			return v
		}
	}
	return ""
}

func templateDataForFields(fields map[string]string) map[string]string {
	m := make(map[string]string, len(fields)+2)
	for k, v := range fields {
		m[k] = v
	}
	if t, ok := fields["token"]; ok {
		m["Value"] = t
		m["value"] = t
	}
	return m
}

func buildTokenInjection(secretID, slug string, cfg ToolConfig, fields map[string]string) (secrets.Injection, error) {
	eg := cfg.Auth.Egress
	if eg == nil || len(eg.Hosts) == 0 {
		return secrets.Injection{}, errors.New("no egress hosts configured")
	}
	placeholder := Placeholder(slug, eg)
	primary := primaryTokenValue(fields, cfg.Auth.Fields)
	data := templateDataForFields(fields)
	if data["Value"] == "" {
		data["Value"] = primary
		data["value"] = primary
	}

	if eg.PlaceholderOnly {
		val := primary
		if eg.Template != "" {
			rendered, err := RenderHeaderTemplate(eg.Template, data)
			if err != nil {
				return secrets.Injection{}, err
			}
			val = rendered
		}
		return secrets.Injection{
			SecretID:     secretID,
			Rule:         secrets.Rule{Hosts: eg.Hosts, Header: eg.Header, Template: "{{.Value}}"},
			Value:        val,
			Placeholder:  placeholder,
			HeaderOnly:   eg.Header != "",
			PathPrefixes: eg.PathPrefixes,
		}, nil
	}

	rendered := primary
	if eg.Template != "" {
		var err error
		rendered, err = RenderHeaderTemplate(eg.Template, data)
		if err != nil {
			return secrets.Injection{}, err
		}
	}
	header := eg.Header
	if header == "" {
		header = "Authorization"
	}
	return secrets.Injection{
		SecretID:     secretID,
		Rule:         secrets.Rule{Hosts: eg.Hosts, Header: header, Template: "{{.Value}}"},
		Value:        rendered,
		Placeholder:  placeholder,
		PathPrefixes: eg.PathPrefixes,
	}, nil
}

func buildOAuthInjection(secretID, slug string, cfg ToolConfig, accessToken string) (secrets.Injection, error) {
	eg := cfg.Auth.Egress
	if eg == nil || len(eg.Hosts) == 0 {
		return secrets.Injection{}, errors.New("no egress hosts configured")
	}
	placeholder := Placeholder(slug, eg)
	if eg.PlaceholderOnly {
		val := accessToken
		if eg.Template != "" {
			rendered, err := RenderHeaderTemplate(eg.Template, map[string]string{"Value": accessToken, "value": accessToken, "token": accessToken})
			if err != nil {
				return secrets.Injection{}, err
			}
			val = rendered
		}
		return secrets.Injection{
			SecretID:     secretID,
			Rule:         secrets.Rule{Hosts: eg.Hosts, Header: eg.Header, Template: "{{.Value}}"},
			Value:        val,
			Placeholder:  placeholder,
			HeaderOnly:   eg.Header != "",
			PathPrefixes: eg.PathPrefixes,
		}, nil
	}
	tmpl := eg.Template
	if tmpl == "" {
		tmpl = "Bearer {{.Value}}"
	}
	rendered, err := RenderHeaderTemplate(tmpl, map[string]string{"Value": accessToken, "value": accessToken, "token": accessToken})
	if err != nil {
		return secrets.Injection{}, err
	}
	header := eg.Header
	if header == "" {
		header = "Authorization"
	}
	return secrets.Injection{
		SecretID:     secretID,
		Rule:         secrets.Rule{Hosts: eg.Hosts, Header: header, Template: "{{.Value}}"},
		Value:        rendered,
		Placeholder:  placeholder,
		PathPrefixes: eg.PathPrefixes,
	}, nil
}

// Egress resolves proxy injections and unconnected-CLI responders for ag's owner.
func (s *Service) Egress(ctx context.Context, ag db.Agent) ([]secrets.Injection, []egress.Responder, error) {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return nil, nil, err
	}
	tools, err := s.Store.ListEnabledCLITools(ctx)
	if err != nil {
		return nil, nil, err
	}
	creds, err := s.Store.ListUserCLICredentials(ctx, ag.OwnerID)
	if err != nil {
		return nil, nil, err
	}
	byTool := make(map[string]db.UserCliCredential, len(creds))
	for _, c := range creds {
		byTool[c.CliToolID] = c
	}

	var injs []secrets.Injection
	var resps []egress.Responder
	var errs []error
	for _, r := range tools {
		cfg, roles, err := ParseToolConfig(r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !RoleAllowed(s.userRoles(ctx, owner), roles) {
			continue
		}
		if cfg.Auth.Egress == nil || len(cfg.Auth.Egress.Hosts) == 0 || cfg.Auth.InSandbox {
			continue
		}
		switch cfg.Auth.Mode {
		case AuthModeToken:
			var payload TokenPayload
			var secretID string
			if c, ok := byTool[r.ID]; ok {
				raw, err := s.Box.Open(c.Ciphertext, userCredAAD(c.ID))
				if err != nil {
					errs = append(errs, fmt.Errorf("cli %s cred: %w", r.Slug, err))
					continue
				}
				if err := json.Unmarshal(raw, &payload); err != nil {
					errs = append(errs, fmt.Errorf("cli %s cred json: %w", r.Slug, err))
					continue
				}
				secretID = "cli:" + c.ID
			} else if cfg.Auth.AllowOrgFallback && len(r.OrgCredentialCiphertext) > 0 {
				raw, err := s.Box.Open(r.OrgCredentialCiphertext, orgCredAAD(r.ID))
				if err != nil {
					errs = append(errs, fmt.Errorf("cli %s org cred: %w", r.Slug, err))
					continue
				}
				if err := json.Unmarshal(raw, &payload); err != nil {
					errs = append(errs, fmt.Errorf("cli %s org cred json: %w", r.Slug, err))
					continue
				}
				secretID = "cli-org:" + r.ID
			}
			if secretID != "" {
				inj, err := buildTokenInjection(secretID, r.Slug, cfg, payload.Fields)
				if err != nil {
					errs = append(errs, fmt.Errorf("cli %s injection: %w", r.Slug, err))
					continue
				}
				injs = append(injs, inj)
			} else {
				resps = append(resps, unconnectedResponders(r.Name, r.Slug, cfg.Auth.Egress)...)
			}

		case AuthModeOAuth2:
			c, ok := byTool[r.ID]
			if !ok {
				resps = append(resps, unconnectedResponders(r.Name, r.Slug, cfg.Auth.Egress)...)
				continue
			}
			raw, err := s.Box.Open(c.Ciphertext, userCredAAD(c.ID))
			if err != nil {
				errs = append(errs, fmt.Errorf("cli %s oauth cred: %w", r.Slug, err))
				continue
			}
			var payload OAuth2Payload
			if err := json.Unmarshal(raw, &payload); err != nil {
				errs = append(errs, fmt.Errorf("cli %s oauth json: %w", r.Slug, err))
				continue
			}
			if payload.ExpiresAt > 0 && time.Unix(payload.ExpiresAt, 0).Before(s.now().Add(oauthRefreshHorizon)) && payload.RefreshToken != "" {
				if refreshed, rerr := s.refreshOAuthCredential(ctx, c, r); rerr == nil && refreshed.AccessToken != "" {
					payload = refreshed
				}
			}
			if payload.AccessToken == "" {
				resps = append(resps, unconnectedResponders(r.Name, r.Slug, cfg.Auth.Egress)...)
				continue
			}
			inj, err := buildOAuthInjection("cli:"+c.ID, r.Slug, cfg, payload.AccessToken)
			if err != nil {
				errs = append(errs, fmt.Errorf("cli %s oauth injection: %w", r.Slug, err))
				continue
			}
			injs = append(injs, inj)
		}
	}
	return injs, resps, errors.Join(errs...)
}

func unconnectedResponders(name, slug string, eg *EgressAuthConfig) []egress.Responder {
	placeholder := Placeholder(slug, eg)
	var out []egress.Responder
	for _, host := range eg.Hosts {
		if strings.HasPrefix(host, "*.") {
			continue
		}
		h := host
		out = append(out, egress.Responder{
			Host:        h,
			Placeholder: placeholder,
			Handle: func(w http.ResponseWriter, r *http.Request) bool {
				if !requestContainsPlaceholder(r, placeholder) {
					return false
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"message": fmt.Sprintf(
						"agenthold: this agent's owner has not connected %s (%s). Connect it in agenthold under Settings → CLIs, then retry. Credentials stay in the egress proxy and never enter the sandbox.",
						name, slug,
					),
				})
				return true
			},
		})
	}
	return out
}

func requestContainsPlaceholder(r *http.Request, placeholder string) bool {
	if placeholder == "" {
		return false
	}
	for _, vs := range r.Header {
		for _, v := range vs {
			if strings.Contains(v, placeholder) {
				return true
			}
		}
	}
	return strings.Contains(r.URL.RawQuery, placeholder)
}

// Env returns the environment variables to inject into ag's sandbox.
func (s *Service) Env(ctx context.Context, ag db.Agent) map[string]string {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return nil
	}
	tools, err := s.Store.ListEnabledCLITools(ctx)
	if err != nil {
		return nil
	}
	creds, _ := s.Store.ListUserCLICredentials(ctx, ag.OwnerID)
	byTool := make(map[string]db.UserCliCredential, len(creds))
	for _, c := range creds {
		byTool[c.CliToolID] = c
	}

	env := map[string]string{}
	for _, r := range tools {
		cfg, roles, err := ParseToolConfig(r)
		if err != nil || !RoleAllowed(s.userRoles(ctx, owner), roles) {
			continue
		}
		vars := s.templateVars(owner, r, cfg, byTool[r.ID])
		for k, v := range cfg.Env {
			env[k] = RenderSimpleTemplate(v, vars)
		}
	}
	return env
}

func (s *Service) templateVars(owner db.User, row db.CliTool, cfg ToolConfig, cred db.UserCliCredential) map[string]string {
	vars := map[string]string{
		"placeholder": Placeholder(row.Slug, cfg.Auth.Egress),
		"user.email":  owner.Email,
		"user.name":   owner.Name,
		"slug":        row.Slug,
	}
	if cfg.Auth.Mode == AuthModeToken {
		var fields map[string]string
		if cred.ID != "" {
			if raw, err := s.Box.Open(cred.Ciphertext, userCredAAD(cred.ID)); err == nil {
				var p TokenPayload
				if json.Unmarshal(raw, &p) == nil {
					fields = p.Fields
				}
			}
		} else if cfg.Auth.AllowOrgFallback && len(row.OrgCredentialCiphertext) > 0 {
			if raw, err := s.Box.Open(row.OrgCredentialCiphertext, orgCredAAD(row.ID)); err == nil {
				var p TokenPayload
				if json.Unmarshal(raw, &p) == nil {
					fields = p.Fields
				}
			}
		}
		for _, f := range cfg.Auth.Fields {
			val := f.Default
			if v, ok := fields[f.Name]; ok && v != "" {
				val = v
			}
			// Never leak secret fields into sandbox templates unless inSandbox is explicitly enabled.
			if f.Secret && !cfg.Auth.InSandbox {
				vars["field."+f.Name] = vars["placeholder"]
			} else {
				vars["field."+f.Name] = val
			}
		}
	}
	return vars
}

// Prepare writes preset CLI config files and any captured cli_login files into
// the agent's home directory, and removes stale files from previously enabled
// or connected CLIs.
func (s *Service) Prepare(ctx context.Context, ag db.Agent, ts *tunnel.Session) error {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return err
	}
	tools, err := s.Store.ListEnabledCLITools(ctx)
	if err != nil {
		return err
	}
	creds, err := s.Store.ListUserCLICredentials(ctx, ag.OwnerID)
	if err != nil {
		return err
	}
	byTool := make(map[string]db.UserCliCredential, len(creds))
	for _, c := range creds {
		byTool[c.CliToolID] = c
	}

	desired := map[string][]byte{}
	inSandboxDelivered := false
	for _, r := range tools {
		cfg, roles, err := ParseToolConfig(r)
		if err != nil || !RoleAllowed(s.userRoles(ctx, owner), roles) {
			continue
		}
		c := byTool[r.ID]
		vars := s.templateVars(owner, r, cfg, c)
		for p, body := range cfg.Files {
			desired[p] = []byte(RenderSimpleTemplate(body, vars))
		}
		if cfg.Auth.Mode == AuthModeToken && cfg.Auth.InSandbox && (c.ID != "" || (cfg.Auth.AllowOrgFallback && len(r.OrgCredentialCiphertext) > 0)) {
			inSandboxDelivered = true
		}
		if cfg.Auth.Mode == AuthModeCLILogin && c.ID != "" {
			raw, err := s.Box.Open(c.Ciphertext, userCredAAD(c.ID))
			if err != nil {
				s.log().Warn("clis: open cli_login files", "tool", r.Slug, "err", err)
				continue
			}
			var payload CLILoginPayload
			if err := json.Unmarshal(raw, &payload); err != nil {
				continue
			}
			for p, data := range payload.Files {
				desired[p] = data
			}
			inSandboxDelivered = true
			_ = s.Store.TouchUserCLICredential(ctx, db.TouchUserCLICredentialParams{
				LastUsedAt: s.now().Unix(), ID: c.ID,
			})
		}
	}

	var prevManaged []string
	var manifestBuf bytes.Buffer
	if err := ts.ReadFile(ctx, managedManifestPath, nil, &manifestBuf); err == nil {
		_ = json.Unmarshal(manifestBuf.Bytes(), &prevManaged)
	}
	prevSet := make(map[string]bool, len(prevManaged))
	for _, p := range prevManaged {
		prevSet[p] = true
	}

	for p, content := range desired {
		var cur bytes.Buffer
		exists := ts.ReadFile(ctx, p, nil, &cur) == nil
		if exists && bytes.Equal(cur.Bytes(), content) {
			continue
		}
		if exists && !prevSet[p] {
			_ = ts.WriteFile(ctx, p+".agenthold-backup", 0o600, bytes.NewReader(cur.Bytes()))
		}
		if err := ts.WriteFile(ctx, p, 0o600, bytes.NewReader(content)); err != nil {
			return fmt.Errorf("write cli file %s: %w", p, err)
		}
	}

	// Remove files we previously managed that are no longer desired.
	for _, p := range prevManaged {
		if _, keep := desired[p]; keep {
			continue
		}
		_ = ts.Remove(ctx, p, false)
	}

	if len(desired) > 0 || len(prevManaged) > 0 {
		nextManaged := make([]string, 0, len(desired))
		for p := range desired {
			nextManaged = append(nextManaged, p)
		}
		slices.Sort(nextManaged)
		rawManifest, _ := json.Marshal(nextManaged)
		_ = ts.WriteFile(ctx, managedManifestPath, 0o600, bytes.NewReader(rawManifest))
	}

	if inSandboxDelivered {
		if err := s.Store.MarkCredentialsInSandbox(ctx, ag.ID); err != nil {
			return err
		}
	}
	return nil
}

// GuideSection returns a markdown section describing the CLIs available to ag's
// owner for inclusion in AGENTS.md, or "" if no CLIs are enabled.
func (s *Service) GuideSection(ctx context.Context, ag db.Agent) string {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return ""
	}
	list, err := s.ListForUser(ctx, ag.OwnerID, s.userRoles(ctx, owner))
	if err != nil || len(list) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Available CLIs\n\n")
	for _, st := range list {
		hint := st.Tool.Config.Instructions
		if hint == "" {
			hint = st.Tool.Row.Description
		}
		status := ""
		if st.Tool.Config.Auth.Mode != AuthModeNone && !st.Connected {
			status = " *(not connected yet — ask the user to connect it in Settings → CLIs)*"
		}
		if hint != "" {
			fmt.Fprintf(&b, "- **`%s`** (%s): %s%s\n", st.Tool.Row.Slug, st.Tool.Row.Name, hint, status)
		} else {
			fmt.Fprintf(&b, "- **`%s`** (%s)%s\n", st.Tool.Row.Slug, st.Tool.Row.Name, status)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// userRoles are u's roles, for tools restricted to roles; none when they
// cannot be read or the user is not active.
func (s *Service) userRoles(ctx context.Context, u db.User) []string {
	acc, err := authz.Checker{Q: s.Store.Queries}.UserAccess(ctx, u)
	if err != nil || !acc.Active() {
		return nil
	}
	return acc.Roles
}
