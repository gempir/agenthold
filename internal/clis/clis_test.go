package clis_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/secrets"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

func newTestService(t *testing.T) (*clis.Service, *store.Store, db.User, db.Agent) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().Unix()
	if err := st.CreateUser(ctx, db.CreateUserParams{
		ID: "usr_alice", Email: "alice@example.com", Name: "Alice",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := st.AddUserRole(ctx, db.AddUserRoleParams{UserID: "usr_alice", Source: "config", Role: "user"}); err != nil {
		t.Fatalf("set user role: %v", err)
	}
	user, err := st.GetUser(ctx, "usr_alice")
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if err := st.CreateAgent(ctx, db.CreateAgentParams{
		ID: "agt_1", OwnerID: user.ID, Name: "dev", Image: "x", Harness: "claude",
		Cpus: 1, MemoryMb: 1024, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create agent: %v", err)
	}
	ag, err := st.GetAgent(ctx, "agt_1")
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	box, err := secrets.NewBox(key)
	if err != nil {
		t.Fatalf("new box: %v", err)
	}
	svc := &clis.Service{
		Store: st,
		Box:   box,
		HTTP:  &http.Client{Timeout: 5 * time.Second},
	}
	return svc, st, user, ag
}

func TestPresetsValid(t *testing.T) {
	presets := clis.Presets()
	if len(presets) == 0 {
		t.Fatal("expected presets")
	}
	if presets[0].ID != "gh" || presets[0].Slug != "gh" {
		t.Fatalf("expected first preset to be gh, got id=%q slug=%q", presets[0].ID, presets[0].Slug)
	}
	gh := presets[0].Config
	if gh.Auth.Mode != clis.AuthModeCLILogin || gh.Auth.CLILogin == nil || !strings.Contains(gh.Auth.CLILogin.Command, "gh auth login") || !strings.Contains(gh.Auth.CLILogin.Command, "--web") {
		t.Fatalf("expected gh preset to default to browser sign-in via gh auth login --web, got %+v", gh.Auth)
	}
	if _, ok := gh.Env["GH_TOKEN"]; ok {
		t.Fatalf("GH_TOKEN must only be set by the token method, got tool env %v", gh.Env)
	}
	tok, ok := gh.Auth.Method(clis.AuthModeToken)
	if !ok || tok.Env["GH_TOKEN"] != "{{placeholder}}" || !strings.Contains(tok.HelpURL, "description=agenthold") {
		t.Fatalf("expected gh token method with GH_TOKEN placeholder and a prefilled token name, got %+v", tok)
	}
	if f, ok := gh.Auth.Method(clis.AuthModeFile); !ok || f.File == nil || f.File.Paths[0] != ".config/gh/hosts.yml" {
		t.Fatalf("expected gh file method for hosts.yml, got %+v", f)
	}
	seen := map[string]bool{}
	for _, p := range presets {
		// IDs key the preset picker's rows; duplicates leave stale rows behind.
		if seen[p.ID] {
			t.Errorf("duplicate preset id %q", p.ID)
		}
		seen[p.ID] = true
		slug := p.Slug
		name := p.ToolName
		desc := p.ToolDescription
		cfg := p.Config
		roles := []string{"admin", "user"}
		if err := clis.ValidateTool(&slug, &name, &desc, &cfg, &roles); err != nil {
			t.Errorf("preset %s failed validation: %v", p.ID, err)
		}
	}
	// The gh, twg, and gcx presets must also validate cleanly as personal tools without edits.
	for _, wantID := range []string{"gh", "twg", "gcx", "gcx-cloud"} {
		found := false
		for _, p := range presets {
			if p.ID != wantID {
				continue
			}
			found = true
			slug, name, desc, cfg := p.Slug, p.ToolName, p.ToolDescription, p.Config
			roles := []string{"admin", "user"}
			if err := clis.ValidateToolForScope("usr_alice", &slug, &name, &desc, &cfg, &roles); err != nil {
				t.Errorf("%s preset failed personal-scope validation: %v", wantID, err)
			}
			if wantID == "gcx" || wantID == "gcx-cloud" {
				sc := p.Config.Install.Script
				if !strings.Contains(sc, `/releases/download/v${version}/gcx_${version}_linux_${arch}.tar.gz`) {
					t.Errorf("%s preset must download versioned gcx archive, got script:\n%s", wantID, sc)
				}
				if !strings.Contains(sc, `dest=$([ "$(id -u)" -eq 0 ]`) {
					t.Errorf("%s preset must choose install dir based on uid, got script:\n%s", wantID, sc)
				}
			}
		}
		if !found {
			t.Errorf("expected preset %q to exist", wantID)
		}
	}
}

func TestTokenModeVerifyEgressAndFallback(t *testing.T) {
	svc, _, user, ag := newTestService(t)
	ctx := context.Background()

	// Mock Grafana API that verifies Bearer token and returns user email.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer glsa_real_user_token":
			_ = json.NewEncoder(w).Encode(map[string]string{"email": "alice@grafana.example"})
		case "Bearer glsa_org_readonly":
			_ = json.NewEncoder(w).Encode(map[string]string{"email": "bot@grafana.example"})
		default:
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	host := "127.0.0.1"

	tool, err := svc.CreateTool(ctx, "usr_admin", clis.ToolInput{
		Slug:        "gcx",
		Name:        "Grafana CLI",
		Description: "Grafana CLI",
		Config: clis.ToolConfig{
			Install:      clis.InstallConfig{Script: "echo install gcx"},
			Instructions: "Use gcx for Grafana.",
			Env:          map[string]string{"GRAFANA_TOKEN": "{{placeholder}}", "GCX_KEYCHAIN": "off"},
			Files:        map[string]string{".config/gcx/config.yaml": "user: {{user.email}}\n"},
			Auth: clis.AuthConfig{
				Mode:             clis.AuthModeToken,
				AllowOrgFallback: true,
				Fields:           []clis.FieldSpec{{Name: "token", Label: "Token", Secret: true, Required: true}},
				Egress:           &clis.EgressAuthConfig{Hosts: []string{host}, Header: "Authorization", PlaceholderOnly: true},
				Verify:           &clis.VerifyConfig{URL: srv.URL + "/api/user", Method: "GET", LabelJSONPath: "email"},
			},
		},
	})
	if err != nil {
		t.Fatalf("create tool: %v", err)
	}

	// Before connecting: env has placeholder, egress has unconnected responder.
	env := svc.Env(ctx, ag)
	ph := clis.Placeholder("gcx", tool.Config.Auth.Egress)
	if env["GRAFANA_TOKEN"] != ph {
		t.Fatalf("expected placeholder %q, got %q", ph, env["GRAFANA_TOKEN"])
	}
	injs, resps, err := svc.Egress(ctx, ag)
	if err != nil {
		t.Fatalf("egress: %v", err)
	}
	if len(injs) != 0 || len(resps) != 1 {
		t.Fatalf("expected 0 injections and 1 unconnected responder, got %d / %d", len(injs), len(resps))
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, srv.URL+"/api/dashboards", nil)
	req.Header.Set("Authorization", "Bearer "+ph)
	if !resps[0].Handle(rec, req) || rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected unconnected responder 401, got handled=%v code=%d", rec.Code == http.StatusUnauthorized, rec.Code)
	}

	// Set org fallback credential.
	if _, err := svc.SetOrgCredential(ctx, "usr_admin", tool.Row.ID, map[string]string{"token": "glsa_org_readonly"}); err != nil {
		t.Fatalf("set org cred: %v", err)
	}
	injs, resps, err = svc.Egress(ctx, ag)
	if err != nil || len(injs) != 1 || len(resps) != 0 {
		t.Fatalf("expected org fallback injection, got injs=%d resps=%d err=%v", len(injs), len(resps), err)
	}
	req2 := httptest.NewRequest(http.MethodGet, srv.URL+"/api/dashboards", nil)
	req2.Header.Set("Authorization", "Bearer "+ph)
	if ok, err := injs[0].Apply(req2); !ok || err != nil || req2.Header.Get("Authorization") != "Bearer glsa_org_readonly" {
		t.Fatalf("org fallback apply failed: ok=%v err=%v hdr=%q", ok, err, req2.Header.Get("Authorization"))
	}

	// Reject bad user token.
	if _, err := svc.ConnectToken(ctx, user.ID, []string{"user"}, tool.Row.ID, map[string]string{"token": "bad"}); err == nil {
		t.Fatal("expected invalid token to be rejected")
	}

	// Connect user token — overrides org fallback.
	st, err := svc.ConnectToken(ctx, user.ID, []string{"user"}, tool.Row.ID, map[string]string{"token": "glsa_real_user_token"})
	if err != nil {
		t.Fatalf("connect token: %v", err)
	}
	if !st.Connected || st.Source != clis.CredSourceUser || st.Label != "alice@grafana.example" {
		t.Fatalf("unexpected status: %+v", st)
	}
	injs, _, err = svc.Egress(ctx, ag)
	if err != nil || len(injs) != 1 {
		t.Fatalf("egress after user connect: len=%d err=%v", len(injs), err)
	}
	req3 := httptest.NewRequest(http.MethodGet, srv.URL+"/api/dashboards", nil)
	req3.Header.Set("Authorization", "Bearer "+ph)
	if ok, err := injs[0].Apply(req3); !ok || err != nil || req3.Header.Get("Authorization") != "Bearer glsa_real_user_token" {
		t.Fatalf("user token apply failed: ok=%v err=%v hdr=%q", ok, err, req3.Header.Get("Authorization"))
	}

	// Guide section & layer recipe.
	if g := svc.GuideSection(ctx, ag); !strings.Contains(g, "gcx") || !strings.Contains(g, "Use gcx for Grafana.") {
		t.Fatalf("unexpected guide: %q", g)
	}
	_, script, hasInstall, err := svc.LayerRecipe(ctx)
	if err != nil || !hasInstall || !strings.Contains(script, "echo install gcx") {
		t.Fatalf("unexpected layer recipe: has=%v script=%q err=%v", hasInstall, script, err)
	}

	// Disconnect falls back to org credential.
	if err := svc.Disconnect(ctx, user.ID, tool.Row.ID); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	list, err := svc.ListForUser(ctx, user.ID, []string{"user"})
	if err != nil || len(list) != 1 || list[0].Source != clis.CredSourceOrgFallback {
		t.Fatalf("expected org fallback after disconnect, got %+v", list)
	}
}

func TestOAuth2AuthCodeDeviceAndRefresh(t *testing.T) {
	svc, _, user, ag := newTestService(t)
	ctx := context.Background()

	var pollCount atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"authorization_endpoint":        srv.URL + "/authorize",
				"token_endpoint":                srv.URL + "/token",
				"device_authorization_endpoint": srv.URL + "/device",
				"userinfo_endpoint":             srv.URL + "/userinfo",
			})
		case "/device":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "dev-code-1",
				"user_code":        "ABCD-1234",
				"verification_uri": srv.URL + "/verify",
				"expires_in":       300,
				"interval":         1,
			})
		case "/token":
			_ = r.ParseForm()
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if r.Form.Get("code") != "good-code" || r.Form.Get("code_verifier") == "" {
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "access-v1",
					"refresh_token": "refresh-v1",
					"expires_in":    120, // inside refresh horizon
				})
			case "refresh_token":
				if r.Form.Get("refresh_token") != "refresh-v1" {
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "access-v2",
					"refresh_token": "refresh-v2",
					"expires_in":    7200,
				})
			case "urn:ietf:params:oauth:grant-type:device_code":
				if pollCount.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "device-access-v1",
					"expires_in":   3600,
				})
			}
		case "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]string{"email": "alice@corp.example"})
		}
	}))
	defer srv.Close()

	secret := "super-secret"
	tool, err := svc.CreateTool(ctx, "usr_admin", clis.ToolInput{
		Slug:              "work",
		Name:              "Work CLI",
		OAuthClientSecret: &secret,
		Config: clis.ToolConfig{
			Auth: clis.AuthConfig{
				Mode: clis.AuthModeOAuth2,
				OAuth: &clis.OAuth2Config{
					Flow:     clis.OAuthFlowAuthCode,
					Issuer:   srv.URL,
					ClientID: "work-cli-id",
					Scopes:   []string{"openid", "email"},
				},
				Egress: &clis.EgressAuthConfig{
					Hosts:           []string{"api.corp.example"},
					Header:          "Authorization",
					PlaceholderOnly: true,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("create oauth tool: %v", err)
	}

	authURL, err := svc.StartOAuthAuthCode(ctx, user.ID, []string{"user"}, tool.Row.ID, "https://agenthold.test/callback")
	if err != nil {
		t.Fatalf("start auth code: %v", err)
	}
	if !strings.Contains(authURL, "code_challenge_method=S256") {
		t.Fatalf("expected PKCE S256 in auth URL: %s", authURL)
	}
	// Extract state query param.
	idx := strings.Index(authURL, "state=")
	state := strings.Split(authURL[idx+len("state="):], "&")[0]

	gotToolID, label, err := svc.FinishOAuthAuthCode(ctx, user.ID, state, "good-code")
	if err != nil {
		t.Fatalf("finish auth code: %v", err)
	}
	if gotToolID != tool.Row.ID || label != "alice@corp.example" {
		t.Fatalf("unexpected finish result: tool=%s label=%s", gotToolID, label)
	}

	// Egress should trigger on-demand refresh because expires_in=120 < 10m horizon.
	injs, _, err := svc.Egress(ctx, ag)
	if err != nil || len(injs) != 1 {
		t.Fatalf("egress: len=%d err=%v", len(injs), err)
	}
	if injs[0].Value != "access-v2" {
		t.Fatalf("expected refreshed token access-v2, got %q", injs[0].Value)
	}

	// Test device flow on a second tool.
	devTool, err := svc.CreateTool(ctx, "usr_admin", clis.ToolInput{
		Slug: "work-dev",
		Name: "Work Device CLI",
		Config: clis.ToolConfig{
			Auth: clis.AuthConfig{
				Mode: clis.AuthModeOAuth2,
				OAuth: &clis.OAuth2Config{
					Flow:     clis.OAuthFlowDevice,
					Issuer:   srv.URL,
					ClientID: "work-dev-id",
				},
				Egress: &clis.EgressAuthConfig{
					Hosts:           []string{"dev.corp.example"},
					Header:          "Authorization",
					PlaceholderOnly: true,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("create device tool: %v", err)
	}
	df, err := svc.StartOAuthDeviceFlow(ctx, user.ID, []string{"user"}, devTool.Row.ID)
	if err != nil || df.UserCode != "ABCD-1234" {
		t.Fatalf("start device flow: %+v err=%v", df, err)
	}
	p1, err := svc.PollOAuthDeviceFlow(ctx, user.ID, devTool.Row.ID, df.FlowID)
	if err != nil || p1.Status != "pending" {
		t.Fatalf("expected pending on poll 1, got %+v err=%v", p1, err)
	}
	p2, err := svc.PollOAuthDeviceFlow(ctx, user.ID, devTool.Row.ID, df.FlowID)
	if err != nil || p2.Status != "connected" || p2.Label != "alice@corp.example" {
		t.Fatalf("expected connected on poll 2, got %+v err=%v", p2, err)
	}
}

func TestAlternativeSignInMethods(t *testing.T) {
	svc, _, user, ag := newTestService(t)
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghp_alice" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"login": "alice"})
	}))
	defer srv.Close()

	tool, err := svc.CreateTool(ctx, "usr_admin", clis.ToolInput{
		Slug: "gh",
		Name: "GitHub CLI",
		Config: clis.ToolConfig{
			Env: map[string]string{"GH_PROMPT_DISABLED": "1"},
			Auth: clis.AuthConfig{
				Mode: clis.AuthModeCLILogin,
				CLILogin: &clis.CLILoginConfig{
					Command:         "gh auth login --web",
					CredentialPaths: []string{".config/gh/hosts.yml"},
				},
				Alternatives: []clis.AuthConfig{
					{
						Mode:   clis.AuthModeToken,
						Env:    map[string]string{"GH_TOKEN": "{{placeholder}}"},
						Fields: []clis.FieldSpec{{Name: "token", Label: "Token", Secret: true, Required: true}},
						Egress: &clis.EgressAuthConfig{Hosts: []string{"127.0.0.1"}, Header: "Authorization", PlaceholderOnly: true},
						Verify: &clis.VerifyConfig{URL: srv.URL + "/user", LabelJSONPath: "login"},
					},
					{
						Mode: clis.AuthModeFile,
						File: &clis.FileAuthConfig{Paths: []string{".config/gh/hosts.yml"}},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("create tool: %v", err)
	}

	// Unconnected: default (browser sign-in) method applies, so no egress, and GH_TOKEN
	// is cleared: a stale one from elsewhere would shadow hosts.yml and block gh auth login.
	if env := svc.Env(ctx, ag); !clearedVar(env, "GH_TOKEN") || env["GH_PROMPT_DISABLED"] != "1" {
		t.Fatalf("unexpected env before connecting: %v", env)
	}
	if injs, resps, err := svc.Egress(ctx, ag); err != nil || len(injs) != 0 || len(resps) != 0 {
		t.Fatalf("expected no egress before connecting, got %d/%d err=%v", len(injs), len(resps), err)
	}

	// Token method: GH_TOKEN placeholder in env, token injected by egress, not in sandbox.
	st, err := svc.ConnectToken(ctx, user.ID, []string{"user"}, tool.Row.ID, map[string]string{"token": "ghp_alice"})
	if err != nil {
		t.Fatalf("connect token: %v", err)
	}
	if st.Mode != clis.AuthModeToken || st.Label != "alice" || st.InSandbox {
		t.Fatalf("unexpected token status: %+v", st)
	}
	ph := clis.Placeholder("gh", &clis.EgressAuthConfig{})
	if env := svc.Env(ctx, ag); env["GH_TOKEN"] != ph {
		t.Fatalf("expected GH_TOKEN placeholder %q, got %v", ph, env)
	}
	injs, _, err := svc.Egress(ctx, ag)
	if err != nil || len(injs) != 1 {
		t.Fatalf("expected token injection, got %d err=%v", len(injs), err)
	}

	// File method replaces the token: files go into the sandbox, GH_TOKEN disappears.
	if _, err := svc.SaveCredentialFiles(ctx, user.ID, []string{"user"}, tool.Row.ID, map[string]string{".config/other.yml": "x"}); err == nil {
		t.Fatal("expected unknown credential path to be rejected")
	}
	if _, err := svc.SaveCredentialFiles(ctx, user.ID, []string{"user"}, tool.Row.ID, map[string]string{".config/gh/hosts.yml": "  "}); err == nil {
		t.Fatal("expected empty credential file to be rejected")
	}
	st, err = svc.SaveCredentialFiles(ctx, user.ID, []string{"user"}, tool.Row.ID, map[string]string{".config/gh/hosts.yml": "github.com:\n    oauth_token: gho_x"})
	if err != nil {
		t.Fatalf("save credential files: %v", err)
	}
	if st.Mode != clis.AuthModeFile || !st.InSandbox || !st.Connected {
		t.Fatalf("unexpected file status: %+v", st)
	}
	if env := svc.Env(ctx, ag); !clearedVar(env, "GH_TOKEN") {
		t.Fatalf("GH_TOKEN must be cleared for the file method, got %v", env)
	}
	if injs, _, err := svc.Egress(ctx, ag); err != nil || len(injs) != 0 {
		t.Fatalf("expected no injection for the file method, got %d err=%v", len(injs), err)
	}

	// Browser sign-in (default) also works.
	st, err = svc.SaveCLILoginFiles(ctx, user.ID, []string{"user"}, tool.Row.ID, map[string][]byte{".config/gh/hosts.yml": []byte("github.com: {}\n")}, "")
	if err != nil || st.Mode != clis.AuthModeCLILogin {
		t.Fatalf("save cli login files: %+v err=%v", st, err)
	}

	// Duplicate modes are rejected.
	bad := tool.Config
	bad.Auth.Alternatives = append(bad.Auth.Alternatives, clis.AuthConfig{Mode: clis.AuthModeFile, File: &clis.FileAuthConfig{Paths: []string{"a"}}})
	slug, name, desc, roles := "gh2", "GitHub", "", []string{"admin", "user"}
	if err := clis.ValidateTool(&slug, &name, &desc, &bad, &roles); err == nil {
		t.Fatal("expected duplicate sign-in modes to be rejected")
	}
}

func TestCLILoginSaveAndRoleFilter(t *testing.T) {
	svc, _, user, _ := newTestService(t)
	ctx := context.Background()

	tool, err := svc.CreateTool(ctx, "usr_admin", clis.ToolInput{
		Slug:         "ops-cli",
		Name:         "Ops CLI",
		AllowedRoles: []string{"admin"},
		Config: clis.ToolConfig{
			Auth: clis.AuthConfig{
				Mode: clis.AuthModeCLILogin,
				CLILogin: &clis.CLILoginConfig{
					Command:         "ops-cli login",
					CredentialPaths: []string{".config/ops/creds.json"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("create tool: %v", err)
	}

	// Regular user cannot see admin-only tool.
	list, err := svc.ListForUser(ctx, user.ID, []string{"user"})
	if err != nil || len(list) != 0 {
		t.Fatalf("expected 0 tools for user role, got %d err=%v", len(list), err)
	}
	if _, err := svc.SaveCLILoginFiles(ctx, user.ID, []string{"user"}, tool.Row.ID, map[string][]byte{".config/ops/creds.json": []byte(`{"ok":true}`)}, ""); err == nil {
		t.Fatal("expected ErrNotAllowed for user role")
	}

	// Admin can save captured files.
	st, err := svc.SaveCLILoginFiles(ctx, user.ID, []string{"admin"}, tool.Row.ID, map[string][]byte{".config/ops/creds.json": []byte(`{"ok":true}`)}, "ops@example.com")
	if err != nil {
		t.Fatalf("save cli login files: %v", err)
	}
	if !st.Connected || !st.InSandbox || st.Label != "ops@example.com" {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestPersonalScopePromoteAndMCPServers(t *testing.T) {
	svc, st, alice, ag := newTestService(t)
	ctx := context.Background()

	now := time.Now().Unix()
	if err := st.CreateUser(ctx, db.CreateUserParams{
		ID: "usr_bob", Email: "bob@example.com", Name: "Bob",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create bob: %v", err)
	}
	_ = st.AddUserRole(ctx, db.AddUserRoleParams{Role: "user", UserID: "usr_bob", Source: "config"})

	// Personal tools cannot specify aptPackages.
	if _, err := svc.CreatePersonalTool(ctx, alice.ID, clis.ToolInput{
		Slug: "bad-apt",
		Name: "Bad Apt",
		Config: clis.ToolConfig{
			Install: clis.InstallConfig{AptPackages: []string{"jq"}},
			Auth:    clis.AuthConfig{Mode: clis.AuthModeNone},
		},
	}); err == nil {
		t.Fatal("expected aptPackages validation error for personal tool")
	}

	// Alice creates a personal HTTP MCP server with token auth + install script.
	personal, err := svc.CreatePersonalTool(ctx, alice.ID, clis.ToolInput{
		Slug: "linear",
		Name: "Linear MCP",
		Config: clis.ToolConfig{
			Install: clis.InstallConfig{Script: "echo install-linear"},
			MCP: &clis.MCPConfig{
				Transport: clis.MCPTransportHTTP,
				URL:       "https://mcp.linear.app/mcp",
				Headers:   map[string]string{"Authorization": "Bearer {{placeholder}}"},
			},
			Auth: clis.AuthConfig{
				Mode:   clis.AuthModeToken,
				Fields: []clis.FieldSpec{{Name: "token", Label: "API Key", Secret: true, Required: true}},
				Egress: &clis.EgressAuthConfig{Hosts: []string{"mcp.linear.app"}, Header: "Authorization", PlaceholderOnly: true},
			},
		},
	})
	if err != nil {
		t.Fatalf("create personal tool: %v", err)
	}
	if personal.Scope() != clis.ScopePersonal || personal.Row.OwnerID != alice.ID {
		t.Fatalf("unexpected personal tool metadata: %+v", personal)
	}

	// Personal tools are NOT in the shared org LayerRecipe.
	_, _, hasInstall, err := svc.LayerRecipe(ctx)
	if err != nil || hasInstall {
		t.Fatalf("personal install should not enter org LayerRecipe: hasInstall=%v err=%v", hasInstall, err)
	}

	// Bob does not see Alice's personal tool.
	bobList, err := svc.ListForUser(ctx, "usr_bob", []string{"user"})
	if err != nil || len(bobList) != 0 {
		t.Fatalf("bob should not see alice's personal tool: len=%d err=%v", len(bobList), err)
	}

	// Unconnected auth-required MCP is NOT attached to Alice's sessions.
	mcps, err := svc.MCPServers(ctx, ag)
	if err != nil || len(mcps) != 0 {
		t.Fatalf("unconnected MCP should not be attached: %+v err=%v", mcps, err)
	}

	// Connect Alice's token -> MCP is now attached with placeholder header.
	if _, err := svc.ConnectToken(ctx, alice.ID, []string{"user"}, personal.Row.ID, map[string]string{"token": "lin_api_secret"}); err != nil {
		t.Fatalf("connect token: %v", err)
	}
	mcps, err = svc.MCPServers(ctx, ag)
	if err != nil || len(mcps) != 1 {
		t.Fatalf("expected 1 MCP after connect, got %+v err=%v", mcps, err)
	}
	if mcps[0].Slug != "linear" || mcps[0].Transport != clis.MCPTransportHTTP || !strings.Contains(mcps[0].Headers["Authorization"], "agenthold-cli-linear-token") {
		t.Fatalf("unexpected resolved MCP: %+v", mcps[0])
	}

	// Admin promotes Alice's personal tool to org-wide.
	promoted, err := svc.PromoteTool(ctx, "usr_admin", personal.Row.ID, "", []string{"admin", "user"})
	if err != nil {
		t.Fatalf("promote tool: %v", err)
	}
	if promoted.Scope() != clis.ScopeOrg || promoted.Row.OwnerID != "" {
		t.Fatalf("expected org scope after promote: %+v", promoted)
	}

	// Now it IS in the shared org LayerRecipe, Bob sees it, and Alice's credential stayed connected!
	_, script, hasInstall, err := svc.LayerRecipe(ctx)
	if err != nil || !hasInstall || !strings.Contains(script, "install-linear") {
		t.Fatalf("expected promoted tool in LayerRecipe: hasInstall=%v script=%q err=%v", hasInstall, script, err)
	}
	bobList, err = svc.ListForUser(ctx, "usr_bob", []string{"user"})
	if err != nil || len(bobList) != 1 || bobList[0].Connected {
		t.Fatalf("bob should see promoted tool unconnected: %+v err=%v", bobList, err)
	}
	aliceList, err := svc.ListForUser(ctx, alice.ID, []string{"user"})
	if err != nil || len(aliceList) != 1 || !aliceList[0].Connected {
		t.Fatalf("alice should keep her credential after promote: %+v err=%v", aliceList, err)
	}

	// Alice disables the org tool for herself -> MCP is detached without deleting her credential.
	if _, err := svc.SetUserPreference(ctx, alice.ID, []string{"user"}, promoted.Row.ID, false); err != nil {
		t.Fatalf("disable org tool for alice: %v", err)
	}
	mcps, err = svc.MCPServers(ctx, ag)
	if err != nil || len(mcps) != 0 {
		t.Fatalf("disabled MCP should not attach: %+v err=%v", mcps, err)
	}
}

// clearedVar reports whether env sets k to the empty string (clears it).
func clearedVar(env map[string]string, k string) bool {
	v, ok := env[k]
	return ok && v == ""
}

func TestForModeClearsOtherMethodsEnv(t *testing.T) {
	var gh clis.ToolConfig
	for _, p := range clis.Presets() {
		if p.ID == "gh" {
			gh = p.Config
		}
	}
	login := gh.ForMode(clis.AuthModeCLILogin)
	if v, ok := login.Env["GH_TOKEN"]; !ok || v != "" {
		t.Fatalf("browser sign-in must clear GH_TOKEN, got env %v", login.Env)
	}
	if login.Env["GH_PROMPT_DISABLED"] != "1" {
		t.Fatalf("tool env lost: %v", login.Env)
	}
	if tok := gh.ForMode(clis.AuthModeToken); tok.Env["GH_TOKEN"] != "{{placeholder}}" {
		t.Fatalf("token method must keep its GH_TOKEN, got %v", tok.Env)
	}
	if _, ok := gh.Env["GH_TOKEN"]; ok {
		t.Fatal("ForMode must not modify the tool's own env")
	}
}

func TestLayerRecipeIsolatesToolScripts(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	ctx := context.Background()

	if _, err := svc.CreateTool(ctx, "usr_admin", clis.ToolInput{
		Slug: "first-cli",
		Name: "First CLI",
		Config: clis.ToolConfig{
			Install: clis.InstallConfig{
				Script: "version=leaked\ncd /tmp\necho first-done",
			},
			Auth: clis.AuthConfig{Mode: clis.AuthModeNone},
		},
		AllowedRoles: []string{"admin", "user"},
	}); err != nil {
		t.Fatalf("create first tool: %v", err)
	}
	if _, err := svc.CreateTool(ctx, "usr_admin", clis.ToolInput{
		Slug: "gcx",
		Name: "Grafana CLI (gcx)",
		Config: clis.ToolConfig{
			Install: clis.InstallConfig{
				Script: `echo "second-version=${version:-unset}"`,
			},
			Auth: clis.AuthConfig{Mode: clis.AuthModeNone},
		},
		AllowedRoles: []string{"admin", "user"},
	}); err != nil {
		t.Fatalf("create second tool: %v", err)
	}

	_, script, hasInstall, err := svc.LayerRecipe(ctx)
	if err != nil || !hasInstall {
		t.Fatalf("LayerRecipe: hasInstall=%v err=%v", hasInstall, err)
	}
	out, err := exec.Command("bash", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("combined layer script failed: %v\nscript:\n%s\noutput:\n%s", err, script, out)
	}
	got := string(out)
	for _, want := range []string{
		"==> Installing First CLI (first-cli)",
		"first-done",
		"==> Installing Grafana CLI (gcx)",
		"second-version=unset",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in output:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Grafana CLI (gcx) (gcx)") {
		t.Errorf("should not duplicate slug in banner:\n%s", got)
	}
}

func TestRoleAllowed(t *testing.T) {
	_, roles, err := clis.ParseToolConfig(db.CliTool{AllowedRolesJson: "[]"})
	if err != nil || !clis.RoleAllowed([]string{"ops"}, roles) || clis.RoleAllowed(nil, roles) {
		t.Fatalf("unrestricted tool for active users: %v, %v", roles, err)
	}
	if !clis.RoleAllowed([]string{"user", "ops"}, []string{"ops"}) || clis.RoleAllowed([]string{"user"}, []string{"ops"}) {
		t.Fatal("custom role restriction")
	}
}
