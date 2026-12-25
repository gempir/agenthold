package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/node"
)

func TestCLIToolsAdminAndTokenFlow(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"admin@example.com"} })
	admin := e.login("admin", "Admin", "admin@example.com")
	alice := e.login("alice", "Alice", "alice@example.com")

	// Presets: available to all authenticated users (for personal & org tools).
	var presets []gen.CLIPreset
	expect(t, "alice presets allowed", alice.do("GET", "/cli-presets", nil, &presets), 200)
	expect(t, "admin presets", admin.do("GET", "/cli-presets", nil, &presets), 200)
	if len(presets) < 3 {
		t.Fatalf("expected built-in presets, got %d", len(presets))
	}
	if presets[0].Id != "gh" || presets[0].Slug != "gh" {
		t.Fatalf("expected gh to be the first preset, got id=%q slug=%q", presets[0].Id, presets[0].Slug)
	}

	// Mock Grafana API for token verification.
	grafana := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer glsa_alice_token":
			_ = json.NewEncoder(w).Encode(map[string]string{"email": "alice@grafana.dev"})
		case "Bearer glsa_org_token":
			_ = json.NewEncoder(w).Encode(map[string]string{"email": "shared@grafana.dev"})
		default:
			http.Error(w, "nope", http.StatusUnauthorized)
		}
	}))
	defer grafana.Close()

	// Admin creates gcx tool with install script (auto-triggers shared CLI layer build).
	var created gen.CLITool
	expect(t, "create cli tool", admin.do("POST", "/cli-tools", map[string]any{
		"slug":        "gcx",
		"name":        "Grafana CLI",
		"description": "Query Grafana",
		"config": map[string]any{
			"install":      map[string]any{"script": "echo install gcx"},
			"instructions": "Run `gcx config check` to inspect Grafana.",
			"env":          map[string]string{"GRAFANA_TOKEN": "{{placeholder}}", "GCX_KEYCHAIN": "off"},
			"files":        map[string]string{".config/gcx/config.yaml": "user: {{user.email}}\n"},
			"auth": map[string]any{
				"mode":             "token",
				"allowOrgFallback": true,
				"fields":           []map[string]any{{"name": "token", "label": "Token", "secret": true, "required": true}},
				"egress":           map[string]any{"hosts": []string{"127.0.0.1"}, "header": "Authorization", "placeholderOnly": true},
				"verify":           map[string]any{"url": grafana.URL + "/api/user", "method": "GET", "labelJsonPath": "email"},
			},
		},
	}, &created), 201)

	// Wait for the managed CLI layer build to complete and ensure it stays hidden from /images.
	deadline := time.Now().Add(30 * time.Second)
	var listRes gen.CLIToolsList
	for time.Now().Before(deadline) {
		expect(t, "list cli tools", admin.do("GET", "/cli-tools", nil, &listRes), 200)
		if listRes.Layer.LatestRevision >= 1 && !listRes.Layer.Building {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if listRes.Layer.LatestRevision < 1 || len(listRes.Layer.Builds) == 0 {
		t.Fatalf("expected managed CLI layer build to succeed, got %+v", listRes.Layer)
	}
	var buildDetail gen.ImageBuildDetail
	expect(t, "get cli layer build", admin.do("GET", "/cli-tools/layer/builds/"+listRes.Layer.Builds[0].Id, nil, &buildDetail), 200)
	if !strings.Contains(buildDetail.Log, "Build finished") {
		t.Fatalf("expected build log, got %q", buildDetail.Log)
	}
	var imgs struct {
		Images []gen.CustomImage `json:"images"`
	}
	expect(t, "list custom images", admin.do("GET", "/images", nil, &imgs), 200)
	for _, img := range imgs.Images {
		if img.Id == clis.ManagedImageID {
			t.Fatal("managed CLI layer leaked into /images list")
		}
	}
	expect(t, "direct managed image get 404", admin.do("GET", "/images/"+clis.ManagedImageID, nil, nil), 404)

	// Admin sets org fallback token.
	expect(t, "set org cred", admin.do("PUT", "/cli-tools/"+created.Id+"/org-credential", map[string]any{
		"fields": map[string]string{"token": "glsa_org_token"},
	}, &created), 200)
	if !created.HasOrgCredential || created.OrgCredentialLabel != "shared@grafana.dev" {
		t.Fatalf("unexpected org cred state: %+v", created)
	}

	// Alice sees the tool using org fallback.
	var myCLIs []gen.UserCLIStatus
	expect(t, "alice list clis", alice.do("GET", "/me/clis", nil, &myCLIs), 200)
	if len(myCLIs) != 1 || !myCLIs[0].Connected || myCLIs[0].Source != gen.UserCLIStatusSourceOrgFallback {
		t.Fatalf("expected org fallback for alice, got %+v", myCLIs)
	}

	// Alice connects her own token.
	var connected gen.UserCLIStatus
	expect(t, "alice bad token", alice.do("PUT", "/me/clis/"+created.Id+"/token", map[string]any{
		"fields": map[string]string{"token": "invalid"},
	}, nil), 400)
	expect(t, "alice connect token", alice.do("PUT", "/me/clis/"+created.Id+"/token", map[string]any{
		"fields": map[string]string{"token": "glsa_alice_token"},
	}, &connected), 200)
	if !connected.Connected || connected.Source != gen.UserCLIStatusSourceUser || connected.Label != "alice@grafana.dev" {
		t.Fatalf("unexpected connected status: %+v", connected)
	}

	// Alice disconnects and returns to org fallback.
	expect(t, "alice disconnect", alice.do("DELETE", "/me/clis/"+created.Id, nil, nil), 204)
	expect(t, "alice list after disconnect", alice.do("GET", "/me/clis", nil, &myCLIs), 200)
	if myCLIs[0].Source != gen.UserCLIStatusSourceOrgFallback {
		t.Fatalf("expected org fallback after disconnect, got %s", myCLIs[0].Source)
	}

	// Admin deletes tool.
	expect(t, "delete tool", admin.do("DELETE", "/cli-tools/"+created.Id, nil, nil), 204)
}

func TestCLIOAuth2BrowserFlow(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"admin@example.com"} })
	admin := e.login("admin", "Admin", "admin@example.com")
	alice := e.login("alice", "Alice", "alice@example.com")

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = r.ParseForm()
			if r.Form.Get("code") != "oauth-code-123" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "tok-123",
				"refresh_token": "ref-123",
				"expires_in":    3600,
			})
		case "/userinfo":
			_ = json.NewEncoder(w).Encode(map[string]string{"email": "alice@work.example"})
		}
	}))
	defer idp.Close()

	var tool gen.CLITool
	expect(t, "create oauth tool", admin.do("POST", "/cli-tools", map[string]any{
		"slug": "work-cli",
		"name": "Work CLI",
		"config": map[string]any{
			"auth": map[string]any{
				"mode": "oauth2",
				"oauth": map[string]any{
					"flow":         "authorization_code",
					"authorizeUrl": idp.URL + "/authorize",
					"tokenUrl":     idp.URL + "/token",
					"userinfoUrl":  idp.URL + "/userinfo",
					"clientId":     "client-1",
					"scopes":       []string{"openid", "email"},
				},
				"egress": map[string]any{"hosts": []string{"api.work.example"}, "header": "Authorization", "placeholderOnly": true},
			},
		},
	}, &tool), 201)

	var start gen.CLIOAuthStart
	expect(t, "start oauth", alice.do("POST", "/me/clis/"+tool.Id+"/oauth/start", nil, &start), 200)
	if start.Flow != gen.CLIOAuthStartFlowAuthorizationCode || start.AuthorizationUrl == nil {
		t.Fatalf("unexpected oauth start: %+v", start)
	}
	parsed, err := url.Parse(*start.AuthorizationUrl)
	if err != nil {
		t.Fatal(err)
	}
	state := parsed.Query().Get("state")
	if state == "" {
		t.Fatal("missing state in authorizationUrl")
	}

	// Hit callback endpoint without following redirects.
	cbClient := &http.Client{
		Jar: alice.http.Jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := cbClient.Get(e.srv.URL + "/api/v1/me/clis/oauth/callback?code=oauth-code-123&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || !strings.Contains(resp.Header.Get("Location"), "/settings/clis?connected="+tool.Id) {
		t.Fatalf("unexpected callback redirect: status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}

	var myCLIs []gen.UserCLIStatus
	expect(t, "list after oauth", alice.do("GET", "/me/clis", nil, &myCLIs), 200)
	if len(myCLIs) != 1 || !myCLIs[0].Connected || myCLIs[0].Label != "alice@work.example" {
		t.Fatalf("expected connected oauth tool, got %+v", myCLIs)
	}
}

func TestCLILoginInteractiveFlowAndDelivery(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"admin@example.com"} })
	admin := e.login("admin", "Admin", "admin@example.com")
	alice := e.login("alice", "Alice", "alice@example.com")

	// Create an agent for Alice so interactive cli_login has a sandbox to run in.
	var ag gen.Agent
	expect(t, "create agent", alice.do("POST", "/agents", map[string]any{"name": "workstation", "harness": "fake"}, &ag), 201)

	// Fake CLI script that prints a login URL, reads a code from stdin, and writes a credential file in $HOME.
	script := filepath.Join(t.TempDir(), "fake-work-cli")
	body := `#!/bin/sh
echo "Open https://auth.work.example/login?state=xyz in your browser"
read -r code
if [ "$code" != "magic-code-42" ]; then
  echo "invalid code" >&2
  exit 1
fi
mkdir -p "$HOME/.config/workcli"
printf '{"token":"captured-secret","code":"%s"}\n' "$code" > "$HOME/.config/workcli/creds.json"
echo "Signed in!"
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	var tool gen.CLITool
	expect(t, "create cli_login tool", admin.do("POST", "/cli-tools", map[string]any{
		"slug": "workcli",
		"name": "Work Interactive CLI",
		"config": map[string]any{
			"files": map[string]string{".config/workcli/config.yaml": "endpoint: https://api.work.example\n"},
			"auth": map[string]any{
				"mode": "cli_login",
				"cliLogin": map[string]any{
					"command":         script,
					"credentialPaths": []string{".config/workcli/creds.json"},
					"callbackMode":    "auto",
				},
			},
		},
	}, &tool), 201)

	var started gen.CLILoginFlow
	expect(t, "start cli login", alice.do("POST", "/me/clis/"+tool.Id+"/cli-login/start", map[string]any{"agentId": ag.Id}, &started), 200)
	if started.Status != gen.CLILoginFlowStatusWaiting || started.AuthorizationUrl == nil || *started.AuthorizationUrl != "https://auth.work.example/login?state=xyz" {
		t.Fatalf("unexpected start response: %+v", started)
	}

	var done gen.CLILoginFlow
	expect(t, "submit code", alice.do("POST", "/me/clis/"+tool.Id+"/cli-login/submit", map[string]any{
		"flowId": started.FlowId,
		"input":  "magic-code-42",
	}, &done), 200)
	if done.Status != gen.CLILoginFlowStatusCompleted {
		t.Fatalf("expected completed, got %+v", done)
	}

	// Throwaway home must have been cleaned up.
	if entries, _ := os.ReadDir(filepath.Join(e.home(ag.Id), ".cache/agenthold-cli-sign-in")); len(entries) != 0 {
		t.Fatalf("throwaway sign-in dir was not cleaned up: %v", entries)
	}

	// Prepare delivers preset config + captured credential file into Alice's agent home.
	agRow, err := e.store.GetAgent(t.Context(), ag.Id)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.clis.Prepare(t.Context(), agRow, node.Client(e.api.Node, ag.Id)); err != nil {
		t.Fatalf("prepare cli files: %v", err)
	}
	if got, _ := e.readHome(ag.Id, ".config/workcli/creds.json"); !strings.Contains(got, "captured-secret") {
		t.Fatalf("expected captured cred file in agent home, got %q", got)
	}
	if got, _ := e.readHome(ag.Id, ".config/workcli/config.yaml"); !strings.Contains(got, "https://api.work.example") {
		t.Fatalf("expected preset config file in agent home, got %q", got)
	}

	// Disconnect + Prepare removes the captured credential file.
	expect(t, "disconnect cli_login", alice.do("DELETE", "/me/clis/"+tool.Id, nil, nil), 204)
	if err := e.clis.Prepare(t.Context(), agRow, node.Client(e.api.Node, ag.Id)); err != nil {
		t.Fatalf("prepare after disconnect: %v", err)
	}
	if got, err := e.readHome(ag.Id, ".config/workcli/creds.json"); err == nil && got != "" {
		t.Fatalf("expected captured cred file removed on disconnect, still has %q", got)
	}
}

func TestCLILoginTWGUsesInteractiveTerminal(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "alice@example.com")
	var ag gen.Agent
	expect(t, "create agent", alice.do("POST", "/agents", map[string]any{"name": "workstation", "harness": "fake"}, &ag), 201)

	bin := t.TempDir()
	body := `#!/bin/sh
[ -t 0 ] && [ -t 1 ] && [ -t 2 ] && [ -z "${TWG_AGENT_DEFAULTS+x}" ] || exit 1
: </dev/tty || exit 1
printf 'Enter setup code: '
read -r code
[ "$code" = "private-response" ] || exit 1
mkdir -p "$HOME/.config/twg"
printf 'fake credentials' > "$HOME/.config/twg/auth.conf"
`
	if err := os.WriteFile(filepath.Join(bin, "twg"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	var tool gen.CLITool
	expect(t, "save TWG tool", alice.do("POST", "/me/clis", map[string]any{
		"slug": "twg",
		"name": "Atlassian CLI",
		"config": map[string]any{
			"env": map[string]string{"PATH": bin + ":/usr/bin:/bin", "TWG_AGENT_DEFAULTS": "1"},
			"auth": map[string]any{
				"mode": "cli_login",
				"cliLogin": map[string]any{
					"command":         "twg setup --force-auth",
					"credentialPaths": []string{".config/twg/auth.conf"},
					"urlPattern":      `https://auth\.atlassian\.com/\S+`,
				},
			},
		},
	}, &tool), 201)

	path := "/me/clis/" + tool.Id + "/cli-login"
	var started gen.CLILoginFlow
	expect(t, "start TWG login", alice.do("POST", path+"/start", map[string]any{"agentId": ag.Id}, &started), 200)
	if started.Status != gen.CLILoginFlowStatusWaiting || started.Output == nil || !strings.Contains(*started.Output, "Enter setup code:") {
		t.Fatalf("expected a visible prompt while TWG waits for input, got %+v", started)
	}

	var done gen.CLILoginFlow
	expect(t, "submit TWG setup code", alice.do("POST", path+"/submit", map[string]any{
		"flowId": started.FlowId,
		"input":  "private-response",
	}, &done), 200)
	deadline := time.Now().Add(5 * time.Second)
	for done.Status == gen.CLILoginFlowStatusWaiting && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		expect(t, "poll TWG login", alice.do("GET", path+"/"+started.FlowId, nil, &done), 200)
	}
	if done.Status != gen.CLILoginFlowStatusCompleted || (done.Output != nil && strings.Contains(*done.Output, "private-response")) {
		t.Fatalf("expected completion without echoing the response, got %+v", done)
	}
}

func TestPersonalCLIToolsMCPAndPromote(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"admin@example.com"} })
	admin := e.login("admin", "Admin", "admin@example.com")
	alice := e.login("alice", "Alice", "alice@example.com")
	bob := e.login("bob", "Bob", "bob@example.com")

	// Alice creates a personal HTTP MCP tool with token auth.
	var created gen.CLITool
	expect(t, "alice create personal mcp", alice.do("POST", "/me/clis", map[string]any{
		"slug":        "linear-mcp",
		"name":        "Linear MCP",
		"description": "Manage Linear issues",
		"config": map[string]any{
			"mcp": map[string]any{
				"transport": "http",
				"url":       "https://mcp.linear.app/mcp",
				"headers":   map[string]string{"Authorization": "Bearer {{placeholder}}"},
			},
			"auth": map[string]any{
				"mode":   "token",
				"fields": []map[string]any{{"name": "token", "label": "API Token", "secret": true, "required": true}},
				"egress": map[string]any{"hosts": []string{"mcp.linear.app"}, "header": "Authorization", "placeholderOnly": true},
			},
		},
	}, &created), 201)
	if created.Scope != gen.CLIToolScopePersonal || !created.HasMcp {
		t.Fatalf("expected personal mcp tool, got %+v", created)
	}

	// Bob cannot see, edit, or delete Alice's personal tool.
	var bobList []gen.UserCLIStatus
	expect(t, "bob list", bob.do("GET", "/me/clis", nil, &bobList), 200)
	if len(bobList) != 0 {
		t.Fatalf("bob should not see alice's personal tool: %+v", bobList)
	}
	expect(t, "bob delete alice personal 404", bob.do("DELETE", "/me/clis/"+created.Id+"/config", nil, nil), 404)

	// Alice connects her token and can toggle enable/disable.
	var st gen.UserCLIStatus
	expect(t, "alice connect personal mcp", alice.do("PUT", "/me/clis/"+created.Id+"/token", map[string]any{
		"fields": map[string]string{"token": "lin_secret_123"},
	}, &st), 200)
	if !st.Connected || !st.HasMcp || st.Scope != gen.UserCLIStatusScopePersonal || !st.Enabled {
		t.Fatalf("unexpected alice status: %+v", st)
	}

	// Non-admin cannot promote.
	expect(t, "alice promote forbidden", alice.do("POST", "/cli-tools/"+created.Id+"/promote", map[string]any{}, nil), 403)

	// Admin sees Alice's personal tool in /cli-tools and promotes it to org-wide.
	var adminList gen.CLIToolsList
	expect(t, "admin list includes personal", admin.do("GET", "/cli-tools", nil, &adminList), 200)
	if len(adminList.Tools) != 1 || adminList.Tools[0].Scope != gen.CLIToolScopePersonal || adminList.Tools[0].OwnerEmail == nil || *adminList.Tools[0].OwnerEmail != "alice@example.com" {
		t.Fatalf("expected admin to see alice's personal tool with ownerEmail: %+v", adminList.Tools)
	}

	var promoted gen.CLITool
	expect(t, "admin promote", admin.do("POST", "/cli-tools/"+created.Id+"/promote", map[string]any{
		"allowedRoles": []string{"admin", "user"},
	}, &promoted), 200)
	if promoted.Scope != gen.CLIToolScopeOrg {
		t.Fatalf("expected org scope after promote: %+v", promoted)
	}

	// Now Bob sees the promoted tool, Alice's credential stayed connected, and Bob can toggle it off for himself.
	expect(t, "bob sees promoted tool", bob.do("GET", "/me/clis", nil, &bobList), 200)
	if len(bobList) != 1 || bobList[0].Scope != gen.UserCLIStatusScopeOrg || !bobList[0].Enabled {
		t.Fatalf("unexpected bob list after promote: %+v", bobList)
	}
	var disabled gen.UserCLIStatus
	expect(t, "bob disables org tool for self", bob.do("PUT", "/me/clis/"+promoted.Id+"/enabled", map[string]any{"enabled": false}, &disabled), 200)
	if disabled.Enabled {
		t.Fatalf("expected disabled for bob: %+v", disabled)
	}
	var aliceList []gen.UserCLIStatus
	expect(t, "alice stays enabled & connected", alice.do("GET", "/me/clis", nil, &aliceList), 200)
	if len(aliceList) != 1 || !aliceList[0].Enabled || !aliceList[0].Connected {
		t.Fatalf("unexpected alice list after bob disabled: %+v", aliceList)
	}
}

func TestCLIAlternativeMethodsFileConnect(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(c *config.Config) { c.Auth.Admins = []string{"admin@example.com"} })
	admin := e.login("admin", "Admin", "admin@example.com")
	alice := e.login("alice", "Alice", "alice@example.com")

	var ag gen.Agent
	expect(t, "create agent", alice.do("POST", "/agents", map[string]any{"name": "workstation", "harness": "fake"}, &ag), 201)

	var tool gen.CLITool
	expect(t, "create multi-method tool", admin.do("POST", "/cli-tools", map[string]any{
		"slug": "gh",
		"name": "GitHub CLI",
		"config": map[string]any{
			"auth": map[string]any{
				"mode":  "cli_login",
				"label": "Sign in with browser",
				"cliLogin": map[string]any{
					"command":         "gh auth login --web",
					"credentialPaths": []string{".config/gh/hosts.yml"},
				},
				"alternatives": []map[string]any{
					{"mode": "file", "label": "Credentials file", "file": map[string]any{"paths": []string{".config/gh/hosts.yml"}}},
				},
			},
		},
	}, &tool), 201)
	if tool.Config.Auth.Alternatives == nil || len(*tool.Config.Auth.Alternatives) != 1 {
		t.Fatalf("expected alternatives to round-trip, got %+v", tool.Config.Auth)
	}

	var list []gen.UserCLIStatus
	expect(t, "list my clis", alice.do("GET", "/me/clis", nil, &list), 200)
	if len(list) != 1 || list[0].Methods == nil || len(*list[0].Methods) != 2 {
		t.Fatalf("expected two sign-in methods, got %+v", list)
	}
	if m := (*list[0].Methods)[1]; m.Mode != gen.UserCLIAuthMethodModeFile || m.FilePaths == nil || (*m.FilePaths)[0] != ".config/gh/hosts.yml" {
		t.Fatalf("unexpected file method: %+v", m)
	}

	var st gen.UserCLIStatus
	expect(t, "connect files", alice.do("PUT", "/me/clis/"+tool.Id+"/files", map[string]any{
		"files": map[string]string{".config/gh/hosts.yml": "github.com:\n    oauth_token: gho_pasted"},
	}, &st), 200)
	if !st.Connected || st.ConnectedMode == nil || *st.ConnectedMode != "file" {
		t.Fatalf("unexpected status after file connect: %+v", st)
	}

	agRow, err := e.store.GetAgent(t.Context(), ag.Id)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := e.api.Wake(t.Context(), ag.Id, func(string) {})
	if err != nil {
		t.Fatalf("wake agent: %v", err)
	}
	if err := e.clis.Prepare(t.Context(), agRow, sess); err != nil {
		t.Fatalf("prepare cli files: %v", err)
	}
	if got, err := e.readHome(ag.Id, ".config/gh/hosts.yml"); err != nil || !strings.Contains(got, "gho_pasted") {
		t.Fatalf("expected pasted hosts.yml in agent home, got %q (err=%v)", got, err)
	}
}

func TestCLILoginTerminalInteractiveTWGFlow(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "alice@example.com")
	bob := e.login("bob", "Bob", "bob@example.com")
	var ag gen.Agent
	expect(t, "create agent", alice.do("POST", "/agents", map[string]any{"name": "workstation", "harness": "fake"}, &ag), 201)

	bin := t.TempDir()
	// Fake TWG script asserting real TTY, unset TWG_AGENT_DEFAULTS & TWG_PLAIN_TUI,
	// printing both an ANSI-colored OAuth URL and a secondary Bitbucket token URL,
	// accepting single-char/line answers and writing auth.conf.
	body := `#!/bin/sh
[ -t 0 ] && [ -t 1 ] && [ -z "${TWG_AGENT_DEFAULTS+x}" ] && [ -z "${TWG_PLAIN_TUI+x}" ] || exit 2
printf '  Visit: \033[38;5;74mhttps://auth.atlassian.com/oauth/activate?user_code=ABCD-1234\033[39m\n'
printf '  Open in browser? [Y/n] '
read -r open_ans
[ "$open_ans" = "n" ] || exit 3
printf '  Visit: \033[38;5;74mhttps://id.atlassian.com/manage-profile/security/api-tokens?appId=bitbucket\033[39m\n'
printf '  Paste Bitbucket token: '
read -r bb_token
[ "$bb_token" = "bb-secret-token" ] || exit 4
mkdir -p "$HOME/.config/twg"
printf '{"profiles":[{"bbcToken":"%s"}]}\n' "$bb_token" > "$HOME/.config/twg/auth-profiles.json"
`
	if err := os.WriteFile(filepath.Join(bin, "twg"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate an existing saved TWG tool that still had TWG_PLAIN_TUI=1 and the
	// older auth.atlassian.com-only urlPattern in the database.
	var tool gen.CLITool
	expect(t, "save TWG tool", alice.do("POST", "/me/clis", map[string]any{
		"slug": "twg",
		"name": "Atlassian CLI",
		"config": map[string]any{
			"env": map[string]string{"PATH": bin + ":/usr/bin:/bin", "TWG_AGENT_DEFAULTS": "1"},
			"auth": map[string]any{
				"mode": "cli_login",
				"cliLogin": map[string]any{
					"command":         "twg setup --force-auth",
					"credentialPaths": []string{".config/twg/auth.conf"},
					"env":             map[string]string{"TWG_PLAIN_TUI": "1"},
					"urlPattern":      `https://auth\.atlassian\.com/\S+`,
				},
			},
		},
	}, &tool), 201)

	// Another user cannot open Alice's personal CLI login terminal.
	res := bob.raw("GET", "/me/clis/"+tool.Id+"/cli-login/terminal", nil)
	res.Body.Close()
	expect(t, "outsider cli login terminal", res.StatusCode, 404)

	// Cross-origin WebSocket must be rejected.
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1/me/clis/" + tool.Id + "/cli-login/terminal?cols=100&rows=30&agentId=" + ag.Id
	if _, r, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: alice.http, HTTPHeader: http.Header{"Origin": {"https://evil.example"}}}); err == nil {
		t.Fatal("cross-origin cli-login websocket accepted")
	} else if r != nil && r.Body != nil {
		r.Body.Close()
	}

	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: alice.http,
		HTTPHeader: http.Header{"Origin": {e.srv.URL}},
	})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial cli-login terminal: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()

	type msg struct {
		Type    string `json:"type"`
		URL     string `json:"url"`
		Message string `json:"message"`
		Label   string `json:"label"`
		Code    int    `json:"code"`
	}
	var urls []string
	var completed bool
	var out bytes.Buffer
	sentFirst := false
	sentToken := false
	for !completed {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("ws read: %v (urls=%v out=%q)", err, urls, out.String())
		}
		if typ == websocket.MessageBinary {
			out.Write(data)
			if !sentFirst && strings.Contains(out.String(), "Open in browser?") {
				sentFirst = true
				_ = ws.Write(ctx, websocket.MessageBinary, []byte("n\n"))
			}
			if !sentToken && strings.Contains(out.String(), "Paste Bitbucket token:") {
				sentToken = true
				_ = ws.Write(ctx, websocket.MessageBinary, []byte("bb-secret-token\n"))
			}
			continue
		}
		var m msg
		if err := jsonUnmarshalTest(data, &m); err != nil {
			t.Fatal(err)
		}
		switch m.Type {
		case "url":
			urls = append(urls, m.URL)
		case "completed":
			completed = true
		case "error", "exit":
			t.Fatalf("unexpected %s: %+v (out=%q)", m.Type, m, out.String())
		}
	}

	if len(urls) != 2 ||
		urls[0] != "https://auth.atlassian.com/oauth/activate?user_code=ABCD-1234" ||
		urls[1] != "https://id.atlassian.com/manage-profile/security/api-tokens?appId=bitbucket" {
		t.Fatalf("expected both Atlassian OAuth and Bitbucket URLs, got %v", urls)
	}

	// Throwaway home must be cleaned up after completion.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		entries, _ := os.ReadDir(filepath.Join(e.home(ag.Id), ".cache/agenthold-cli-sign-in"))
		if len(entries) == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if entries, _ := os.ReadDir(filepath.Join(e.home(ag.Id), ".cache/agenthold-cli-sign-in")); len(entries) != 0 {
		t.Fatalf("throwaway sign-in dir was not cleaned up: %v", entries)
	}

	agRow, err := e.store.GetAgent(t.Context(), ag.Id)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.clis.Prepare(t.Context(), agRow, node.Client(e.api.Node, ag.Id)); err != nil {
		t.Fatalf("prepare cli files: %v", err)
	}
	if got, _ := e.readHome(ag.Id, ".config/twg/auth-profiles.json"); !strings.Contains(got, `"bbcToken":"bb-secret-token"`) {
		t.Fatalf("expected captured auth-profiles.json with bitbucket token, got %q", got)
	}
}

func TestCLILoginTerminalLocalhostCallbackReplay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "alice@example.com")
	var ag gen.Agent
	expect(t, "create agent", alice.do("POST", "/agents", map[string]any{"name": "workstation", "harness": "fake"}, &ag), 201)

	// Start a local callback listener on 127.0.0.1 to simulate a CLI's local OAuth server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gotCode := make(chan string, 1)
	cbSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCode <- r.URL.Query().Get("code")
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = cbSrv.Serve(ln) }()
	defer cbSrv.Close()
	addr := ln.Addr().String()

	script := filepath.Join(t.TempDir(), "fake-oauth-cli")
	body := "#!/bin/sh\n" +
		"echo \"Open https://auth.grafana.example/oauth?redirect_uri=http%3A%2F%2F" + url.QueryEscape(addr) + "%2Fcallback\"\n" +
		"read -r done_line\n" +
		"mkdir -p \"$HOME/.config/gcx\"\n" +
		"echo 'token: ok' > \"$HOME/.config/gcx/config.yaml\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	var tool gen.CLITool
	expect(t, "save gcx tool", alice.do("POST", "/me/clis", map[string]any{
		"slug": "gcx-cb",
		"name": "Grafana Cloud",
		"config": map[string]any{
			"auth": map[string]any{
				"mode": "cli_login",
				"cliLogin": map[string]any{
					"command":         script,
					"credentialPaths": []string{".config/gcx/config.yaml"},
					"callbackMode":    "auto",
				},
			},
		},
	}, &tool), 201)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1/me/clis/" + tool.Id + "/cli-login/terminal?agentId=" + ag.Id
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: alice.http,
		HTTPHeader: http.Header{"Origin": {e.srv.URL}},
	})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = ws.CloseNow() }()

	type msg struct {
		Type    string `json:"type"`
		Needed  bool   `json:"needed"`
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	needsCallback := false
	callbackOK := false
	completed := false
	for !completed {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if typ == websocket.MessageBinary {
			continue
		}
		var m msg
		if err := jsonUnmarshalTest(data, &m); err != nil {
			t.Fatal(err)
		}
		switch m.Type {
		case "needs_callback":
			if m.Needed {
				needsCallback = true
				_ = wsjson.Write(ctx, ws, map[string]any{
					"type": "callback",
					"url":  "http://" + addr + "/callback?code=cb-42",
				})
			}
		case "callback_result":
			if !m.OK {
				t.Fatalf("callback failed: %s", m.Message)
			}
			callbackOK = true
			_ = ws.Write(ctx, websocket.MessageBinary, []byte("done\n"))
		case "completed":
			completed = true
		case "error", "exit":
			t.Fatalf("unexpected %s: %+v", m.Type, m)
		}
	}
	if !needsCallback || !callbackOK {
		t.Fatalf("expected needsCallback=%v and callbackOK=%v", needsCallback, callbackOK)
	}
	select {
	case code := <-gotCode:
		if code != "cb-42" {
			t.Fatalf("expected callback code cb-42, got %q", code)
		}
	default:
		t.Fatal("callback server never received request")
	}
}
