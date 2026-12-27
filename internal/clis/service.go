package clis

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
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
	// FetchSkill optionally resolves a tool's skill.source (GitHub / skills.sh)
	// when content is not supplied inline.
	FetchSkill func(ctx context.Context, source, skillID, skillPath string) (*ToolSkillConfig, error)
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

func (s *Service) clientForOwner(ownerID string) *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	blockPrivate := ownerID != ""
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialSafe(ctx, network, address, blockPrivate)
		},
	}
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: tr,
	}
}

func dialSafe(ctx context.Context, network, address string, blockPrivate bool) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			return nil, fmt.Errorf("refusing connection to non-routable address %s", host)
		}
		if blockPrivate && ip.IsPrivate() {
			return nil, fmt.Errorf("refusing connection to private address %s", host)
		}
	}
	var dialer net.Dialer
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		err = dialErr
	}
	if err == nil {
		err = fmt.Errorf("host %s resolved to no addresses", host)
	}
	return nil, err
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

// ListTools returns all tools across org and personal scopes (admin view).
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

// GetTool returns one tool by ID.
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

// GetToolByOwnerSlug returns one tool by scope ownerID ("" for org) and slug.
func (s *Service) GetToolByOwnerSlug(ctx context.Context, ownerID, slug string) (ToolSummary, error) {
	r, err := s.Store.GetCLIToolByOwnerSlug(ctx, db.GetCLIToolByOwnerSlugParams{
		OwnerID: ownerID,
		Slug:    strings.ToLower(strings.TrimSpace(slug)),
	})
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
	sum := ToolSummary{
		Row:              r,
		Config:           cfg,
		AllowedRoles:     roles,
		HasClientSecret:  len(r.OauthClientSecretCiphertext) > 0,
		HasOrgCredential: len(r.OrgCredentialCiphertext) > 0,
		ConnectedUsers:   cnt,
	}
	if r.OwnerID != "" {
		if u, err := s.Store.GetUser(ctx, r.OwnerID); err == nil {
			sum.OwnerEmail = u.Email
			sum.OwnerName = u.Name
		}
	}
	return sum, nil
}

// CreateTool creates a new org-wide tool definition.
func (s *Service) CreateTool(ctx context.Context, userID string, in ToolInput) (ToolSummary, error) {
	return s.createTool(ctx, userID, "", in)
}

// CreatePersonalTool creates a new personal tool owned by ownerID.
func (s *Service) CreatePersonalTool(ctx context.Context, ownerID string, in ToolInput) (ToolSummary, error) {
	if strings.TrimSpace(ownerID) == "" {
		return ToolSummary{}, fmt.Errorf("%w: ownerID is required for personal tools", ErrValidation)
	}
	return s.createTool(ctx, ownerID, ownerID, in)
}

func (s *Service) resolveToolSkill(ctx context.Context, cfg *ToolConfig) error {
	if cfg.Skill == nil || strings.TrimSpace(cfg.Skill.Content) != "" || strings.TrimSpace(cfg.Skill.Source) == "" {
		return nil
	}
	if s.FetchSkill == nil {
		return fmt.Errorf("%w: skill.content is required when remote skill fetching is unavailable", ErrValidation)
	}
	fetched, err := s.FetchSkill(ctx, cfg.Skill.Source, cfg.Skill.SourceSkill, cfg.Skill.SourcePath)
	if err != nil {
		return fmt.Errorf("%w: fetch tool skill from %s: %w", ErrValidation, cfg.Skill.Source, err)
	}
	if cfg.Skill.Slug == "" {
		cfg.Skill.Slug = fetched.Slug
	}
	if cfg.Skill.Name == "" {
		cfg.Skill.Name = fetched.Name
	}
	if cfg.Skill.Description == "" {
		cfg.Skill.Description = fetched.Description
	}
	cfg.Skill.Content = fetched.Content
	cfg.Skill.Files = fetched.Files
	cfg.Skill.Source = fetched.Source
	cfg.Skill.SourcePath = fetched.SourcePath
	cfg.Skill.SourceSkill = fetched.SourceSkill
	cfg.Skill.SourceRef = fetched.SourceRef
	cfg.Skill.SourceURL = fetched.SourceURL
	return nil
}

func (s *Service) createTool(ctx context.Context, actorUserID, ownerID string, in ToolInput) (ToolSummary, error) {
	if err := s.resolveToolSkill(ctx, &in.Config); err != nil {
		return ToolSummary{}, err
	}
	roles := in.AllowedRoles
	if err := ValidateToolForScope(ownerID, &in.Slug, &in.Name, &in.Description, &in.Config, &roles); err != nil {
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
		if _, err := q.GetCLIToolByOwnerSlug(ctx, db.GetCLIToolByOwnerSlugParams{
			OwnerID: ownerID, Slug: in.Slug,
		}); err == nil {
			return ErrSlugTaken
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return q.CreateCLITool(ctx, db.CreateCLIToolParams{
			ID:                          toolID,
			OwnerID:                     ownerID,
			Slug:                        in.Slug,
			Name:                        in.Name,
			Description:                 in.Description,
			ConfigJson:                  string(cfgJSON),
			OauthClientSecretCiphertext: oauthSecretCT,
			OrgCredentialCiphertext:     []byte{},
			OrgCredentialLabel:          "",
			AllowedRolesJson:            string(rolesJSON),
			Enabled:                     enabled,
			CreatedBy:                   actorUserID,
			CreatedAt:                   now,
			UpdatedAt:                   now,
		})
	})
	if err != nil {
		return ToolSummary{}, err
	}
	scope := ScopeOrg
	if ownerID != "" {
		scope = ScopePersonal
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: actorUserID, Action: audit.CLIToolCreate, Target: in.Slug,
		Details: map[string]any{"id": toolID, "scope": scope, "authMode": in.Config.Auth.Mode, "hasMcp": in.Config.HasMCP()},
	})
	s.changed(ctx, ownerID)
	return s.GetTool(ctx, toolID)
}

// UpdateTool updates an existing tool definition (preserving its scope/owner).
func (s *Service) UpdateTool(ctx context.Context, userID, toolID string, in ToolInput) (ToolSummary, error) {
	if err := s.resolveToolSkill(ctx, &in.Config); err != nil {
		return ToolSummary{}, err
	}
	now := s.now().Unix()
	var targetOwner string
	err := s.Store.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetCLITool(ctx, toolID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		targetOwner = cur.OwnerID
		roles := in.AllowedRoles
		if err := ValidateToolForScope(cur.OwnerID, &in.Slug, &in.Name, &in.Description, &in.Config, &roles); err != nil {
			return err
		}
		cfgJSON, err := json.Marshal(in.Config)
		if err != nil {
			return err
		}
		rolesJSON, _ := json.Marshal(roles)
		if other, err := q.GetCLIToolByOwnerSlug(ctx, db.GetCLIToolByOwnerSlugParams{
			OwnerID: cur.OwnerID, Slug: in.Slug,
		}); err == nil && other.ID != toolID {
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
	scope := ScopeOrg
	if targetOwner != "" {
		scope = ScopePersonal
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: userID, Action: audit.CLIToolUpdate, Target: in.Slug,
		Details: map[string]any{"id": toolID, "scope": scope, "authMode": in.Config.Auth.Mode, "hasMcp": in.Config.HasMCP()},
	})
	s.changed(ctx, targetOwner)
	return s.GetTool(ctx, toolID)
}

// UpsertToolBySlug creates or updates a tool identified by (ownerID, in.Slug).
func (s *Service) UpsertToolBySlug(ctx context.Context, actorUserID, ownerID string, in ToolInput) (ToolSummary, bool, error) {
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if existing, err := s.Store.GetCLIToolByOwnerSlug(ctx, db.GetCLIToolByOwnerSlugParams{
		OwnerID: ownerID, Slug: slug,
	}); err == nil {
		sum, err := s.UpdateTool(ctx, actorUserID, existing.ID, in)
		return sum, false, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return ToolSummary{}, false, err
	}
	sum, err := s.createTool(ctx, actorUserID, ownerID, in)
	return sum, true, err
}

// PromoteTool converts a user's personal tool into an org-wide tool, preserving
// existing credentials and making it available according to allowedRoles.
func (s *Service) PromoteTool(ctx context.Context, adminUserID, toolID, newSlug string, allowedRoles []string) (ToolSummary, error) {
	now := s.now().Unix()
	var promotedSlug, prevOwner string
	err := s.Store.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetCLITool(ctx, toolID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if cur.OwnerID == "" {
			return fmt.Errorf("%w: tool is already organization-wide", ErrValidation)
		}
		prevOwner = cur.OwnerID
		slug := strings.ToLower(strings.TrimSpace(newSlug))
		if slug == "" {
			slug = cur.Slug
		}
		cfg, curRoles, err := ParseToolConfig(cur)
		if err != nil {
			return err
		}
		roles := allowedRoles
		if len(roles) == 0 {
			roles = curRoles
		}
		name := cur.Name
		desc := cur.Description
		if err := ValidateToolForScope("", &slug, &name, &desc, &cfg, &roles); err != nil {
			return err
		}
		if other, err := q.GetCLIToolByOwnerSlug(ctx, db.GetCLIToolByOwnerSlugParams{
			OwnerID: "", Slug: slug,
		}); err == nil && other.ID != toolID {
			return ErrSlugTaken
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		promotedSlug = slug
		rolesJSON, _ := json.Marshal(roles)
		return q.PromoteCLIToolToOrg(ctx, db.PromoteCLIToolToOrgParams{
			Slug:             slug,
			AllowedRolesJson: string(rolesJSON),
			UpdatedAt:        now,
			ID:               toolID,
		})
	})
	if err != nil {
		return ToolSummary{}, err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: adminUserID, Action: audit.CLIToolPromote, Target: promotedSlug,
		Details: map[string]any{"id": toolID, "fromOwner": prevOwner},
	})
	s.changed(ctx, "")
	return s.GetTool(ctx, toolID)
}

// DeleteTool removes a tool and all associated user credentials.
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
	s.changed(ctx, row.OwnerID)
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
	if row.OwnerID != "" {
		return ToolSummary{}, fmt.Errorf("%w: org fallback credentials are only supported for organization tools", ErrValidation)
	}
	cfg, _, err := ParseToolConfig(row)
	if err != nil {
		return ToolSummary{}, err
	}
	if _, ok := cfg.Auth.Method(AuthModeToken); !ok {
		return ToolSummary{}, fmt.Errorf("%w: org fallback credentials are only supported for token auth mode", ErrValidation)
	}
	cfg = cfg.ForMode(AuthModeToken)
	clean, label, err := s.validateAndVerifyTokenFields(ctx, row.OwnerID, row.Slug, cfg, fields)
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

// LayerRecipe combines apt packages and install scripts from all enabled org-wide
// tools into one deterministic Firecracker layer recipe. Personal tools are never
// included in the shared layer.
func (s *Service) LayerRecipe(ctx context.Context) (aptPackages []string, setupScript string, hasInstall bool, err error) {
	rows, err := s.Store.ListEnabledOrgCLITools(ctx)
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
			label := r.Name
			if !strings.Contains(strings.ToLower(label), strings.ToLower(r.Slug)) {
				label = fmt.Sprintf("%s (%s)", r.Name, r.Slug)
			}
			header := "'" + strings.ReplaceAll("==> Installing "+label, "'", `'\''`) + "'"
			scriptParts = append(scriptParts, fmt.Sprintf("# --- Tool: %s (%s) ---\necho %s\n(\n%s\n)", r.Name, r.Slug, header, sc))
		}
	}
	slices.Sort(aptPackages)
	if len(scriptParts) > 0 {
		setupScript = "set -euo pipefail\n\n" + strings.Join(scriptParts, "\n\n") + "\n"
	}
	hasInstall = len(aptPackages) > 0 || setupScript != ""
	return aptPackages, setupScript, hasInstall, nil
}

func (s *Service) userPrefMap(ctx context.Context, userID string) map[string]bool {
	prefs, err := s.Store.ListUserCLIPreferences(ctx, userID)
	if err != nil {
		return nil
	}
	out := make(map[string]bool, len(prefs))
	for _, p := range prefs {
		out[p.CliToolID] = p.Enabled == 1
	}
	return out
}

func prefEnabled(prefs map[string]bool, toolID string) bool {
	if prefs == nil {
		return true
	}
	v, ok := prefs[toolID]
	if !ok {
		return true
	}
	return v
}

// SetUserPreference enables or disables a tool for userID's agents.
// For personal tools, it updates the tool's own enabled flag; for org tools,
// it stores a per-user preference so other users are unaffected.
func (s *Service) SetUserPreference(ctx context.Context, userID string, userRoles []string, toolID string, enabled bool) (UserToolStatus, error) {
	row, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return UserToolStatus{}, ErrNotFound
	}
	if err != nil {
		return UserToolStatus{}, err
	}
	if row.OwnerID != "" {
		if row.OwnerID != userID {
			return UserToolStatus{}, ErrNotFound
		}
		cfg, roles, err := ParseToolConfig(row)
		if err != nil {
			return UserToolStatus{}, err
		}
		if _, err := s.UpdateTool(ctx, userID, toolID, ToolInput{
			Slug:         row.Slug,
			Name:         row.Name,
			Description:  row.Description,
			Config:       cfg,
			AllowedRoles: roles,
			Enabled:      &enabled,
		}); err != nil {
			return UserToolStatus{}, err
		}
	} else {
		if row.Enabled == 0 {
			return UserToolStatus{}, ErrNotFound
		}
		_, roles, err := ParseToolConfig(row)
		if err != nil {
			return UserToolStatus{}, err
		}
		if !RoleAllowed(userRoles, roles) {
			return UserToolStatus{}, ErrNotAllowed
		}
		val := int64(0)
		if enabled {
			val = 1
		}
		if err := s.Store.UpsertUserCLIPreference(ctx, db.UpsertUserCLIPreferenceParams{
			UserID:    userID,
			CliToolID: toolID,
			Enabled:   val,
			UpdatedAt: s.now().Unix(),
		}); err != nil {
			return UserToolStatus{}, err
		}
		s.changed(ctx, userID)
	}
	list, err := s.ListForUser(ctx, userID, userRoles)
	if err != nil {
		return UserToolStatus{}, err
	}
	for _, st := range list {
		if st.Tool.Row.ID == toolID {
			return st, nil
		}
	}
	return UserToolStatus{}, ErrNotFound
}

// ListForUser lists enabled org tools allowed for userRoles plus all of userID's
// personal tools, along with userID's connection state and enable toggle.
func (s *Service) ListForUser(ctx context.Context, userID string, userRoles []string) ([]UserToolStatus, error) {
	orgTools, err := s.Store.ListEnabledOrgCLITools(ctx)
	if err != nil {
		return nil, err
	}
	personalTools, err := s.Store.ListPersonalCLITools(ctx, userID)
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
	prefs := s.userPrefMap(ctx, userID)

	all := make([]db.CliTool, 0, len(orgTools)+len(personalTools))
	all = append(all, orgTools...)
	all = append(all, personalTools...)

	out := make([]UserToolStatus, 0, len(all))
	for _, r := range all {
		cfg, roles, err := ParseToolConfig(r)
		if err != nil {
			continue
		}
		if r.OwnerID == "" && !RoleAllowed(userRoles, roles) {
			continue
		}
		sum := ToolSummary{
			Row:              r,
			Config:           cfg,
			AllowedRoles:     roles,
			HasClientSecret:  len(r.OauthClientSecretCiphertext) > 0,
			HasOrgCredential: len(r.OrgCredentialCiphertext) > 0,
		}
		hasOrg := hasOrgFallback(r, cfg)
		cred := byTool[r.ID]
		userEnabled := r.Enabled == 1 && (r.OwnerID != "" || prefEnabled(prefs, r.ID))
		st := UserToolStatus{
			Tool:             sum,
			Source:           CredSourceNone,
			InSandbox:        IsInSandbox(effectiveConfig(r, cfg, cred)),
			UserEnabled:      userEnabled,
			HasOrgFallback:   hasOrg,
			OrgFallbackLabel: r.OrgCredentialLabel,
		}
		if cfg.Auth.Mode == AuthModeNone {
			st.Connected = true
			st.Source = CredSourceNone
		} else if _, offered := cfg.Auth.Method(cred.Mode); cred.ID != "" && offered {
			c := cred
			st.Connected = true
			st.Source = CredSourceUser
			st.Mode = c.Mode
			st.Label = c.Label
			st.ExpiresAt = c.ExpiresAt
			st.LastUsedAt = c.LastUsedAt
			st.RefreshError = c.RefreshError
		} else if hasOrg {
			st.Connected = true
			st.Source = CredSourceOrgFallback
			st.Mode = AuthModeToken
			st.Label = r.OrgCredentialLabel
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *Service) loadAllowedTool(ctx context.Context, userID string, userRoles []string, toolID string) (db.CliTool, ToolConfig, error) {
	row, err := s.Store.GetCLITool(ctx, toolID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.CliTool{}, ToolConfig{}, ErrNotFound
	}
	if err != nil {
		return db.CliTool{}, ToolConfig{}, err
	}
	if row.OwnerID != "" {
		if row.OwnerID != userID {
			return db.CliTool{}, ToolConfig{}, ErrNotFound
		}
		cfg, _, err := ParseToolConfig(row)
		if err != nil {
			return db.CliTool{}, ToolConfig{}, err
		}
		return row, cfg, nil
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
	row, cfg, err := s.loadAllowedTool(ctx, userID, userRoles, toolID)
	if err != nil {
		return UserToolStatus{}, err
	}
	if _, ok := cfg.Auth.Method(AuthModeToken); !ok {
		return UserToolStatus{}, fmt.Errorf("%w: tool does not use token authentication", ErrValidation)
	}
	cfg = cfg.ForMode(AuthModeToken)
	clean, label, err := s.validateAndVerifyTokenFields(ctx, row.OwnerID, row.Slug, cfg, fields)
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
	row, cfg, err := s.loadAllowedTool(ctx, userID, userRoles, toolID)
	if err != nil {
		return UserToolStatus{}, err
	}
	if _, ok := cfg.Auth.Method(AuthModeCLILogin); !ok {
		return UserToolStatus{}, fmt.Errorf("%w: tool does not use interactive CLI login", ErrValidation)
	}
	if len(files) == 0 {
		return UserToolStatus{}, fmt.Errorf("%w: login finished without writing any credential files", ErrValidation)
	}
	if strings.TrimSpace(label) == "" {
		label = fmt.Sprintf("Signed in (%d file%s)", len(files), pluralS(len(files)))
	}
	return s.saveCredentialFiles(ctx, userID, userRoles, row, AuthModeCLILogin, files, label)
}

// SaveCredentialFiles stores credential files a user pasted for the file
// sign-in method. Only the tool's configured paths are accepted; empty files are skipped.
func (s *Service) SaveCredentialFiles(ctx context.Context, userID string, userRoles []string, toolID string, files map[string]string) (UserToolStatus, error) {
	row, cfg, err := s.loadAllowedTool(ctx, userID, userRoles, toolID)
	if err != nil {
		return UserToolStatus{}, err
	}
	m, ok := cfg.Auth.Method(AuthModeFile)
	if !ok || m.File == nil {
		return UserToolStatus{}, fmt.Errorf("%w: tool does not accept credential files", ErrValidation)
	}
	clean := make(map[string][]byte, len(files))
	for p, body := range files {
		cp, err := CleanRelPath(p)
		if err != nil || !slices.Contains(m.File.Paths, cp) {
			return UserToolStatus{}, fmt.Errorf("%w: %q is not a credential file of this tool", ErrValidation, p)
		}
		if strings.TrimSpace(body) == "" {
			continue
		}
		if !strings.HasSuffix(body, "\n") {
			body += "\n"
		}
		clean[cp] = []byte(body)
	}
	if len(clean) == 0 {
		return UserToolStatus{}, fmt.Errorf("%w: paste the contents of at least one credential file", ErrValidation)
	}
	label := fmt.Sprintf("Credential file%s", pluralS(len(clean)))
	return s.saveCredentialFiles(ctx, userID, userRoles, row, AuthModeFile, clean, label)
}

func (s *Service) saveCredentialFiles(ctx context.Context, userID string, userRoles []string, row db.CliTool, mode string, files map[string][]byte, label string) (UserToolStatus, error) {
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
		ID: credID, UserID: userID, CliToolID: row.ID, Mode: mode,
		Ciphertext: ct, Label: label, ExpiresAt: 0, RefreshError: "",
		CreatedAt: now, UpdatedAt: now, LastUsedAt: 0,
	}); err != nil {
		return UserToolStatus{}, err
	}
	s.Audit.Record(ctx, audit.Entry{
		UserID: userID, Action: audit.CLICredConnect, Target: row.Slug,
		Details: map[string]any{"mode": mode, "files": len(clean)},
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

func (s *Service) validateAndVerifyTokenFields(ctx context.Context, ownerID, slug string, cfg ToolConfig, input map[string]string) (map[string]string, string, error) {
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
		vLabel, err := s.verifyTokenCredential(ctx, ownerID, slug, cfg, clean)
		if err != nil {
			return nil, "", err
		}
		if vLabel != "" {
			label = vLabel
		}
	}
	return clean, label, nil
}

func (s *Service) verifyTokenCredential(ctx context.Context, ownerID, slug string, cfg ToolConfig, fields map[string]string) (string, error) {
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
	resp, err := s.clientForOwner(ownerID).Do(req)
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

// activeToolsForOwner returns the enabled org + personal tools active for owner
// (filtered by role and per-user preference). When a personal tool shares a slug
// with an org tool, both are returned with org first so personal overrides org.
// hasOrgFallback reports whether r has a usable org-fallback token credential.
func hasOrgFallback(r db.CliTool, cfg ToolConfig) bool {
	return r.OwnerID == "" && cfg.Auth.AllowOrgFallback && len(r.OrgCredentialCiphertext) > 0
}

// effectiveConfig narrows cfg to the sign-in method in use: the method of the
// user's credential, the token method when an org fallback applies, else the default.
func effectiveConfig(r db.CliTool, cfg ToolConfig, cred db.UserCliCredential) ToolConfig {
	switch {
	case cred.ID != "":
		if _, ok := cfg.Auth.Method(cred.Mode); ok {
			return cfg.ForMode(cred.Mode)
		}
		// The method was removed from the tool: fall back like an unconnected user.
		if hasOrgFallback(r, cfg) {
			return cfg.ForMode(AuthModeToken)
		}
		return cfg.ForMode("")
	case hasOrgFallback(r, cfg):
		return cfg.ForMode(AuthModeToken)
	default:
		return cfg.ForMode("")
	}
}

func (s *Service) activeToolsForOwner(ctx context.Context, owner db.User) ([]db.CliTool, error) {
	rows, err := s.Store.ListEnabledCLIToolsForUser(ctx, owner.ID)
	if err != nil {
		return nil, err
	}
	prefs := s.userPrefMap(ctx, owner.ID)
	rolesForOwner := s.userRoles(ctx, owner)
	if len(rolesForOwner) == 0 {
		return nil, nil
	}
	out := make([]db.CliTool, 0, len(rows))
	for _, r := range rows {
		if r.OwnerID == "" {
			_, roles, err := ParseToolConfig(r)
			if err != nil || !RoleAllowed(rolesForOwner, roles) {
				continue
			}
			if !prefEnabled(prefs, r.ID) {
				continue
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// Egress resolves proxy injections and unconnected-tool responders for ag's owner.
func (s *Service) Egress(ctx context.Context, ag db.Agent) ([]secrets.Injection, []egress.Responder, error) {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return nil, nil, err
	}
	tools, err := s.activeToolsForOwner(ctx, owner)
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
		cfg, _, err := ParseToolConfig(r)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		cfg = effectiveConfig(r, cfg, byTool[r.ID])
		if cfg.Auth.Egress == nil || len(cfg.Auth.Egress.Hosts) == 0 || cfg.Auth.InSandbox {
			continue
		}
		switch cfg.Auth.Mode {
		case AuthModeToken:
			var payload TokenPayload
			var secretID string
			if c, ok := byTool[r.ID]; ok && c.Mode == AuthModeToken {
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
			} else if hasOrgFallback(r, cfg) {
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
			if !ok || c.Mode != AuthModeOAuth2 {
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
				if refreshed, _, rerr := s.refreshOAuthCredential(ctx, c, r); rerr == nil && refreshed.AccessToken != "" {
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
						"agenthold: this agent's owner has not connected %s (%s). Connect it in agenthold under Settings → Tools, then retry. Credentials stay in the egress proxy and never enter the sandbox.",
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
	tools, err := s.activeToolsForOwner(ctx, owner)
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
		cfg, _, err := ParseToolConfig(r)
		if err != nil {
			continue
		}
		cfg = effectiveConfig(r, cfg, byTool[r.ID])
		vars := s.templateVars(owner, r, cfg, byTool[r.ID])
		for k, v := range cfg.Env {
			env[k] = RenderSimpleTemplate(v, vars)
		}
	}
	return env
}

// MCPServers resolves the MCP servers that should be attached to sessions of ag.
// Auth-required MCP servers are only included once the owner has connected them
// (or an org-fallback credential exists) to avoid context bloat and handshake failures.
func (s *Service) MCPServers(ctx context.Context, ag db.Agent) ([]ResolvedMCPServer, error) {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return nil, err
	}
	tools, err := s.activeToolsForOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	creds, err := s.Store.ListUserCLICredentials(ctx, ag.OwnerID)
	if err != nil {
		return nil, err
	}
	byTool := make(map[string]db.UserCliCredential, len(creds))
	for _, c := range creds {
		byTool[c.CliToolID] = c
	}

	var order []string
	bySlug := map[string]ResolvedMCPServer{}
	for _, r := range tools {
		cfg, _, err := ParseToolConfig(r)
		if err != nil || !cfg.HasMCP() {
			continue
		}
		c := byTool[r.ID]
		if cfg.Auth.Mode != AuthModeNone && c.ID == "" && !hasOrgFallback(r, cfg) {
			continue
		}
		cfg = effectiveConfig(r, cfg, c)
		vars := s.templateVars(owner, r, cfg, c)
		srv := ResolvedMCPServer{
			Slug:      r.Slug,
			Name:      r.Name,
			Transport: cfg.MCP.Transport,
		}
		switch cfg.MCP.Transport {
		case MCPTransportHTTP:
			srv.URL = RenderSimpleTemplate(cfg.MCP.URL, vars)
			if len(cfg.MCP.Headers) > 0 {
				srv.Headers = make(map[string]string, len(cfg.MCP.Headers))
				for k, v := range cfg.MCP.Headers {
					srv.Headers[k] = RenderSimpleTemplate(v, vars)
				}
			}
		case MCPTransportStdio:
			srv.Command = RenderSimpleTemplate(cfg.MCP.Command, vars)
			if len(cfg.MCP.Args) > 0 {
				srv.Args = make([]string, len(cfg.MCP.Args))
				for i, a := range cfg.MCP.Args {
					srv.Args[i] = RenderSimpleTemplate(a, vars)
				}
			}
			if len(cfg.Env) > 0 || len(cfg.MCP.Env) > 0 {
				srv.Env = make(map[string]string, len(cfg.Env)+len(cfg.MCP.Env))
				for k, v := range cfg.Env {
					srv.Env[k] = RenderSimpleTemplate(v, vars)
				}
				for k, v := range cfg.MCP.Env {
					srv.Env[k] = RenderSimpleTemplate(v, vars)
				}
			}
		default:
			continue
		}
		if _, exists := bySlug[r.Slug]; !exists {
			order = append(order, r.Slug)
		}
		bySlug[r.Slug] = srv
	}
	out := make([]ResolvedMCPServer, 0, len(order))
	for _, slug := range order {
		out = append(out, bySlug[slug])
	}
	return out, nil
}

// ToolSkills resolves optional skills attached to enabled org and personal tools
// active for ag's owner. Personal tools override org tools on matching skill slug.
func (s *Service) ToolSkills(ctx context.Context, ag db.Agent) ([]ResolvedToolSkill, error) {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return nil, err
	}
	tools, err := s.activeToolsForOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	return resolvedToolSkillsFromRows(tools), nil
}

// OrgToolSkills returns optional skills attached to enabled org-wide tools.
func (s *Service) OrgToolSkills(ctx context.Context) ([]ResolvedToolSkill, error) {
	rows, err := s.Store.ListEnabledOrgCLITools(ctx)
	if err != nil {
		return nil, err
	}
	return resolvedToolSkillsFromRows(rows), nil
}

func resolvedToolSkillsFromRows(rows []db.CliTool) []ResolvedToolSkill {
	var order []string
	bySlug := map[string]ResolvedToolSkill{}
	for _, r := range rows {
		cfg, _, err := ParseToolConfig(r)
		if err != nil || cfg.Skill == nil || strings.TrimSpace(cfg.Skill.Content) == "" {
			continue
		}
		skSlug := cfg.Skill.Slug
		if skSlug == "" {
			skSlug = r.Slug
		}
		skName := cfg.Skill.Name
		if skName == "" {
			skName = r.Name
		}
		scope := ScopeOrg
		if r.OwnerID != "" {
			scope = ScopePersonal
		}
		if _, exists := bySlug[skSlug]; !exists {
			order = append(order, skSlug)
		}
		bySlug[skSlug] = ResolvedToolSkill{
			ToolID:      r.ID,
			ToolSlug:    r.Slug,
			ToolName:    r.Name,
			ToolScope:   scope,
			Slug:        skSlug,
			Name:        skName,
			Description: cfg.Skill.Description,
			Content:     cfg.Skill.Content,
			Files:       cfg.Skill.Files,
			Source:      cfg.Skill.Source,
			SourceURL:   cfg.Skill.SourceURL,
		}
	}
	out := make([]ResolvedToolSkill, 0, len(order))
	for _, slug := range order {
		out = append(out, bySlug[slug])
	}
	return out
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
		if cred.ID != "" && cred.Mode == AuthModeToken {
			if raw, err := s.Box.Open(cred.Ciphertext, userCredAAD(cred.ID)); err == nil {
				var p TokenPayload
				if json.Unmarshal(raw, &p) == nil {
					fields = p.Fields
				}
			}
		} else if hasOrgFallback(row, cfg) {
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

// Prepare writes preset tool config files and any captured cli_login files into
// the agent's home directory, runs changed personal install scripts in user-space,
// and removes stale files from previously enabled or connected tools.
func (s *Service) Prepare(ctx context.Context, ag db.Agent, ts *tunnel.Session) error {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return err
	}
	tools, err := s.activeToolsForOwner(ctx, owner)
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
	type personalInstall struct {
		toolID string
		slug   string
		script string
		hash   string
	}
	var personalInstalls []personalInstall
	inSandboxDelivered := false
	for _, r := range tools {
		cfg, _, err := ParseToolConfig(r)
		if err != nil {
			continue
		}
		c := byTool[r.ID]
		cfg = effectiveConfig(r, cfg, c)
		vars := s.templateVars(owner, r, cfg, c)
		for p, body := range cfg.Files {
			desired[p] = []byte(RenderSimpleTemplate(body, vars))
		}
		if r.OwnerID != "" {
			if sc := strings.TrimSpace(cfg.Install.Script); sc != "" {
				sum := sha256.Sum256([]byte(r.ID + "\n" + sc))
				personalInstalls = append(personalInstalls, personalInstall{
					toolID: r.ID,
					slug:   r.Slug,
					script: sc,
					hash:   hex.EncodeToString(sum[:]),
				})
			}
		}
		if cfg.Auth.Mode == AuthModeToken && cfg.Auth.InSandbox && (c.ID != "" || hasOrgFallback(r, cfg)) {
			inSandboxDelivered = true
		}
		if (cfg.Auth.Mode == AuthModeCLILogin || cfg.Auth.Mode == AuthModeFile) && c.ID != "" && c.Mode == cfg.Auth.Mode {
			raw, err := s.Box.Open(c.Ciphertext, userCredAAD(c.ID))
			if err != nil {
				s.log().Warn("clis: open credential files", "tool", r.Slug, "err", err)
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
	if err := ts.ReadFile(ctx, managedManifestPath, nil, &manifestBuf); err != nil {
		if !tunnel.IsMissingFile(err) {
			return fmt.Errorf("read %s: %w", managedManifestPath, err)
		}
	} else {
		if err := json.Unmarshal(manifestBuf.Bytes(), &prevManaged); err != nil {
			return fmt.Errorf("decode %s: %w", managedManifestPath, err)
		}
	}
	prevSet := make(map[string]bool, len(prevManaged))
	for _, p := range prevManaged {
		if clean, err := CleanRelPath(p); err != nil || clean != p {
			return fmt.Errorf("invalid managed CLI path %q", p)
		}
		prevSet[p] = true
	}

	for p, content := range desired {
		var cur bytes.Buffer
		readErr := ts.ReadFile(ctx, p, nil, &cur)
		if readErr != nil && !tunnel.IsMissingFile(readErr) {
			return fmt.Errorf("read CLI file %s: %w", p, readErr)
		}
		exists := readErr == nil
		if exists && bytes.Equal(cur.Bytes(), content) {
			continue
		}
		if exists && !prevSet[p] {
			if err := ts.WriteFile(ctx, p+".agenthold-backup", 0o600, bytes.NewReader(cur.Bytes())); err != nil {
				return fmt.Errorf("write %s: %w", p+".agenthold-backup", err)
			}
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
		if err := ts.RemoveIfExists(ctx, p, false); err != nil {
			return err
		}
	}

	if len(desired) > 0 || len(prevManaged) > 0 {
		nextManaged := make([]string, 0, len(desired))
		for p := range desired {
			nextManaged = append(nextManaged, p)
		}
		slices.Sort(nextManaged)
		rawManifest, _ := json.Marshal(nextManaged)
		if err := ts.WriteFile(ctx, managedManifestPath, 0o600, bytes.NewReader(rawManifest)); err != nil {
			return fmt.Errorf("write %s: %w", managedManifestPath, err)
		}
	}

	// Run personal tool install scripts (in user-space, never the shared org layer),
	// cached by script hash so each script only runs when added or changed.
	if len(personalInstalls) > 0 {
		var instBuf bytes.Buffer
		if err := ts.ReadFile(ctx, personalInstallsPath, nil, &instBuf); err != nil {
			instBuf.Reset()
		}
		installed := installHashes(instBuf.Bytes())
		changed := false
		for _, pi := range personalInstalls {
			if installed[pi.toolID] == pi.hash {
				continue
			}
			cmdScript := "set -euo pipefail\nmkdir -p \"$HOME/.local/bin\"\nexport PATH=\"$HOME/.local/bin:$PATH\"\n" + pi.script + "\n"
			res, err := ts.Exec(ctx, []string{"bash", "-lc", cmdScript}, "", nil, 120, 32<<10)
			if err != nil || res.ExitCode != 0 {
				s.log().Warn("clis: personal install script failed", "agent", ag.ID, "tool", pi.slug, "exit", res.ExitCode, "err", err, "output", strings.TrimSpace(res.Output))
				continue
			}
			installed[pi.toolID] = pi.hash
			changed = true
		}
		if changed {
			if raw, err := json.Marshal(installed); err == nil {
				_ = ts.WriteFile(ctx, personalInstallsPath, 0o600, bytes.NewReader(raw))
			}
		}
	}

	if inSandboxDelivered {
		if err := s.Store.MarkCredentialsInSandbox(ctx, ag.ID); err != nil {
			return err
		}
	}
	return nil
}

// GuideSection returns a markdown section describing available CLIs and MCPs
// (and how to manage them via the in-sandbox CLI) for inclusion in AGENTS.md.
func (s *Service) GuideSection(ctx context.Context, ag db.Agent) string {
	owner, err := s.Store.GetUser(ctx, ag.OwnerID)
	if err != nil {
		return ""
	}
	list, err := s.ListForUser(ctx, ag.OwnerID, s.userRoles(ctx, owner))
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Tools (CLIs & MCPs)\n\n")
	b.WriteString("Run `agenthold tools --help` to inspect or configure personal CLI tools and MCP servers.\n")
	var active []UserToolStatus
	for _, st := range list {
		if st.UserEnabled {
			active = append(active, st)
		}
	}
	if len(active) > 0 {
		b.WriteByte('\n')
		for _, st := range active {
			hint := st.Tool.Config.Instructions
			if hint == "" {
				hint = st.Tool.Row.Description
			}
			kindTag := ""
			if st.Tool.Config.HasMCP() {
				kindTag = " [MCP]"
			}
			status := ""
			if st.Tool.Config.Auth.Mode != AuthModeNone && !st.Connected {
				status = " *(not connected yet — ask the user to connect it in Settings → Tools)*"
			}
			if hint != "" {
				fmt.Fprintf(&b, "- **`%s`** (%s)%s: %s%s\n", st.Tool.Row.Slug, st.Tool.Row.Name, kindTag, hint, status)
			} else {
				fmt.Fprintf(&b, "- **`%s`** (%s)%s%s\n", st.Tool.Row.Slug, st.Tool.Row.Name, kindTag, status)
			}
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

// A missing or malformed cache must neither skip installs nor leave a nil map.
func installHashes(raw []byte) map[string]string {
	var hashes map[string]string
	if err := json.Unmarshal(raw, &hashes); err != nil || hashes == nil {
		return map[string]string{}
	}
	return hashes
}
