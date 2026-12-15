package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/clis"
)

func mapCLIErr(err error) error {
	switch {
	case errors.Is(err, clis.ErrNotFound), errors.Is(err, clis.ErrCredentialNotSet), errors.Is(err, clis.ErrFlowNotFound):
		return errNotFound
	case errors.Is(err, clis.ErrNotAllowed):
		return errStatus(http.StatusForbidden, err.Error())
	case errors.Is(err, clis.ErrSlugTaken):
		return errStatus(http.StatusConflict, err.Error())
	case errors.Is(err, clis.ErrValidation):
		return badRequest(err.Error())
	default:
		return err
	}
}

func apiCLIToolConfig(cfg clis.ToolConfig) gen.CLIToolConfig {
	out := gen.CLIToolConfig{}
	if len(cfg.Install.AptPackages) > 0 || cfg.Install.Script != "" {
		inst := &gen.CLIInstallConfig{}
		if len(cfg.Install.AptPackages) > 0 {
			pkgs := append([]string{}, cfg.Install.AptPackages...)
			inst.AptPackages = &pkgs
		}
		if cfg.Install.Script != "" {
			sc := cfg.Install.Script
			inst.Script = &sc
		}
		out.Install = inst
	}
	if cfg.Instructions != "" {
		s := cfg.Instructions
		out.Instructions = &s
	}
	if len(cfg.Env) > 0 {
		m := make(map[string]string, len(cfg.Env))
		for k, v := range cfg.Env {
			m[k] = v
		}
		out.Env = &m
	}
	if len(cfg.Files) > 0 {
		m := make(map[string]string, len(cfg.Files))
		for k, v := range cfg.Files {
			m[k] = v
		}
		out.Files = &m
	}
	if cfg.MCP != nil && cfg.MCP.Transport != "" {
		mc := &gen.CLIMCPConfig{
			Transport: gen.CLIMCPConfigTransport(cfg.MCP.Transport),
		}
		if cfg.MCP.URL != "" {
			s := cfg.MCP.URL
			mc.Url = &s
		}
		if len(cfg.MCP.Headers) > 0 {
			m := make(map[string]string, len(cfg.MCP.Headers))
			for k, v := range cfg.MCP.Headers {
				m[k] = v
			}
			mc.Headers = &m
		}
		if cfg.MCP.Command != "" {
			s := cfg.MCP.Command
			mc.Command = &s
		}
		if len(cfg.MCP.Args) > 0 {
			args := append([]string{}, cfg.MCP.Args...)
			mc.Args = &args
		}
		if len(cfg.MCP.Env) > 0 {
			m := make(map[string]string, len(cfg.MCP.Env))
			for k, v := range cfg.MCP.Env {
				m[k] = v
			}
			mc.Env = &m
		}
		out.Mcp = mc
	}
	if cfg.Skill != nil && (cfg.Skill.Content != "" || cfg.Skill.Source != "") {
		sk := &gen.CLIToolSkillConfig{}
		if cfg.Skill.Slug != "" {
			s := cfg.Skill.Slug
			sk.Slug = &s
		}
		if cfg.Skill.Name != "" {
			s := cfg.Skill.Name
			sk.Name = &s
		}
		if cfg.Skill.Description != "" {
			s := cfg.Skill.Description
			sk.Description = &s
		}
		if cfg.Skill.Content != "" {
			s := cfg.Skill.Content
			sk.Content = &s
		}
		if len(cfg.Skill.Files) > 0 {
			files := make([]gen.SkillFile, 0, len(cfg.Skill.Files))
			for _, f := range cfg.Skill.Files {
				gf := gen.SkillFile{Path: f.Path, Content: f.Content}
				if f.Executable {
					v := true
					gf.Executable = &v
				}
				files = append(files, gf)
			}
			sk.Files = &files
		}
		if cfg.Skill.Source != "" {
			s := cfg.Skill.Source
			sk.Source = &s
		}
		if cfg.Skill.SourcePath != "" {
			s := cfg.Skill.SourcePath
			sk.SourcePath = &s
		}
		if cfg.Skill.SourceSkill != "" {
			s := cfg.Skill.SourceSkill
			sk.SourceSkill = &s
		}
		if cfg.Skill.SourceRef != "" {
			s := cfg.Skill.SourceRef
			sk.SourceRef = &s
		}
		if cfg.Skill.SourceURL != "" {
			s := cfg.Skill.SourceURL
			sk.SourceUrl = &s
		}
		out.Skill = sk
	}
	out.Auth = apiCLIAuthConfig(cfg.Auth)
	return out
}

func apiCLIAuthConfig(a clis.AuthConfig) gen.CLIAuthConfig {
	out := gen.CLIAuthConfig{Mode: gen.CLIAuthConfigMode(a.Mode)}
	if a.Label != "" {
		s := a.Label
		out.Label = &s
	}
	if len(a.Env) > 0 {
		m := make(map[string]string, len(a.Env))
		for k, v := range a.Env {
			m[k] = v
		}
		out.Env = &m
	}
	if a.File != nil {
		out.File = &gen.CLIFileAuthConfig{Paths: append([]string{}, a.File.Paths...)}
	}
	if len(a.Alternatives) > 0 {
		alts := make([]gen.CLIAuthConfig, 0, len(a.Alternatives))
		for _, alt := range a.Alternatives {
			alts = append(alts, apiCLIAuthConfig(alt))
		}
		out.Alternatives = &alts
	}
	if a.AllowOrgFallback {
		v := true
		out.AllowOrgFallback = &v
	}
	if a.HelpText != "" {
		s := a.HelpText
		out.HelpText = &s
	}
	if a.HelpURL != "" {
		s := a.HelpURL
		out.HelpUrl = &s
	}
	if a.InSandbox {
		v := true
		out.InSandbox = &v
	}
	if len(a.Fields) > 0 {
		fields := apiCLIFields(a.Fields)
		out.Fields = &fields
	}
	if a.Egress != nil {
		eg := &gen.CLIEgressAuthConfig{Hosts: append([]string{}, a.Egress.Hosts...)}
		if a.Egress.Header != "" {
			s := a.Egress.Header
			eg.Header = &s
		}
		if a.Egress.Template != "" {
			s := a.Egress.Template
			eg.Template = &s
		}
		if a.Egress.PlaceholderOnly {
			v := true
			eg.PlaceholderOnly = &v
		}
		if a.Egress.PlaceholderPrefix != "" {
			s := a.Egress.PlaceholderPrefix
			eg.PlaceholderPrefix = &s
		}
		if len(a.Egress.PathPrefixes) > 0 {
			p := append([]string{}, a.Egress.PathPrefixes...)
			eg.PathPrefixes = &p
		}
		out.Egress = eg
	}
	if a.Verify != nil && a.Verify.URL != "" {
		ver := &gen.CLIVerifyConfig{Url: a.Verify.URL}
		if a.Verify.Method != "" {
			s := a.Verify.Method
			ver.Method = &s
		}
		if a.Verify.LabelJSONPath != "" {
			s := a.Verify.LabelJSONPath
			ver.LabelJsonPath = &s
		}
		out.Verify = ver
	}
	if a.OAuth != nil {
		oa := &gen.CLIOAuth2Config{ClientId: a.OAuth.ClientID}
		if a.OAuth.Flow != "" {
			f := gen.CLIOAuth2ConfigFlow(a.OAuth.Flow)
			oa.Flow = &f
		}
		if a.OAuth.Issuer != "" {
			s := a.OAuth.Issuer
			oa.Issuer = &s
		}
		if a.OAuth.AuthorizeURL != "" {
			s := a.OAuth.AuthorizeURL
			oa.AuthorizeUrl = &s
		}
		if a.OAuth.TokenURL != "" {
			s := a.OAuth.TokenURL
			oa.TokenUrl = &s
		}
		if a.OAuth.DeviceAuthURL != "" {
			s := a.OAuth.DeviceAuthURL
			oa.DeviceAuthUrl = &s
		}
		if a.OAuth.UserinfoURL != "" {
			s := a.OAuth.UserinfoURL
			oa.UserinfoUrl = &s
		}
		if a.OAuth.LabelJSONPath != "" {
			s := a.OAuth.LabelJSONPath
			oa.LabelJsonPath = &s
		}
		if len(a.OAuth.Scopes) > 0 {
			sc := append([]string{}, a.OAuth.Scopes...)
			oa.Scopes = &sc
		}
		out.Oauth = oa
	}
	if a.CLILogin != nil {
		cl := &gen.CLILoginConfig{
			Command:         a.CLILogin.Command,
			CredentialPaths: append([]string{}, a.CLILogin.CredentialPaths...),
		}
		if len(a.CLILogin.Env) > 0 {
			m := make(map[string]string, len(a.CLILogin.Env))
			for k, v := range a.CLILogin.Env {
				m[k] = v
			}
			cl.Env = &m
		}
		if a.CLILogin.URLPattern != "" {
			s := a.CLILogin.URLPattern
			cl.UrlPattern = &s
		}
		if a.CLILogin.CallbackMode != "" {
			cm := gen.CLILoginConfigCallbackMode(a.CLILogin.CallbackMode)
			cl.CallbackMode = &cm
		}
		out.CliLogin = cl
	}
	return out
}

func apiCLIFields(fields []clis.FieldSpec) []gen.CLIFieldSpec {
	out := make([]gen.CLIFieldSpec, 0, len(fields))
	for _, f := range fields {
		gf := gen.CLIFieldSpec{Name: f.Name, Label: f.Label}
		if f.Placeholder != "" {
			s := f.Placeholder
			gf.Placeholder = &s
		}
		if f.Secret {
			v := true
			gf.Secret = &v
		}
		if f.Required {
			v := true
			gf.Required = &v
		}
		if f.Default != "" {
			s := f.Default
			gf.Default = &s
		}
		out = append(out, gf)
	}
	return out
}

func fromGenCLIToolConfig(in gen.CLIToolConfig) clis.ToolConfig {
	cfg := clis.ToolConfig{}
	if in.Install != nil {
		if in.Install.AptPackages != nil {
			cfg.Install.AptPackages = *in.Install.AptPackages
		}
		if in.Install.Script != nil {
			cfg.Install.Script = *in.Install.Script
		}
	}
	if in.Instructions != nil {
		cfg.Instructions = *in.Instructions
	}
	if in.Env != nil {
		cfg.Env = *in.Env
	}
	if in.Files != nil {
		cfg.Files = *in.Files
	}
	if in.Mcp != nil && in.Mcp.Transport != "" {
		mc := &clis.MCPConfig{
			Transport: string(in.Mcp.Transport),
		}
		if in.Mcp.Url != nil {
			mc.URL = *in.Mcp.Url
		}
		if in.Mcp.Headers != nil {
			mc.Headers = *in.Mcp.Headers
		}
		if in.Mcp.Command != nil {
			mc.Command = *in.Mcp.Command
		}
		if in.Mcp.Args != nil {
			mc.Args = *in.Mcp.Args
		}
		if in.Mcp.Env != nil {
			mc.Env = *in.Mcp.Env
		}
		cfg.MCP = mc
	}
	if in.Skill != nil {
		sk := &clis.ToolSkillConfig{}
		if in.Skill.Slug != nil {
			sk.Slug = *in.Skill.Slug
		}
		if in.Skill.Name != nil {
			sk.Name = *in.Skill.Name
		}
		if in.Skill.Description != nil {
			sk.Description = *in.Skill.Description
		}
		if in.Skill.Content != nil {
			sk.Content = *in.Skill.Content
		}
		if in.Skill.Files != nil {
			files := make([]clis.ToolSkillFile, 0, len(*in.Skill.Files))
			for _, f := range *in.Skill.Files {
				files = append(files, clis.ToolSkillFile{
					Path:       f.Path,
					Content:    f.Content,
					Executable: f.Executable != nil && *f.Executable,
				})
			}
			sk.Files = files
		}
		if in.Skill.Source != nil {
			sk.Source = *in.Skill.Source
		}
		if in.Skill.SourcePath != nil {
			sk.SourcePath = *in.Skill.SourcePath
		}
		if in.Skill.SourceSkill != nil {
			sk.SourceSkill = *in.Skill.SourceSkill
		}
		if in.Skill.SourceRef != nil {
			sk.SourceRef = *in.Skill.SourceRef
		}
		if in.Skill.SourceUrl != nil {
			sk.SourceURL = *in.Skill.SourceUrl
		}
		cfg.Skill = sk
	}
	cfg.Auth = fromGenCLIAuthConfig(in.Auth)
	return cfg
}

func fromGenCLIAuthConfig(in gen.CLIAuthConfig) clis.AuthConfig {
	out := clis.AuthConfig{Mode: string(in.Mode)}
	if in.Label != nil {
		out.Label = *in.Label
	}
	if in.Env != nil {
		out.Env = *in.Env
	}
	if in.File != nil {
		out.File = &clis.FileAuthConfig{Paths: in.File.Paths}
	}
	if in.Alternatives != nil {
		for _, alt := range *in.Alternatives {
			out.Alternatives = append(out.Alternatives, fromGenCLIAuthConfig(alt))
		}
	}
	if in.AllowOrgFallback != nil {
		out.AllowOrgFallback = *in.AllowOrgFallback
	}
	if in.HelpText != nil {
		out.HelpText = *in.HelpText
	}
	if in.HelpUrl != nil {
		out.HelpURL = *in.HelpUrl
	}
	if in.InSandbox != nil {
		out.InSandbox = *in.InSandbox
	}
	if in.Fields != nil {
		for _, f := range *in.Fields {
			sf := clis.FieldSpec{Name: f.Name, Label: f.Label}
			if f.Placeholder != nil {
				sf.Placeholder = *f.Placeholder
			}
			if f.Secret != nil {
				sf.Secret = *f.Secret
			}
			if f.Required != nil {
				sf.Required = *f.Required
			}
			if f.Default != nil {
				sf.Default = *f.Default
			}
			out.Fields = append(out.Fields, sf)
		}
	}
	if in.Egress != nil {
		eg := &clis.EgressAuthConfig{Hosts: in.Egress.Hosts}
		if in.Egress.Header != nil {
			eg.Header = *in.Egress.Header
		}
		if in.Egress.Template != nil {
			eg.Template = *in.Egress.Template
		}
		if in.Egress.PlaceholderOnly != nil {
			eg.PlaceholderOnly = *in.Egress.PlaceholderOnly
		}
		if in.Egress.PlaceholderPrefix != nil {
			eg.PlaceholderPrefix = *in.Egress.PlaceholderPrefix
		}
		if in.Egress.PathPrefixes != nil {
			eg.PathPrefixes = *in.Egress.PathPrefixes
		}
		out.Egress = eg
	}
	if in.Verify != nil {
		ver := &clis.VerifyConfig{URL: in.Verify.Url}
		if in.Verify.Method != nil {
			ver.Method = *in.Verify.Method
		}
		if in.Verify.LabelJsonPath != nil {
			ver.LabelJSONPath = *in.Verify.LabelJsonPath
		}
		out.Verify = ver
	}
	if in.Oauth != nil {
		oa := &clis.OAuth2Config{ClientID: in.Oauth.ClientId}
		if in.Oauth.Flow != nil {
			oa.Flow = string(*in.Oauth.Flow)
		}
		if in.Oauth.Issuer != nil {
			oa.Issuer = *in.Oauth.Issuer
		}
		if in.Oauth.AuthorizeUrl != nil {
			oa.AuthorizeURL = *in.Oauth.AuthorizeUrl
		}
		if in.Oauth.TokenUrl != nil {
			oa.TokenURL = *in.Oauth.TokenUrl
		}
		if in.Oauth.DeviceAuthUrl != nil {
			oa.DeviceAuthURL = *in.Oauth.DeviceAuthUrl
		}
		if in.Oauth.UserinfoUrl != nil {
			oa.UserinfoURL = *in.Oauth.UserinfoUrl
		}
		if in.Oauth.LabelJsonPath != nil {
			oa.LabelJSONPath = *in.Oauth.LabelJsonPath
		}
		if in.Oauth.Scopes != nil {
			oa.Scopes = *in.Oauth.Scopes
		}
		out.OAuth = oa
	}
	if in.CliLogin != nil {
		cl := &clis.CLILoginConfig{
			Command:         in.CliLogin.Command,
			CredentialPaths: in.CliLogin.CredentialPaths,
		}
		if in.CliLogin.Env != nil {
			cl.Env = *in.CliLogin.Env
		}
		if in.CliLogin.UrlPattern != nil {
			cl.URLPattern = *in.CliLogin.UrlPattern
		}
		if in.CliLogin.CallbackMode != nil {
			cl.CallbackMode = string(*in.CliLogin.CallbackMode)
		}
		out.CLILogin = cl
	}
	return out
}

func apiCLITool(s clis.ToolSummary) gen.CLITool {
	roles := s.AllowedRoles
	if roles == nil {
		roles = []string{"admin", "user"}
	}
	out := gen.CLITool{
		Id:                 s.Row.ID,
		Scope:              gen.CLIToolScope(s.Scope()),
		Slug:               s.Row.Slug,
		Name:               s.Row.Name,
		Description:        s.Row.Description,
		Config:             apiCLIToolConfig(s.Config),
		AllowedRoles:       roles,
		Enabled:            s.Row.Enabled == 1,
		HasMcp:             s.Config.HasMCP(),
		HasClientSecret:    s.HasClientSecret,
		HasOrgCredential:   s.HasOrgCredential,
		OrgCredentialLabel: s.Row.OrgCredentialLabel,
		ConnectedUsers:     s.ConnectedUsers,
		InSandbox:          clis.IsInSandbox(s.Config),
		CreatedAt:          ts(s.Row.CreatedAt),
		UpdatedAt:          ts(s.Row.UpdatedAt),
	}
	if s.Row.OwnerID != "" {
		id := s.Row.OwnerID
		out.OwnerId = &id
	}
	if s.OwnerEmail != "" {
		e := s.OwnerEmail
		out.OwnerEmail = &e
	}
	if s.OwnerName != "" {
		n := s.OwnerName
		out.OwnerName = &n
	}
	return out
}

func apiUserCLIStatus(st clis.UserToolStatus) gen.UserCLIStatus {
	out := gen.UserCLIStatus{
		Id:               st.Tool.Row.ID,
		Scope:            gen.UserCLIStatusScope(st.Tool.Scope()),
		Slug:             st.Tool.Row.Slug,
		Name:             st.Tool.Row.Name,
		Description:      st.Tool.Row.Description,
		AuthMode:         gen.UserCLIStatusAuthMode(st.Tool.Config.Auth.Mode),
		Enabled:          st.UserEnabled,
		HasMcp:           st.Tool.Config.HasMCP(),
		Connected:        st.Connected,
		Source:           gen.UserCLIStatusSource(st.Source),
		Label:            st.Label,
		InSandbox:        st.InSandbox,
		HasOrgFallback:   st.HasOrgFallback,
		OrgFallbackLabel: st.OrgFallbackLabel,
		AllowOrgFallback: st.Tool.Config.Auth.AllowOrgFallback,
	}
	if st.Tool.Row.OwnerID != "" {
		id := st.Tool.Row.OwnerID
		out.OwnerId = &id
		cfg := apiCLIToolConfig(st.Tool.Config)
		out.Config = &cfg
		hs := st.Tool.HasClientSecret
		out.HasClientSecret = &hs
	}
	if st.Tool.Config.HasMCP() {
		tr := gen.UserCLIStatusMcpTransport(st.Tool.Config.MCP.Transport)
		out.McpTransport = &tr
	}
	if st.Tool.Config.Instructions != "" {
		s := st.Tool.Config.Instructions
		out.Instructions = &s
	}
	if st.Tool.Config.Auth.OAuth != nil && st.Tool.Config.Auth.OAuth.Flow != "" {
		f := gen.UserCLIStatusOauthFlow(st.Tool.Config.Auth.OAuth.Flow)
		out.OauthFlow = &f
	}
	if st.Tool.Config.Auth.CLILogin != nil && st.Tool.Config.Auth.CLILogin.CallbackMode != "" {
		cm := gen.UserCLIStatusCallbackMode(st.Tool.Config.Auth.CLILogin.CallbackMode)
		out.CallbackMode = &cm
	}
	if st.Tool.Config.Auth.HelpText != "" {
		s := st.Tool.Config.Auth.HelpText
		out.HelpText = &s
	}
	if st.Tool.Config.Auth.HelpURL != "" {
		s := st.Tool.Config.Auth.HelpURL
		out.HelpUrl = &s
	}
	if len(st.Tool.Config.Auth.Fields) > 0 {
		fields := apiCLIFields(st.Tool.Config.Auth.Fields)
		out.Fields = &fields
	}
	if st.Mode != "" {
		m := st.Mode
		out.ConnectedMode = &m
	}
	if st.Tool.Config.Auth.Mode != clis.AuthModeNone {
		methods := make([]gen.UserCLIAuthMethod, 0, 1+len(st.Tool.Config.Auth.Alternatives))
		for _, m := range st.Tool.Config.Auth.Methods() {
			methods = append(methods, apiUserCLIAuthMethod(m))
		}
		out.Methods = &methods
	}
	if st.ExpiresAt > 0 {
		t := ts(st.ExpiresAt)
		out.ExpiresAt = &t
	}
	if st.LastUsedAt > 0 {
		t := ts(st.LastUsedAt)
		out.LastUsedAt = &t
	}
	if st.RefreshError != "" {
		s := st.RefreshError
		out.RefreshError = &s
	}
	return out
}

func apiUserCLIAuthMethod(m clis.AuthConfig) gen.UserCLIAuthMethod {
	out := gen.UserCLIAuthMethod{
		Mode:  gen.UserCLIAuthMethodMode(m.Mode),
		Label: clis.MethodLabel(m),
	}
	if m.HelpText != "" {
		s := m.HelpText
		out.HelpText = &s
	}
	if m.HelpURL != "" {
		s := m.HelpURL
		out.HelpUrl = &s
	}
	if len(m.Fields) > 0 {
		fields := apiCLIFields(m.Fields)
		out.Fields = &fields
	}
	if m.OAuth != nil && m.OAuth.Flow != "" {
		f := gen.UserCLIAuthMethodOauthFlow(m.OAuth.Flow)
		out.OauthFlow = &f
	}
	if m.CLILogin != nil && m.CLILogin.CallbackMode != "" {
		cm := gen.UserCLIAuthMethodCallbackMode(m.CLILogin.CallbackMode)
		out.CallbackMode = &cm
	}
	if m.File != nil && len(m.File.Paths) > 0 {
		paths := append([]string{}, m.File.Paths...)
		out.FilePaths = &paths
	}
	return out
}

func (a *API) cliLayerStatus(ctx context.Context) gen.CLILayerStatus {
	out := gen.CLILayerStatus{
		ReadyArches: []string{},
		Builds:      []gen.ImageBuild{},
	}
	if a.CLIs != nil {
		if _, _, hasInstall, err := a.CLIs.LayerRecipe(ctx); err == nil {
			out.HasInstall = hasInstall
		}
	}
	if a.Images == nil {
		return out
	}
	sum, err := a.Images.ManagedLayerSummary(ctx, clis.ManagedImageID)
	if err != nil || sum == nil {
		return out
	}
	out.LatestRevision = sum.Row.LatestRev
	if sum.ReadyArches != nil {
		out.ReadyArches = sum.ReadyArches
	}
	out.Building = sum.Building
	if sum.LatestBuild != nil {
		st := gen.CLILayerStatusLatestBuildStatus(sum.LatestBuild.Status)
		out.LatestBuildStatus = &st
	}
	if builds, err := a.Images.ListBuilds(ctx, clis.ManagedImageID); err == nil {
		for _, b := range builds {
			out.Builds = append(out.Builds, apiImageBuild(b))
		}
	}
	return out
}

func (a *API) triggerCLILayerSync(ctx context.Context, userID string) {
	if a.Images == nil || a.CLIs == nil {
		return
	}
	pkgs, script, hasInstall, err := a.CLIs.LayerRecipe(ctx)
	if err != nil || !hasInstall {
		return
	}
	_, _ = a.Images.SyncManagedLayer(ctx, userID, clis.ManagedImageID, clis.ManagedImageName, pkgs, script)
}

// ListCLIPresets implements gen.StrictServerInterface.
func (a *API) ListCLIPresets(_ context.Context, _ gen.ListCLIPresetsRequestObject) (gen.ListCLIPresetsResponseObject, error) {
	presets := clis.Presets()
	out := make([]gen.CLIPreset, 0, len(presets))
	for _, p := range presets {
		out = append(out, gen.CLIPreset{
			Id:              p.ID,
			Name:            p.Name,
			Description:     p.Description,
			Category:        p.Category,
			Slug:            p.Slug,
			ToolName:        p.ToolName,
			ToolDescription: p.ToolDescription,
			Config:          apiCLIToolConfig(p.Config),
		})
	}
	return gen.ListCLIPresets200JSONResponse(out), nil
}

// ListCLITools implements gen.StrictServerInterface.
func (a *API) ListCLITools(ctx context.Context, _ gen.ListCLIToolsRequestObject) (gen.ListCLIToolsResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil {
		return gen.ListCLITools200JSONResponse{Tools: []gen.CLITool{}, Layer: a.cliLayerStatus(ctx)}, nil
	}
	rows, err := a.CLIs.ListTools(ctx)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	tools := make([]gen.CLITool, 0, len(rows))
	for _, r := range rows {
		tools = append(tools, apiCLITool(r))
	}
	return gen.ListCLITools200JSONResponse{Tools: tools, Layer: a.cliLayerStatus(ctx)}, nil
}

// CreateCLITool implements gen.StrictServerInterface.
func (a *API) CreateCLITool(ctx context.Context, req gen.CreateCLIToolRequestObject) (gen.CreateCLIToolResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil || req.Body == nil {
		return nil, badRequest("CLI tools are not configured")
	}
	in := clis.ToolInput{
		Slug:              req.Body.Slug,
		Name:              req.Body.Name,
		Config:            fromGenCLIToolConfig(req.Body.Config),
		OAuthClientSecret: req.Body.OauthClientSecret,
		Enabled:           req.Body.Enabled,
	}
	if req.Body.Description != nil {
		in.Description = *req.Body.Description
	}
	if req.Body.AllowedRoles != nil {
		in.AllowedRoles = *req.Body.AllowedRoles
	}
	created, err := a.CLIs.CreateTool(ctx, me(ctx).ID, in)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	if len(created.Config.Install.AptPackages) > 0 || strings.TrimSpace(created.Config.Install.Script) != "" {
		a.triggerCLILayerSync(ctx, me(ctx).ID)
	}
	return gen.CreateCLITool201JSONResponse(apiCLITool(created)), nil
}

// GetCLITool implements gen.StrictServerInterface.
func (a *API) GetCLITool(ctx context.Context, req gen.GetCLIToolRequestObject) (gen.GetCLIToolResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil {
		return nil, errNotFound
	}
	t, err := a.CLIs.GetTool(ctx, req.ToolId)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.GetCLITool200JSONResponse(apiCLITool(t)), nil
}

// UpdateCLITool implements gen.StrictServerInterface.
func (a *API) UpdateCLITool(ctx context.Context, req gen.UpdateCLIToolRequestObject) (gen.UpdateCLIToolResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil || req.Body == nil {
		return nil, errNotFound
	}
	prevPkgs, prevScript, _, _ := a.CLIs.LayerRecipe(ctx)
	in := clis.ToolInput{
		Slug:              req.Body.Slug,
		Name:              req.Body.Name,
		Config:            fromGenCLIToolConfig(req.Body.Config),
		OAuthClientSecret: req.Body.OauthClientSecret,
		Enabled:           req.Body.Enabled,
	}
	if req.Body.Description != nil {
		in.Description = *req.Body.Description
	}
	if req.Body.AllowedRoles != nil {
		in.AllowedRoles = *req.Body.AllowedRoles
	}
	updated, err := a.CLIs.UpdateTool(ctx, me(ctx).ID, req.ToolId, in)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	if updated.Row.OwnerID == "" {
		nextPkgs, nextScript, hasInstall, _ := a.CLIs.LayerRecipe(ctx)
		if hasInstall && (nextScript != prevScript || strings.Join(nextPkgs, ",") != strings.Join(prevPkgs, ",")) {
			a.triggerCLILayerSync(ctx, me(ctx).ID)
		}
	}
	return gen.UpdateCLITool200JSONResponse(apiCLITool(updated)), nil
}

// PromoteCLITool implements gen.StrictServerInterface.
func (a *API) PromoteCLITool(ctx context.Context, req gen.PromoteCLIToolRequestObject) (gen.PromoteCLIToolResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil {
		return nil, errNotFound
	}
	var newSlug string
	var roles []string
	if req.Body != nil {
		if req.Body.Slug != nil {
			newSlug = *req.Body.Slug
		}
		if req.Body.AllowedRoles != nil {
			roles = *req.Body.AllowedRoles
		}
	}
	promoted, err := a.CLIs.PromoteTool(ctx, me(ctx).ID, req.ToolId, newSlug, roles)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	if len(promoted.Config.Install.AptPackages) > 0 || strings.TrimSpace(promoted.Config.Install.Script) != "" {
		a.triggerCLILayerSync(ctx, me(ctx).ID)
	}
	return gen.PromoteCLITool200JSONResponse(apiCLITool(promoted)), nil
}

// DeleteCLITool implements gen.StrictServerInterface.
func (a *API) DeleteCLITool(ctx context.Context, req gen.DeleteCLIToolRequestObject) (gen.DeleteCLIToolResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil {
		return nil, errNotFound
	}
	if err := a.CLIs.DeleteTool(ctx, me(ctx).ID, req.ToolId); err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.DeleteCLITool204Response{}, nil
}

// SetCLIToolOrgCredential implements gen.StrictServerInterface.
func (a *API) SetCLIToolOrgCredential(ctx context.Context, req gen.SetCLIToolOrgCredentialRequestObject) (gen.SetCLIToolOrgCredentialResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil || req.Body == nil {
		return nil, errNotFound
	}
	updated, err := a.CLIs.SetOrgCredential(ctx, me(ctx).ID, req.ToolId, req.Body.Fields)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.SetCLIToolOrgCredential200JSONResponse(apiCLITool(updated)), nil
}

// ClearCLIToolOrgCredential implements gen.StrictServerInterface.
func (a *API) ClearCLIToolOrgCredential(ctx context.Context, req gen.ClearCLIToolOrgCredentialRequestObject) (gen.ClearCLIToolOrgCredentialResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil {
		return nil, errNotFound
	}
	if err := a.CLIs.ClearOrgCredential(ctx, me(ctx).ID, req.ToolId); err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.ClearCLIToolOrgCredential204Response{}, nil
}

// BuildCLILayer implements gen.StrictServerInterface.
func (a *API) BuildCLILayer(ctx context.Context, _ gen.BuildCLILayerRequestObject) (gen.BuildCLILayerResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.CLIs == nil || a.Images == nil {
		return nil, errStatus(http.StatusConflict, "image builds are not configured on this server")
	}
	pkgs, script, hasInstall, err := a.CLIs.LayerRecipe(ctx)
	if err != nil {
		return nil, err
	}
	if !hasInstall {
		return nil, errStatus(http.StatusConflict, "no enabled CLI tools define an install script or apt packages")
	}
	builds, err := a.Images.SyncManagedLayer(ctx, me(ctx).ID, clis.ManagedImageID, clis.ManagedImageName, pkgs, script)
	if err != nil {
		return nil, mapImageErr(err)
	}
	out := make([]gen.ImageBuild, 0, len(builds))
	for _, b := range builds {
		out = append(out, apiImageBuild(b))
	}
	return gen.BuildCLILayer202JSONResponse(out), nil
}

// GetCLILayerBuild implements gen.StrictServerInterface.
func (a *API) GetCLILayerBuild(ctx context.Context, req gen.GetCLILayerBuildRequestObject) (gen.GetCLILayerBuildResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.Images == nil {
		return nil, errNotFound
	}
	b, err := a.Images.GetBuild(ctx, clis.ManagedImageID, req.BuildId)
	if err != nil {
		return nil, mapImageErr(err)
	}
	base := apiImageBuild(b)
	return gen.GetCLILayerBuild200JSONResponse{
		Id:          base.Id,
		ImageId:     base.ImageId,
		Revision:    base.Revision,
		Arch:        base.Arch,
		NodeId:      base.NodeId,
		Status:      gen.ImageBuildDetailStatus(base.Status),
		Error:       base.Error,
		BaseKey:     base.BaseKey,
		LayerSha256: base.LayerSha256,
		LayerSize:   base.LayerSize,
		ZstdSize:    base.ZstdSize,
		StartedAt:   base.StartedAt,
		FinishedAt:  base.FinishedAt,
		CreatedAt:   base.CreatedAt,
		Log:         b.LogText,
	}, nil
}

// ListMyCLIs implements gen.StrictServerInterface.
func (a *API) ListMyCLIs(ctx context.Context, _ gen.ListMyCLIsRequestObject) (gen.ListMyCLIsResponseObject, error) {
	if a.CLIs == nil {
		return gen.ListMyCLIs200JSONResponse{}, nil
	}
	u := me(ctx)
	list, err := a.CLIs.ListForUser(ctx, u.ID, string(authz.UserRole(*u)))
	if err != nil {
		return nil, mapCLIErr(err)
	}
	out := make([]gen.UserCLIStatus, 0, len(list))
	for _, st := range list {
		out = append(out, apiUserCLIStatus(st))
	}
	return gen.ListMyCLIs200JSONResponse(out), nil
}

// CreateMyCLITool implements gen.StrictServerInterface.
func (a *API) CreateMyCLITool(ctx context.Context, req gen.CreateMyCLIToolRequestObject) (gen.CreateMyCLIToolResponseObject, error) {
	if a.CLIs == nil || req.Body == nil {
		return nil, badRequest("CLI tools are not configured")
	}
	in := clis.ToolInput{
		Slug:              req.Body.Slug,
		Name:              req.Body.Name,
		Config:            fromGenCLIToolConfig(req.Body.Config),
		OAuthClientSecret: req.Body.OauthClientSecret,
		Enabled:           req.Body.Enabled,
	}
	if req.Body.Description != nil {
		in.Description = *req.Body.Description
	}
	created, err := a.CLIs.CreatePersonalTool(ctx, me(ctx).ID, in)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.CreateMyCLITool201JSONResponse(apiCLITool(created)), nil
}

// UpdateMyCLITool implements gen.StrictServerInterface.
func (a *API) UpdateMyCLITool(ctx context.Context, req gen.UpdateMyCLIToolRequestObject) (gen.UpdateMyCLIToolResponseObject, error) {
	if a.CLIs == nil || req.Body == nil {
		return nil, errNotFound
	}
	u := me(ctx)
	cur, err := a.CLIs.GetTool(ctx, req.ToolId)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	if cur.Row.OwnerID == "" || cur.Row.OwnerID != u.ID {
		return nil, errNotFound
	}
	in := clis.ToolInput{
		Slug:              req.Body.Slug,
		Name:              req.Body.Name,
		Config:            fromGenCLIToolConfig(req.Body.Config),
		OAuthClientSecret: req.Body.OauthClientSecret,
		Enabled:           req.Body.Enabled,
	}
	if req.Body.Description != nil {
		in.Description = *req.Body.Description
	}
	updated, err := a.CLIs.UpdateTool(ctx, u.ID, req.ToolId, in)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.UpdateMyCLITool200JSONResponse(apiCLITool(updated)), nil
}

// DeleteMyCLITool implements gen.StrictServerInterface.
func (a *API) DeleteMyCLITool(ctx context.Context, req gen.DeleteMyCLIToolRequestObject) (gen.DeleteMyCLIToolResponseObject, error) {
	if a.CLIs == nil {
		return nil, errNotFound
	}
	u := me(ctx)
	cur, err := a.CLIs.GetTool(ctx, req.ToolId)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	if cur.Row.OwnerID == "" || cur.Row.OwnerID != u.ID {
		return nil, errNotFound
	}
	if err := a.CLIs.DeleteTool(ctx, u.ID, req.ToolId); err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.DeleteMyCLITool204Response{}, nil
}

// SetMyCLIToolEnabled implements gen.StrictServerInterface.
func (a *API) SetMyCLIToolEnabled(ctx context.Context, req gen.SetMyCLIToolEnabledRequestObject) (gen.SetMyCLIToolEnabledResponseObject, error) {
	if a.CLIs == nil || req.Body == nil {
		return nil, errNotFound
	}
	u := me(ctx)
	st, err := a.CLIs.SetUserPreference(ctx, u.ID, string(authz.UserRole(*u)), req.ToolId, req.Body.Enabled)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.SetMyCLIToolEnabled200JSONResponse(apiUserCLIStatus(st)), nil
}

// ConnectCLIToken implements gen.StrictServerInterface.
func (a *API) ConnectCLIToken(ctx context.Context, req gen.ConnectCLITokenRequestObject) (gen.ConnectCLITokenResponseObject, error) {
	if a.CLIs == nil || req.Body == nil {
		return nil, errNotFound
	}
	u := me(ctx)
	st, err := a.CLIs.ConnectToken(ctx, u.ID, string(authz.UserRole(*u)), req.ToolId, req.Body.Fields)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.ConnectCLIToken200JSONResponse(apiUserCLIStatus(st)), nil
}

// ConnectCLIFiles implements gen.StrictServerInterface.
func (a *API) ConnectCLIFiles(ctx context.Context, req gen.ConnectCLIFilesRequestObject) (gen.ConnectCLIFilesResponseObject, error) {
	if a.CLIs == nil || req.Body == nil {
		return nil, errNotFound
	}
	u := me(ctx)
	st, err := a.CLIs.SaveCredentialFiles(ctx, u.ID, string(authz.UserRole(*u)), req.ToolId, req.Body.Files)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.ConnectCLIFiles200JSONResponse(apiUserCLIStatus(st)), nil
}

// DisconnectCLI implements gen.StrictServerInterface.
func (a *API) DisconnectCLI(ctx context.Context, req gen.DisconnectCLIRequestObject) (gen.DisconnectCLIResponseObject, error) {
	if a.CLIs == nil {
		return nil, errNotFound
	}
	if err := a.CLIs.Disconnect(ctx, me(ctx).ID, req.ToolId); err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.DisconnectCLI204Response{}, nil
}

// StartCLIOAuth implements gen.StrictServerInterface.
func (a *API) StartCLIOAuth(ctx context.Context, req gen.StartCLIOAuthRequestObject) (gen.StartCLIOAuthResponseObject, error) {
	if auth.ViaToken(ctx) {
		return nil, errStatus(http.StatusForbidden, "OAuth sign-in requires a browser session")
	}
	if a.CLIs == nil {
		return nil, errNotFound
	}
	u := me(ctx)
	role := string(authz.UserRole(*u))
	tool, err := a.CLIs.GetTool(ctx, req.ToolId)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	if tool.Row.OwnerID != "" && tool.Row.OwnerID != u.ID {
		return nil, errNotFound
	}
	tool.Config = tool.Config.ForMode(clis.AuthModeOAuth2)
	if tool.Config.Auth.Mode != clis.AuthModeOAuth2 || tool.Config.Auth.OAuth == nil {
		return nil, badRequest("this CLI tool does not use OAuth2")
	}
	if tool.Config.Auth.OAuth.Flow == clis.OAuthFlowDevice {
		df, err := a.CLIs.StartOAuthDeviceFlow(ctx, u.ID, role, req.ToolId)
		if err != nil {
			return nil, mapCLIErr(err)
		}
		out := gen.CLIOAuthStart{
			Flow:            gen.CLIOAuthStartFlowDevice,
			FlowId:          &df.FlowID,
			UserCode:        &df.UserCode,
			VerificationUri: &df.VerificationURI,
			ExpiresIn:       &df.ExpiresIn,
			Interval:        &df.Interval,
		}
		if df.VerificationURIComplete != "" {
			s := df.VerificationURIComplete
			out.VerificationUriComplete = &s
		}
		return gen.StartCLIOAuth200JSONResponse(out), nil
	}

	base := strings.TrimRight(a.PublicURL, "/")
	if base == "" {
		base = "http://localhost:8080"
	}
	redirectURI := base + "/api/v1/me/clis/oauth/callback"
	authURL, err := a.CLIs.StartOAuthAuthCode(ctx, u.ID, role, req.ToolId, redirectURI)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	return gen.StartCLIOAuth200JSONResponse{
		Flow:             gen.CLIOAuthStartFlowAuthorizationCode,
		AuthorizationUrl: &authURL,
	}, nil
}

// PollCLIOAuthDevice implements gen.StrictServerInterface.
func (a *API) PollCLIOAuthDevice(ctx context.Context, req gen.PollCLIOAuthDeviceRequestObject) (gen.PollCLIOAuthDeviceResponseObject, error) {
	if a.CLIs == nil || req.Body == nil {
		return nil, errNotFound
	}
	res, err := a.CLIs.PollOAuthDeviceFlow(ctx, me(ctx).ID, req.ToolId, req.Body.FlowId)
	if err != nil {
		return nil, mapCLIErr(err)
	}
	out := gen.CLIOAuthDevicePoll{Status: gen.CLIOAuthDevicePollStatus(res.Status)}
	if res.Label != "" {
		s := res.Label
		out.Label = &s
	}
	if res.Interval > 0 {
		v := res.Interval
		out.Interval = &v
	}
	if res.Message != "" {
		s := res.Message
		out.Message = &s
	}
	return gen.PollCLIOAuthDevice200JSONResponse(out), nil
}

// cliOAuthCallback handles GET /api/v1/me/clis/oauth/callback after the OAuth2 provider redirects back.
func (a *API) cliOAuthCallback(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		http.Redirect(w, r, "/login?redirect="+url.QueryEscape("/settings/clis"), http.StatusFound)
		return
	}
	if a.CLIs == nil {
		http.Redirect(w, r, "/settings/clis?error="+url.QueryEscape("CLI tools not configured"), http.StatusFound)
		return
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		msg := q.Get("error_description")
		if msg == "" {
			msg = e
		}
		http.Redirect(w, r, "/settings/clis?error="+url.QueryEscape("Sign-in cancelled or denied: "+msg), http.StatusFound)
		return
	}
	toolID, _, err := a.CLIs.FinishOAuthAuthCode(r.Context(), u.ID, q.Get("state"), q.Get("code"))
	if err != nil {
		http.Redirect(w, r, "/settings/clis?error="+url.QueryEscape(err.Error()), http.StatusFound)
		return
	}
	http.Redirect(w, r, "/settings/clis?connected="+url.QueryEscape(toolID), http.StatusFound)
}
