// Package clis manages organization-wide CLI tools, their installation layer,
// preset config files, and per-user (or org-fallback) authentication across
// token/API-key, OAuth2/OIDC, and interactive CLI login modes.
package clis

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"text/template"
	"unicode/utf8"

	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/secrets"
	"github.com/gempir/agenthold/internal/store/db"
)

// CLI authentication, OAuth2, callback, and credential source constants.
const (
	// ManagedImageID is the reserved images.id used to build and distribute the
	// shared read-only ext4 layer containing all enabled CLI install scripts.
	ManagedImageID = "sys_cli_tools"
	// ManagedImageName is the display name of the managed CLI tools layer.
	ManagedImageName = "Managed CLI Tools"

	AuthModeNone     = "none"
	AuthModeToken    = "token"
	AuthModeOAuth2   = "oauth2"
	AuthModeCLILogin = "cli_login"
	AuthModeFile     = "file"

	OAuthFlowAuthCode = "authorization_code"
	OAuthFlowDevice   = "device"

	CLILoginCallbackAuto            = "auto"
	CLILoginCallbackStdin           = "stdin"
	CLILoginCallbackLocalhostReplay = "localhost_replay"
	CLILoginCallbackPoll            = "poll"

	CredSourceUser        = "user"
	CredSourceOrgFallback = "org_fallback"
	CredSourceNone        = "none"

	MCPTransportHTTP  = "http"
	MCPTransportStdio = "stdio"

	ScopeOrg      = "org"
	ScopePersonal = "personal"

	// PlaceholderPrefix marks deterministic non-secret placeholders placed in
	// sandbox env/files and swapped by the egress proxy on allowed hosts.
	PlaceholderPrefix = "agenthold-cli-"

	// managedManifestPath tracks home-relative files written by this package so
	// disabled or disconnected CLIs can clean up only files we wrote.
	managedManifestPath = ".cache/agenthold-cli-files.json"

	// personalInstallsPath tracks hashes of personal tool install scripts already
	// executed inside a sandbox so they only re-run when changed.
	personalInstallsPath = ".cache/agenthold-personal-cli-installs.json"

	MaxInstallScriptBytes = 64 << 10
	MaxFileContentBytes   = 256 << 10
	MaxFilesPerTool       = 20
	MaxEnvPerTool         = 50
	MaxMCPHeadersPerTool  = 30
	MaxMCPArgsPerTool     = 64
	MaxCapturedFileBytes  = 512 << 10
	MaxCapturedTotalBytes = 2 << 20
)

// Sentinel errors returned by Service.
var (
	ErrNotFound         = errors.New("CLI tool not found")
	ErrSlugTaken        = errors.New("a CLI tool with that slug already exists")
	ErrValidation       = errors.New("invalid CLI tool configuration")
	ErrCredentialNotSet = errors.New("CLI credential not connected")
	ErrNotAllowed       = errors.New("this CLI tool is not available for your role")
	ErrFlowNotFound     = errors.New("sign-in session expired or not found; start sign-in again")
)

var (
	slugRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	skillSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	envKeyRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	fieldRe     = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
	aptPkgRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.:-]{0,127}$`)
)

// ToolConfig is the declarative specification stored in cli_tools.config_json.
type ToolConfig struct {
	Install      InstallConfig     `json:"install,omitempty"`
	Instructions string            `json:"instructions,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Files        map[string]string `json:"files,omitempty"`
	MCP          *MCPConfig        `json:"mcp,omitempty"`
	Skill        *ToolSkillConfig  `json:"skill,omitempty"`
	Auth         AuthConfig        `json:"auth"`
}

// HasMCP reports whether this tool defines an MCP server.
func (c ToolConfig) HasMCP() bool {
	return c.MCP != nil && strings.TrimSpace(c.MCP.Transport) != ""
}

// HasSkill reports whether this tool installs a companion agent skill.
func (c ToolConfig) HasSkill() bool {
	return c.Skill != nil && (strings.TrimSpace(c.Skill.Content) != "" || strings.TrimSpace(c.Skill.Source) != "")
}

// ToolSkillFile is a companion file bundled with a tool-attached skill.
type ToolSkillFile struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Executable bool   `json:"executable,omitempty"`
}

// ToolSkillConfig configures an optional agent skill (SKILL.md + companion
// files) installed into sandboxes whenever this tool is enabled.
type ToolSkillConfig struct {
	Slug        string          `json:"slug,omitempty"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Content     string          `json:"content,omitempty"`
	Files       []ToolSkillFile `json:"files,omitempty"`
	Source      string          `json:"source,omitempty"`
	SourcePath  string          `json:"sourcePath,omitempty"`
	SourceSkill string          `json:"sourceSkill,omitempty"`
	SourceRef   string          `json:"sourceRef,omitempty"`
	SourceURL   string          `json:"sourceUrl,omitempty"`
}

// ResolvedToolSkill is a tool-attached skill ready for delivery into sandboxes.
type ResolvedToolSkill struct {
	ToolID      string
	ToolSlug    string
	ToolName    string
	ToolScope   string
	Slug        string
	Name        string
	Description string
	Content     string
	Files       []ToolSkillFile
	Source      string
	SourceURL   string
}

// MCPConfig configures an MCP server (Streamable HTTP or local stdio) delivered
// to agent sessions alongside (or instead of) a CLI binary.
type MCPConfig struct {
	Transport string            `json:"transport"` // "http" | "stdio"
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
}

// ResolvedMCPServer is a ready-to-attach MCP server definition for one agent session.
type ResolvedMCPServer struct {
	Slug      string
	Name      string
	Transport string
	URL       string
	Headers   map[string]string
	Command   string
	Args      []string
	Env       map[string]string
}

// InstallConfig defines how the CLI binary is installed into the shared
// read-only org-clis ext4 layer. Leave empty when the binary is already baked
// into the base or custom image.
type InstallConfig struct {
	AptPackages []string `json:"aptPackages,omitempty"`
	Script      string   `json:"script,omitempty"`
}

// AuthConfig describes how users authenticate to the CLI and how credentials
// are delivered to sandboxes. It is the tool's default sign-in method;
// Alternatives lists further methods users can pick instead (one per mode).
type AuthConfig struct {
	Mode             string            `json:"mode"`
	Label            string            `json:"label,omitempty"`
	AllowOrgFallback bool              `json:"allowOrgFallback,omitempty"`
	HelpText         string            `json:"helpText,omitempty"`
	HelpURL          string            `json:"helpUrl,omitempty"`
	InSandbox        bool              `json:"inSandbox,omitempty"`
	Env              map[string]string `json:"env,omitempty"`
	Fields           []FieldSpec       `json:"fields,omitempty"`
	Egress           *EgressAuthConfig `json:"egress,omitempty"`
	Verify           *VerifyConfig     `json:"verify,omitempty"`
	OAuth            *OAuth2Config     `json:"oauth,omitempty"`
	CLILogin         *CLILoginConfig   `json:"cliLogin,omitempty"`
	File             *FileAuthConfig   `json:"file,omitempty"`
	Alternatives     []AuthConfig      `json:"alternatives,omitempty"`
}

// FileAuthConfig configures the file sign-in method: users paste the
// credential files a CLI writes on their own machine (for example
// ~/.config/gh/hosts.yml), and they are written into sandboxes as-is.
type FileAuthConfig struct {
	Paths []string `json:"paths"`
}

// Methods returns every sign-in method of a: the default first, then the
// alternatives. Returned methods carry no alternatives of their own.
func (a AuthConfig) Methods() []AuthConfig {
	out := make([]AuthConfig, 0, 1+len(a.Alternatives))
	primary := a
	primary.Alternatives = nil
	out = append(out, primary)
	for _, alt := range a.Alternatives {
		alt.Alternatives = nil
		alt.AllowOrgFallback = false
		out = append(out, alt)
	}
	return out
}

// Method returns the sign-in method using mode, if the tool offers one.
func (a AuthConfig) Method(mode string) (AuthConfig, bool) {
	for _, m := range a.Methods() {
		if m.Mode == mode {
			return m, true
		}
	}
	return AuthConfig{}, false
}

// MethodLabel is the display name of a sign-in method.
func MethodLabel(m AuthConfig) string {
	if strings.TrimSpace(m.Label) != "" {
		return m.Label
	}
	switch m.Mode {
	case AuthModeToken:
		return "Token"
	case AuthModeOAuth2:
		return "OAuth sign-in"
	case AuthModeCLILogin:
		return "CLI sign-in"
	case AuthModeFile:
		return "Credential file"
	default:
		return "None"
	}
}

// ForMode returns cfg narrowed to the sign-in method using mode: Auth becomes
// that method (without alternatives) and the method's env is merged over the
// tool's env. Variables only other methods set are cleared (set empty), so a
// value from elsewhere (an older boot, the image) cannot shadow the method in
// use: gh prefers a GH_TOKEN over the hosts.yml a browser sign-in wrote, and
// refuses to sign in while one is set. The default method is used when mode is
// empty or not offered.
func (c ToolConfig) ForMode(mode string) ToolConfig {
	m, ok := c.Auth.Method(mode)
	if !ok {
		m = c.Auth.Methods()[0]
	}
	if m.Mode == AuthModeToken {
		m.AllowOrgFallback = c.Auth.AllowOrgFallback
	} else {
		m.AllowOrgFallback = false
	}
	out := c
	out.Auth = m
	var cleared []string
	for _, other := range c.Auth.Methods() {
		if other.Mode == m.Mode {
			continue
		}
		for k := range other.Env {
			if _, set := c.Env[k]; !set {
				if _, set := m.Env[k]; !set {
					cleared = append(cleared, k)
				}
			}
		}
	}
	if len(m.Env) > 0 || len(cleared) > 0 {
		env := make(map[string]string, len(c.Env)+len(m.Env)+len(cleared))
		for _, k := range cleared {
			env[k] = ""
		}
		for k, v := range c.Env {
			env[k] = v
		}
		for k, v := range m.Env {
			env[k] = v
		}
		out.Env = env
	}
	return out
}

// FieldSpec defines one input field for token/API-key/basic-auth credentials.
type FieldSpec struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
}

// EgressAuthConfig tells the egress proxy which hosts and headers receive the
// real credential (so it never enters the sandbox).
type EgressAuthConfig struct {
	Hosts             []string `json:"hosts"`
	Header            string   `json:"header,omitempty"`
	Template          string   `json:"template,omitempty"`
	PlaceholderOnly   bool     `json:"placeholderOnly,omitempty"`
	PlaceholderPrefix string   `json:"placeholderPrefix,omitempty"`
	PathPrefixes      []string `json:"pathPrefixes,omitempty"`
}

// VerifyConfig optionally validates a token credential against an HTTP endpoint
// and extracts a non-revealing display label (such as an email or username).
type VerifyConfig struct {
	URL           string `json:"url"`
	Method        string `json:"method,omitempty"`
	LabelJSONPath string `json:"labelJsonPath,omitempty"`
}

// OAuth2Config configures standard OAuth2 / OIDC authentication.
// The client secret is stored separately encrypted in cli_tools.oauth_client_secret_ciphertext.
type OAuth2Config struct {
	Flow          string   `json:"flow,omitempty"`
	Issuer        string   `json:"issuer,omitempty"`
	AuthorizeURL  string   `json:"authorizeUrl,omitempty"`
	TokenURL      string   `json:"tokenUrl,omitempty"`
	DeviceAuthURL string   `json:"deviceAuthUrl,omitempty"`
	UserinfoURL   string   `json:"userinfoUrl,omitempty"`
	LabelJSONPath string   `json:"labelJsonPath,omitempty"`
	ClientID      string   `json:"clientId"`
	Scopes        []string `json:"scopes,omitempty"`
}

// CLILoginConfig configures interactive sign-in inside a throwaway $HOME,
// capturing the credential files written by the CLI.
type CLILoginConfig struct {
	Command         string            `json:"command"`
	CredentialPaths []string          `json:"credentialPaths"`
	Env             map[string]string `json:"env,omitempty"`
	URLPattern      string            `json:"urlPattern,omitempty"`
	CallbackMode    string            `json:"callbackMode,omitempty"`
}

// TokenPayload is the encrypted JSON payload for AuthModeToken credentials.
type TokenPayload struct {
	Fields map[string]string `json:"fields"`
}

// OAuth2Payload is the encrypted JSON payload for AuthModeOAuth2 credentials.
type OAuth2Payload struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken,omitempty"`
	TokenType    string `json:"tokenType,omitempty"`
	Scope        string `json:"scope,omitempty"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
}

// CLILoginPayload is the encrypted JSON payload for AuthModeCLILogin credentials.
type CLILoginPayload struct {
	Files map[string][]byte `json:"files"`
}

// ToolSummary pairs a DB cli_tools row with parsed config and metadata.
type ToolSummary struct {
	Row              db.CliTool
	Config           ToolConfig
	AllowedRoles     []string
	HasClientSecret  bool
	HasOrgCredential bool
	ConnectedUsers   int64
	OwnerEmail       string
	OwnerName        string
}

// Scope returns ScopePersonal when the tool is user-owned, else ScopeOrg.
func (s ToolSummary) Scope() string {
	if s.Row.OwnerID != "" {
		return ScopePersonal
	}
	return ScopeOrg
}

// UserToolStatus describes a tool from a specific user's point of view.
type UserToolStatus struct {
	Tool             ToolSummary
	Connected        bool
	Source           string // user | org_fallback | none
	Mode             string // auth mode of the credential in use ("" when not connected)
	Label            string
	InSandbox        bool
	UserEnabled      bool
	ExpiresAt        int64
	LastUsedAt       int64
	RefreshError     string
	HasOrgFallback   bool
	OrgFallbackLabel string
}

// Placeholder returns the deterministic non-secret placeholder string for slug.
func Placeholder(slug string, eg *EgressAuthConfig) string {
	prefix := ""
	if eg != nil {
		prefix = eg.PlaceholderPrefix
	}
	return prefix + PlaceholderPrefix + slug + "-token"
}

// IsInSandbox reports whether credentials for cfg must live inside the sandbox.
func IsInSandbox(cfg ToolConfig) bool {
	switch cfg.Auth.Mode {
	case AuthModeCLILogin, AuthModeFile:
		return true
	case AuthModeToken:
		return cfg.Auth.InSandbox || cfg.Auth.Egress == nil || len(cfg.Auth.Egress.Hosts) == 0
	default:
		return false
	}
}

// ParseToolConfig unmarshals config_json and allowed_roles_json from a DB row.
func ParseToolConfig(row db.CliTool) (ToolConfig, []string, error) {
	var cfg ToolConfig
	if strings.TrimSpace(row.ConfigJson) != "" {
		if err := json.Unmarshal([]byte(row.ConfigJson), &cfg); err != nil {
			return ToolConfig{}, nil, fmt.Errorf("parse cli tool %s config: %w", row.Slug, err)
		}
	}
	if cfg.Auth.Mode == "" {
		cfg.Auth.Mode = AuthModeNone
	}
	roles := []string{}
	if strings.TrimSpace(row.AllowedRolesJson) != "" {
		if err := json.Unmarshal([]byte(row.AllowedRolesJson), &roles); err != nil {
			return ToolConfig{}, nil, fmt.Errorf("parse roles for cli tool %s: %w", row.Slug, err)
		}
	}
	return cfg, roles, nil
}

// RoleAllowed reports whether a user with roles may use a tool restricted to
// allowedRoles: the admin role always may, and an empty list allows anyone.
func RoleAllowed(roles []string, allowedRoles []string) bool {
	if len(roles) == 0 {
		return false
	}
	if slices.Contains(roles, "admin") || len(allowedRoles) == 0 {
		return true
	}
	for _, r := range roles {
		if slices.Contains(allowedRoles, strings.ToLower(strings.TrimSpace(r))) {
			return true
		}
	}
	return false
}

// ValidateTool validates and normalizes an org-scoped tool's fields and configuration.
func ValidateTool(slug, name, description *string, cfg *ToolConfig, allowedRoles *[]string) error {
	return ValidateToolForScope("", slug, name, description, cfg, allowedRoles)
}

// ValidateToolForScope validates and normalizes a tool's fields and configuration.
// Personal tools (ownerID != "") disallow aptPackages (which require root in the shared
// org layer) and org-fallback credentials.
func ValidateToolForScope(ownerID string, slug, name, description *string, cfg *ToolConfig, allowedRoles *[]string) error {
	*slug = strings.ToLower(strings.TrimSpace(*slug))
	if !slugRe.MatchString(*slug) {
		return fmt.Errorf("%w: slug must be lowercase letters, digits and hyphens (1-40 chars)", ErrValidation)
	}
	if *slug == "agenthold" {
		return fmt.Errorf("%w: slug %q is reserved", ErrValidation, *slug)
	}
	*name = strings.TrimSpace(*name)
	if *name == "" || len(*name) > 80 {
		return fmt.Errorf("%w: name must be 1 to 80 characters", ErrValidation)
	}
	*description = strings.TrimSpace(*description)
	if len(*description) > 500 {
		return fmt.Errorf("%w: description must be at most 500 characters", ErrValidation)
	}
	cfg.Instructions = strings.TrimSpace(cfg.Instructions)
	if len(cfg.Instructions) > 2000 {
		return fmt.Errorf("%w: instructions must be at most 2000 characters", ErrValidation)
	}

	// Install config
	if len(cfg.Install.Script) > MaxInstallScriptBytes {
		return fmt.Errorf("%w: install script exceeds %d bytes", ErrValidation, MaxInstallScriptBytes)
	}
	if strings.ContainsRune(cfg.Install.Script, '\x00') {
		return fmt.Errorf("%w: install script contains NUL byte", ErrValidation)
	}
	if len(cfg.Install.AptPackages) > 50 {
		return fmt.Errorf("%w: at most 50 apt packages per tool", ErrValidation)
	}
	seenPkg := map[string]bool{}
	var cleanPkgs []string
	for _, p := range cfg.Install.AptPackages {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !aptPkgRe.MatchString(p) {
			return fmt.Errorf("%w: invalid apt package %q", ErrValidation, p)
		}
		if !seenPkg[p] {
			seenPkg[p] = true
			cleanPkgs = append(cleanPkgs, p)
		}
	}
	if ownerID != "" && len(cleanPkgs) > 0 {
		return fmt.Errorf("%w: personal tools cannot specify aptPackages (use install.script into ~/.local/bin, or ask an admin to promote the tool)", ErrValidation)
	}
	cfg.Install.AptPackages = cleanPkgs

	// Env
	if len(cfg.Env) > MaxEnvPerTool {
		return fmt.Errorf("%w: at most %d environment variables", ErrValidation, MaxEnvPerTool)
	}
	cleanEnv := make(map[string]string, len(cfg.Env))
	for k, v := range cfg.Env {
		k = strings.TrimSpace(k)
		if !envKeyRe.MatchString(k) {
			return fmt.Errorf("%w: invalid environment variable %q", ErrValidation, k)
		}
		if strings.ContainsAny(v, "\x00\r\n") {
			return fmt.Errorf("%w: environment variable %q must be single-line", ErrValidation, k)
		}
		cleanEnv[k] = v
	}
	cfg.Env = cleanEnv

	// Files
	if len(cfg.Files) > MaxFilesPerTool {
		return fmt.Errorf("%w: at most %d preset files", ErrValidation, MaxFilesPerTool)
	}
	cleanFiles := make(map[string]string, len(cfg.Files))
	for p, body := range cfg.Files {
		cp, err := CleanRelPath(p)
		if err != nil {
			return fmt.Errorf("%w: file %q: %w", ErrValidation, p, err)
		}
		if len(body) > MaxFileContentBytes {
			return fmt.Errorf("%w: file %q exceeds %d bytes", ErrValidation, cp, MaxFileContentBytes)
		}
		cleanFiles[cp] = body
	}
	cfg.Files = cleanFiles

	// MCP server config (optional)
	if cfg.MCP != nil {
		if err := validateMCPConfig(cfg.MCP); err != nil {
			return err
		}
		if cfg.MCP.Transport == "" {
			cfg.MCP = nil
		}
	}

	// Optional companion skill config
	if cfg.Skill != nil {
		if err := validateToolSkillConfig(*slug, *name, cfg.Skill); err != nil {
			return err
		}
		if strings.TrimSpace(cfg.Skill.Content) == "" && strings.TrimSpace(cfg.Skill.Source) == "" {
			cfg.Skill = nil
		}
	}

	// Allowed roles (none: everybody)
	cleanRoles := []string{}
	for _, r := range *allowedRoles {
		r, ok := authz.ParseRoleName(r)
		if !ok || r == authz.DisabledRole {
			return fmt.Errorf("%w: invalid role name %q", ErrValidation, r)
		}
		if !slices.Contains(cleanRoles, r) {
			cleanRoles = append(cleanRoles, r)
		}
	}
	*allowedRoles = cleanRoles

	// Auth config
	if ownerID != "" {
		cfg.Auth.AllowOrgFallback = false
	}
	if err := validateAuthConfig(&cfg.Auth); err != nil {
		return err
	}
	return nil
}

func validateToolSkillConfig(toolSlug, toolName string, sk *ToolSkillConfig) error {
	sk.Slug = strings.ToLower(strings.TrimSpace(sk.Slug))
	sk.Name = strings.TrimSpace(sk.Name)
	sk.Description = strings.TrimSpace(sk.Description)
	sk.Source = strings.TrimSpace(sk.Source)
	sk.SourcePath = strings.Trim(strings.TrimSpace(sk.SourcePath), "/")
	sk.SourceSkill = strings.TrimSpace(sk.SourceSkill)
	sk.SourceRef = strings.TrimSpace(sk.SourceRef)
	sk.SourceURL = strings.TrimSpace(sk.SourceURL)

	if strings.TrimSpace(sk.Content) == "" && sk.Source == "" {
		return nil
	}
	if sk.Slug == "" {
		sk.Slug = toolSlug
	}
	if !skillSlugRe.MatchString(sk.Slug) {
		return fmt.Errorf("%w: skill.slug %q must match ^[a-z0-9][a-z0-9_-]{0,63}$", ErrValidation, sk.Slug)
	}
	if sk.Name == "" {
		sk.Name = toolName
	}
	if len(sk.Content) > MaxFileContentBytes {
		return fmt.Errorf("%w: skill.content exceeds %d bytes", ErrValidation, MaxFileContentBytes)
	}
	if !utf8.ValidString(sk.Content) {
		return fmt.Errorf("%w: skill.content must be valid UTF-8", ErrValidation)
	}
	if len(sk.Files) > 100 {
		return fmt.Errorf("%w: at most 100 companion skill files are allowed", ErrValidation)
	}
	total := len(sk.Content)
	seen := make(map[string]bool, len(sk.Files))
	clean := make([]ToolSkillFile, 0, len(sk.Files))
	for _, f := range sk.Files {
		cp, err := CleanRelPath(f.Path)
		if err != nil {
			return fmt.Errorf("%w: skill file %q: %w", ErrValidation, f.Path, err)
		}
		if strings.EqualFold(cp, "SKILL.md") {
			return fmt.Errorf("%w: skill file cannot overwrite SKILL.md", ErrValidation)
		}
		if seen[cp] {
			return fmt.Errorf("%w: duplicate skill file %q", ErrValidation, cp)
		}
		if len(f.Content) > MaxFileContentBytes {
			return fmt.Errorf("%w: skill file %q exceeds %d bytes", ErrValidation, cp, MaxFileContentBytes)
		}
		if !utf8.ValidString(f.Content) {
			return fmt.Errorf("%w: skill file %q must be valid UTF-8", ErrValidation, cp)
		}
		total += len(f.Content)
		if total > MaxCapturedTotalBytes {
			return fmt.Errorf("%w: total skill size exceeds %d bytes", ErrValidation, MaxCapturedTotalBytes)
		}
		seen[cp] = true
		clean = append(clean, ToolSkillFile{Path: cp, Content: f.Content, Executable: f.Executable})
	}
	sk.Files = clean
	return nil
}

func validateMCPConfig(m *MCPConfig) error {
	m.Transport = strings.ToLower(strings.TrimSpace(m.Transport))
	if m.Transport == "" {
		return nil
	}
	switch m.Transport {
	case MCPTransportHTTP:
		m.URL = strings.TrimSpace(m.URL)
		if m.URL == "" {
			return fmt.Errorf("%w: mcp.url is required for http transport", ErrValidation)
		}
		if err := validateHTTPURL(m.URL); err != nil {
			return fmt.Errorf("%w: mcp.url: %w", ErrValidation, err)
		}
		if len(m.Headers) > MaxMCPHeadersPerTool {
			return fmt.Errorf("%w: at most %d mcp headers", ErrValidation, MaxMCPHeadersPerTool)
		}
		cleanHeaders := make(map[string]string, len(m.Headers))
		for k, v := range m.Headers {
			k = strings.TrimSpace(k)
			if k == "" || strings.ContainsAny(k, " :\r\n\x00") {
				return fmt.Errorf("%w: invalid mcp header %q", ErrValidation, k)
			}
			if strings.ContainsAny(v, "\x00\r\n") {
				return fmt.Errorf("%w: mcp header %q value must be single-line", ErrValidation, k)
			}
			cleanHeaders[k] = v
		}
		m.Headers = cleanHeaders
		m.Command = ""
		m.Args = nil
		m.Env = nil
		return nil

	case MCPTransportStdio:
		m.Command = strings.TrimSpace(m.Command)
		if m.Command == "" {
			return fmt.Errorf("%w: mcp.command is required for stdio transport", ErrValidation)
		}
		if strings.ContainsAny(m.Command, "\x00\r\n") {
			return fmt.Errorf("%w: mcp.command must be single-line", ErrValidation)
		}
		if len(m.Args) > MaxMCPArgsPerTool {
			return fmt.Errorf("%w: at most %d mcp args", ErrValidation, MaxMCPArgsPerTool)
		}
		for _, a := range m.Args {
			if strings.ContainsRune(a, '\x00') {
				return fmt.Errorf("%w: mcp.args contains NUL byte", ErrValidation)
			}
		}
		if len(m.Env) > MaxEnvPerTool {
			return fmt.Errorf("%w: at most %d mcp env variables", ErrValidation, MaxEnvPerTool)
		}
		cleanEnv := make(map[string]string, len(m.Env))
		for k, v := range m.Env {
			k = strings.TrimSpace(k)
			if !envKeyRe.MatchString(k) {
				return fmt.Errorf("%w: invalid mcp env key %q", ErrValidation, k)
			}
			if strings.ContainsAny(v, "\x00\r\n") {
				return fmt.Errorf("%w: mcp env %q must be single-line", ErrValidation, k)
			}
			cleanEnv[k] = v
		}
		m.Env = cleanEnv
		m.URL = ""
		m.Headers = nil
		return nil

	default:
		return fmt.Errorf("%w: mcp.transport must be %q or %q", ErrValidation, MCPTransportHTTP, MCPTransportStdio)
	}
}

func validateAuthConfig(a *AuthConfig) error {
	alts := a.Alternatives
	a.Alternatives = nil
	if err := validateAuthMethod(a); err != nil {
		return err
	}
	if len(alts) == 0 {
		return nil
	}
	if a.Mode == AuthModeNone {
		return fmt.Errorf("%w: a tool without authentication cannot have alternative sign-in methods", ErrValidation)
	}
	seen := map[string]bool{a.Mode: true}
	for i := range alts {
		alt := &alts[i]
		if len(alt.Alternatives) > 0 {
			return fmt.Errorf("%w: alternative sign-in methods cannot have alternatives", ErrValidation)
		}
		alt.AllowOrgFallback = false
		if err := validateAuthMethod(alt); err != nil {
			return fmt.Errorf("alternative %d: %w", i+1, err)
		}
		if alt.Mode == AuthModeNone {
			return fmt.Errorf("%w: alternative sign-in methods need an auth mode", ErrValidation)
		}
		if seen[alt.Mode] {
			return fmt.Errorf("%w: each sign-in method needs a different auth mode (%q is used twice)", ErrValidation, alt.Mode)
		}
		seen[alt.Mode] = true
	}
	a.Alternatives = alts
	if a.AllowOrgFallback && !seen[AuthModeToken] {
		a.AllowOrgFallback = false
	}
	return nil
}

func validateAuthMethod(a *AuthConfig) error {
	a.Mode = strings.ToLower(strings.TrimSpace(a.Mode))
	if a.Mode == "" {
		a.Mode = AuthModeNone
	}
	a.Label = strings.TrimSpace(a.Label)
	a.HelpText = strings.TrimSpace(a.HelpText)
	a.HelpURL = strings.TrimSpace(a.HelpURL)
	if len(a.Env) > MaxEnvPerTool {
		return fmt.Errorf("%w: at most %d auth env variables", ErrValidation, MaxEnvPerTool)
	}
	if len(a.Env) > 0 {
		cleanEnv := make(map[string]string, len(a.Env))
		for k, v := range a.Env {
			k = strings.TrimSpace(k)
			if !envKeyRe.MatchString(k) {
				return fmt.Errorf("%w: invalid auth env key %q", ErrValidation, k)
			}
			if strings.ContainsAny(v, "\x00\r\n") {
				return fmt.Errorf("%w: auth env %q must be single-line", ErrValidation, k)
			}
			cleanEnv[k] = v
		}
		a.Env = cleanEnv
	}
	if a.HelpURL != "" {
		if err := validateHTTPURL(a.HelpURL); err != nil {
			return fmt.Errorf("%w: helpUrl: %w", ErrValidation, err)
		}
	}

	switch a.Mode {
	case AuthModeNone:
		a.AllowOrgFallback = false
		return nil

	case AuthModeToken:
		if len(a.Fields) == 0 {
			a.Fields = []FieldSpec{{Name: "token", Label: "API Token", Secret: true, Required: true}}
		}
		seen := map[string]bool{}
		for i := range a.Fields {
			f := &a.Fields[i]
			f.Name = strings.TrimSpace(f.Name)
			f.Label = strings.TrimSpace(f.Label)
			if !fieldRe.MatchString(f.Name) {
				return fmt.Errorf("%w: invalid field name %q", ErrValidation, f.Name)
			}
			if seen[f.Name] {
				return fmt.Errorf("%w: duplicate field name %q", ErrValidation, f.Name)
			}
			seen[f.Name] = true
			if f.Label == "" {
				f.Label = f.Name
			}
		}
		if !a.InSandbox {
			if a.Egress == nil || len(a.Egress.Hosts) == 0 {
				return fmt.Errorf("%w: token mode requires egress hosts (or enable inSandbox)", ErrValidation)
			}
			if err := validateEgressConfig(a.Egress, a.Fields); err != nil {
				return err
			}
		}
		if a.Verify != nil && strings.TrimSpace(a.Verify.URL) != "" {
			if err := validateHTTPURL(a.Verify.URL); err != nil {
				return fmt.Errorf("%w: verify.url: %w", ErrValidation, err)
			}
			if a.Verify.Method == "" {
				a.Verify.Method = http.MethodGet
			}
			a.Verify.Method = strings.ToUpper(strings.TrimSpace(a.Verify.Method))
			if a.Verify.Method != http.MethodGet && a.Verify.Method != http.MethodPost && a.Verify.Method != http.MethodHead {
				return fmt.Errorf("%w: verify.method must be GET, POST, or HEAD", ErrValidation)
			}
		}
		return nil

	case AuthModeOAuth2:
		if a.OAuth == nil {
			return fmt.Errorf("%w: oauth2 mode requires oauth configuration", ErrValidation)
		}
		o := a.OAuth
		o.Flow = strings.ToLower(strings.TrimSpace(o.Flow))
		if o.Flow == "" {
			o.Flow = OAuthFlowAuthCode
		}
		if o.Flow != OAuthFlowAuthCode && o.Flow != OAuthFlowDevice {
			return fmt.Errorf("%w: oauth.flow must be authorization_code or device", ErrValidation)
		}
		o.ClientID = strings.TrimSpace(o.ClientID)
		if o.ClientID == "" {
			return fmt.Errorf("%w: oauth.clientId is required", ErrValidation)
		}
		o.Issuer = strings.TrimSpace(o.Issuer)
		o.AuthorizeURL = strings.TrimSpace(o.AuthorizeURL)
		o.TokenURL = strings.TrimSpace(o.TokenURL)
		o.DeviceAuthURL = strings.TrimSpace(o.DeviceAuthURL)
		o.UserinfoURL = strings.TrimSpace(o.UserinfoURL)
		for _, pair := range [][2]string{
			{"issuer", o.Issuer},
			{"authorizeUrl", o.AuthorizeURL},
			{"tokenUrl", o.TokenURL},
			{"deviceAuthUrl", o.DeviceAuthURL},
			{"userinfoUrl", o.UserinfoURL},
		} {
			if pair[1] != "" {
				if err := validateHTTPURL(pair[1]); err != nil {
					return fmt.Errorf("%w: oauth.%s: %w", ErrValidation, pair[0], err)
				}
			}
		}
		if o.Issuer == "" {
			if o.TokenURL == "" {
				return fmt.Errorf("%w: oauth.tokenUrl or oauth.issuer is required", ErrValidation)
			}
			if o.Flow == OAuthFlowAuthCode && o.AuthorizeURL == "" {
				return fmt.Errorf("%w: oauth.authorizeUrl or oauth.issuer is required", ErrValidation)
			}
			if o.Flow == OAuthFlowDevice && o.DeviceAuthURL == "" {
				return fmt.Errorf("%w: oauth.deviceAuthUrl or oauth.issuer is required", ErrValidation)
			}
		}
		if a.Egress == nil || len(a.Egress.Hosts) == 0 {
			return fmt.Errorf("%w: oauth2 mode requires egress hosts", ErrValidation)
		}
		return validateEgressConfig(a.Egress, nil)

	case AuthModeCLILogin:
		if a.CLILogin == nil {
			return fmt.Errorf("%w: cli_login mode requires cliLogin configuration", ErrValidation)
		}
		cl := a.CLILogin
		cl.Command = strings.TrimSpace(cl.Command)
		if cl.Command == "" {
			return fmt.Errorf("%w: cliLogin.command is required", ErrValidation)
		}
		if strings.ContainsRune(cl.Command, '\x00') {
			return fmt.Errorf("%w: cliLogin.command contains NUL byte", ErrValidation)
		}
		if len(cl.CredentialPaths) == 0 {
			return fmt.Errorf("%w: cliLogin.credentialPaths requires at least one path", ErrValidation)
		}
		cleanPaths := make([]string, 0, len(cl.CredentialPaths))
		for _, p := range cl.CredentialPaths {
			cp, err := CleanRelPath(p)
			if err != nil {
				return fmt.Errorf("%w: cliLogin.credentialPaths %q: %w", ErrValidation, p, err)
			}
			if !slices.Contains(cleanPaths, cp) {
				cleanPaths = append(cleanPaths, cp)
			}
		}
		cl.CredentialPaths = cleanPaths
		if cl.URLPattern != "" {
			if _, err := regexp.Compile(cl.URLPattern); err != nil {
				return fmt.Errorf("%w: cliLogin.urlPattern: %w", ErrValidation, err)
			}
		}
		cl.CallbackMode = strings.ToLower(strings.TrimSpace(cl.CallbackMode))
		if cl.CallbackMode == "" {
			cl.CallbackMode = CLILoginCallbackAuto
		}
		switch cl.CallbackMode {
		case CLILoginCallbackAuto, CLILoginCallbackStdin, CLILoginCallbackLocalhostReplay, CLILoginCallbackPoll:
		default:
			return fmt.Errorf("%w: invalid cliLogin.callbackMode %q", ErrValidation, cl.CallbackMode)
		}
		cleanEnv := map[string]string{}
		for k, v := range cl.Env {
			k = strings.TrimSpace(k)
			if !envKeyRe.MatchString(k) {
				return fmt.Errorf("%w: invalid cliLogin.env key %q", ErrValidation, k)
			}
			if strings.ContainsAny(v, "\x00\r\n") {
				return fmt.Errorf("%w: cliLogin.env %q must be single-line", ErrValidation, k)
			}
			cleanEnv[k] = v
		}
		cl.Env = cleanEnv
		a.InSandbox = true
		return nil

	case AuthModeFile:
		if a.File == nil || len(a.File.Paths) == 0 {
			return fmt.Errorf("%w: file mode requires at least one file path", ErrValidation)
		}
		cleanPaths := make([]string, 0, len(a.File.Paths))
		for _, p := range a.File.Paths {
			cp, err := CleanRelPath(p)
			if err != nil {
				return fmt.Errorf("%w: file.paths %q: %w", ErrValidation, p, err)
			}
			if !slices.Contains(cleanPaths, cp) {
				cleanPaths = append(cleanPaths, cp)
			}
		}
		if len(cleanPaths) > MaxFilesPerTool {
			return fmt.Errorf("%w: at most %d credential files", ErrValidation, MaxFilesPerTool)
		}
		a.File.Paths = cleanPaths
		a.InSandbox = true
		a.AllowOrgFallback = false
		return nil

	default:
		return fmt.Errorf("%w: unknown auth mode %q", ErrValidation, a.Mode)
	}
}

func validateEgressConfig(eg *EgressAuthConfig, fields []FieldSpec) error {
	var cleanHosts []string
	for _, h := range eg.Hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		if !slices.Contains(cleanHosts, h) {
			cleanHosts = append(cleanHosts, h)
		}
	}
	if len(cleanHosts) == 0 {
		return fmt.Errorf("%w: at least one egress host is required", ErrValidation)
	}
	eg.Hosts = cleanHosts
	eg.Header = strings.TrimSpace(eg.Header)
	if eg.Header != "" {
		if strings.ContainsAny(eg.Header, " :\r\n") {
			return fmt.Errorf("%w: egress header %q is invalid", ErrValidation, eg.Header)
		}
	}
	// Validate hosts through secrets.Rule.Validate using a placeholder header when header is blank.
	checkHeader := eg.Header
	if checkHeader == "" {
		checkHeader = "Authorization"
	}
	r := secrets.Rule{Hosts: eg.Hosts, Header: checkHeader, Template: "{{.Value}}"}
	if err := r.Validate(); err != nil {
		return fmt.Errorf("%w: egress: %w", ErrValidation, err)
	}
	if eg.Template != "" {
		// Validate template syntax with dummy field values.
		sample := map[string]string{"Value": "sample", "value": "sample", "token": "sample"}
		for _, f := range fields {
			sample[f.Name] = "sample"
		}
		if _, err := RenderHeaderTemplate(eg.Template, sample); err != nil {
			return fmt.Errorf("%w: egress.template: %w", ErrValidation, err)
		}
	}
	if strings.ContainsAny(eg.PlaceholderPrefix, "\r\n\x00 ") {
		return fmt.Errorf("%w: egress.placeholderPrefix must not contain spaces or line breaks", ErrValidation)
	}
	return nil
}

// CleanRelPath validates and cleans a home-relative file path.
func CleanRelPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("path is empty")
	}
	if strings.ContainsAny(p, "\x00\r\n") {
		return "", errors.New("path contains invalid characters")
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") {
		return "", errors.New("path must be relative to home (for example .config/gcx/config.yaml)")
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("path must stay inside home")
	}
	return cleaned, nil
}

func validateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("must be a valid http(s) URL")
	}
	return nil
}

var headerTemplateFuncs = template.FuncMap{
	"base64": func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) },
}

// RenderHeaderTemplate renders an egress header template using field values.
func RenderHeaderTemplate(tmpl string, data map[string]string) (string, error) {
	if strings.TrimSpace(tmpl) == "" {
		if v, ok := data["Value"]; ok {
			return v, nil
		}
		return "", nil
	}
	t, err := template.New("hdr").Funcs(headerTemplateFuncs).Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	out := buf.String()
	if strings.ContainsAny(out, "\r\n") {
		return "", errors.New("rendered header contains line break")
	}
	return out, nil
}

// RenderSimpleTemplate substitutes {{placeholder}}, {{user.email}}, {{user.name}},
// and {{field.<name>}} in preset env vars and config files.
func RenderSimpleTemplate(src string, vars map[string]string) string {
	if !strings.Contains(src, "{{") {
		return src
	}
	pairs := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		pairs = append(pairs, "{{"+k+"}}", v)
	}
	return strings.NewReplacer(pairs...).Replace(src)
}

// JSONPathString extracts a dotted path (like "email" or "user.login") from a
// JSON object, returning "" if absent or non-scalar.
func JSONPathString(data []byte, dotted string) string {
	dotted = strings.TrimSpace(dotted)
	if dotted == "" || len(data) == 0 {
		return ""
	}
	var cur any
	if err := json.Unmarshal(data, &cur); err != nil {
		return ""
	}
	for _, seg := range strings.Split(dotted, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = m[seg]
		if !ok {
			return ""
		}
	}
	switch v := cur.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return fmt.Sprintf("%v", v)
	default:
		return ""
	}
}
