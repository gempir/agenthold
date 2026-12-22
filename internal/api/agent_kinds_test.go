package api_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/logins"
)

func TestAgentKindsAndTeamAPICredentials(t *testing.T) {
	t.Parallel()
	e := localEnv(t, "root", "pw pw pw")
	root, _ := e.localLogin("root", "pw pw pw")
	alice := e.login("alice", "Alice", "alice@example.com")
	bob := e.login("bob", "Bob", "bob@example.com")
	carol := e.login("carol", "Carol", "carol@example.com")
	eve := e.login("eve", "Eve", "eve@example.com")

	for _, r := range []string{"eng", "eng-lead"} {
		expect(t, "role "+r, root.do("POST", "/admin/roles", gen.RoleInput{Name: r}, nil), 201)
	}
	var team gen.Team
	expect(t, "create team", root.do("POST", "/admin/teams", gen.TeamInput{
		Name: "Engineering",
		Roles: []gen.TeamRoleGrant{
			{Role: "eng", Access: gen.TeamAccessMember},
			{Role: "eng-lead", Access: gen.TeamAccessMaintainer},
		},
	}, &team), 201)
	for c, r := range map[*client]string{alice: "eng", bob: "eng", carol: "eng-lead"} {
		expect(t, "assign "+r, root.do("PUT", "/admin/users/"+c.me().Id+"/roles", gen.UserRolesInput{Roles: []string{r}}, nil), 200)
	}

	// Alice connects personal credentials (a Claude subscription + a fake token).
	expect(t, "alice claude sub", alice.connect("claude-code", "oauth-token", "sk-ant-oat01-alice-personal-sub-1111"), 200)
	expect(t, "alice fake token", alice.connect("fake", "token", "fake-alice-personal-2222"), 200)

	// Validation of kind + teamId combinations.
	expect(t, "team without teamId", alice.do("POST", "/agents", gen.AgentInput{
		Name: "bad1", Harness: ptr("fake"), Kind: ptr(gen.AgentKindTeam),
	}, nil), 400)
	expect(t, "personal with teamId", alice.do("POST", "/agents", gen.AgentInput{
		Name: "bad2", Harness: ptr("fake"), Kind: ptr(gen.AgentKindPersonal), TeamId: &team.Id,
	}, nil), 400)
	expect(t, "invalid kind", alice.do("POST", "/agents", gen.AgentInput{
		Name: "bad3", Harness: ptr("fake"), Kind: ptr(gen.AgentKind("shared")),
	}, nil), 400)

	// Personal agent: defaults to personal, binds creator's personal login.
	var personal gen.Agent
	expect(t, "create personal", alice.do("POST", "/agents", gen.AgentInput{
		Name: "mine", Harness: ptr("claude-code"),
	}, &personal), 201)
	e.sandboxes.Wait()
	if personal.Kind != gen.AgentKindPersonal || personal.Team != nil || personal.Login.Source != gen.AgentLoginSourceAccount || !personal.Login.Connected {
		t.Fatalf("personal agent = %+v", personal)
	}

	// Team agent: never binds creator's personal subscription or account login.
	var teamAg gen.Agent
	expect(t, "create team agent", alice.do("POST", "/agents", gen.AgentInput{
		Name: "eng-bot", Harness: ptr("claude-code"), Kind: ptr(gen.AgentKindTeam), TeamId: &team.Id,
	}, &teamAg), 201)
	e.sandboxes.Wait()
	if teamAg.Kind != gen.AgentKindTeam || teamAg.Team == nil || teamAg.Team.Id != team.Id {
		t.Fatalf("team agent = %+v", teamAg)
	}
	if teamAg.Login.Source != gen.AgentLoginSourceTeam || teamAg.Login.Connected || teamAg.Login.User != nil {
		t.Fatalf("team agent login should be unconnected team source, got %+v", teamAg.Login)
	}
	if injs := e.injections(teamAg.Id).Injections; len(injs) != 0 {
		t.Fatalf("team agent got personal login injections: %+v", injs)
	}

	// Team agent refuses personal login binding, Antigravity sandbox sign-in, and terminal auth.
	expect(t, "use my logins on team agent", alice.do("PUT", "/agents/"+teamAg.Id+"/login", nil, nil), 403)
	expect(t, "harness auth on team agent", alice.do("POST", "/agents/"+teamAg.Id+"/harness/auth/start", map[string]any{}, nil), 403)
	termRes := alice.raw("GET", "/agents/"+teamAg.Id+"/terminal?auth=claude-login", nil)
	_ = termRes.Body.Close()
	expect(t, "terminal auth on team agent", termRes.StatusCode, 403)
	expect(t, "personal provider sign-in on team sandbox", alice.do("POST", "/me/provider-logins/antigravity/sign-in", map[string]any{"agentId": teamAg.Id}, nil), 403)

	// Org OAuth token is NEVER used by a team agent (only API credentials are).
	expect(t, "org oauth token", root.do("PUT", "/org/providers/claude-code", gen.OrgProviderLoginInput{
		Kind:       gen.OrgProviderLoginInputKindOauthToken,
		Credential: ptr("sk-ant-oat01-org-subscription-3333"),
		Enabled:    ptr(true),
	}, nil), 200)
	gotTeam := alice.agent(teamAg.Id)
	if gotTeam.Login.Connected || gotTeam.Login.Source != gen.AgentLoginSourceTeam {
		t.Fatalf("team agent must ignore org oauth_token, got %+v", gotTeam.Login)
	}
	if injs := e.injections(teamAg.Id).Injections; len(injs) != 0 {
		t.Fatalf("team agent injected org oauth_token: %+v", injs)
	}

	// Org API key DOES work as fallback for team agents.
	expect(t, "org api key", root.do("PUT", "/org/providers/claude-code", gen.OrgProviderLoginInput{
		Kind:       gen.OrgProviderLoginInputKindApiKey,
		Credential: ptr("sk-ant-api03-org-key-4444"),
		Label:      ptr("Org key"),
		Enabled:    ptr(true),
	}, nil), 200)
	gotTeam = alice.agent(teamAg.Id)
	if !gotTeam.Login.Connected || gotTeam.Login.Source != gen.AgentLoginSourceOrg || gotTeam.Login.Kind == nil || *gotTeam.Login.Kind != "api_key" {
		t.Fatalf("team agent should fall back to org api_key, got %+v", gotTeam.Login)
	}
	if injs := e.injections(teamAg.Id).Injections; len(injs) != 1 || injs[0].Value != "sk-ant-api03-org-key-4444" {
		t.Fatalf("team agent org api key injections = %+v", injs)
	}

	// Team provider permissions & validation.
	expect(t, "eve cannot list team providers", eve.do("GET", "/teams/"+team.Id+"/providers", nil, nil), 403)
	var providers []gen.TeamProviderLogin
	expect(t, "bob (member) can list team providers", bob.do("GET", "/teams/"+team.Id+"/providers", nil, &providers), 200)
	if len(providers) == 0 {
		t.Fatal("expected supported providers list")
	}
	expect(t, "bob (member) cannot set team provider", bob.do("PUT", "/teams/"+team.Id+"/providers/claude-code", gen.TeamProviderLoginInput{
		Kind:       gen.TeamProviderLoginInputKindApiKey,
		Credential: ptr("sk-ant-api03-bob-key-0000"),
	}, nil), 403)

	// Subscription tokens and oauth_token kind are rejected for team providers.
	code, _ := carol.rawJSON("PUT", "/teams/"+team.Id+"/providers/claude-code", map[string]any{
		"kind":       "oauth_token",
		"credential": "sk-ant-oat01-sneaky-sub-5555",
	})
	expect(t, "team rejects oauth_token kind", code, 400)
	expect(t, "team rejects claude subscription token in api_key", carol.do("PUT", "/teams/"+team.Id+"/providers/claude-code", gen.TeamProviderLoginInput{
		Kind:       gen.TeamProviderLoginInputKindApiKey,
		Credential: ptr("sk-ant-oat01-sneaky-sub-5555"),
	}, nil), 400)
	expect(t, "team rejects chatgpt access token in codex api_key", carol.do("PUT", "/teams/"+team.Id+"/providers/codex", gen.TeamProviderLoginInput{
		Kind:       gen.TeamProviderLoginInputKindApiKey,
		Credential: ptr("at-chatgpt-sub-token-6666"),
	}, nil), 400)
	expect(t, "team rejects google oauth json in antigravity api_key", carol.do("PUT", "/teams/"+team.Id+"/providers/antigravity", gen.TeamProviderLoginInput{
		Kind:       gen.TeamProviderLoginInputKindApiKey,
		Credential: ptr(`{"refresh_token":"1//sub"}`),
	}, nil), 400)

	// Maintainer configures team API key: overrides org API key and never echoes secret.
	const teamSecret = "sk-ant-api03-team-secret-7777"
	code, body := carol.rawJSON("PUT", "/teams/"+team.Id+"/providers/claude-code", gen.TeamProviderLoginInput{
		Kind:       gen.TeamProviderLoginInputKindApiKey,
		Credential: ptr(teamSecret),
		Label:      ptr("Eng Anthropic key"),
		Enabled:    ptr(true),
	})
	expect(t, "carol sets team api key", code, 200)
	if strings.Contains(body, teamSecret) {
		t.Fatal("team provider response leaked secret")
	}
	var saved gen.TeamProviderLogin
	if err := json.Unmarshal([]byte(body), &saved); err != nil || !saved.Configured || !saved.Enabled || saved.Label == nil || *saved.Label != "Eng Anthropic key" {
		t.Fatalf("saved team provider = %s", body)
	}
	gotTeam = alice.agent(teamAg.Id)
	if !gotTeam.Login.Connected || gotTeam.Login.Source != gen.AgentLoginSourceTeam || gotTeam.Login.Kind == nil || *gotTeam.Login.Kind != "api_key" {
		t.Fatalf("team agent should use team api_key, got %+v", gotTeam.Login)
	}
	if injs := e.injections(teamAg.Id).Injections; len(injs) != 1 || injs[0].Value != teamSecret {
		t.Fatalf("team agent injections = %+v", injs)
	}

	// Deleting team API key falls back to org API key.
	expect(t, "bob cannot delete", bob.do("DELETE", "/teams/"+team.Id+"/providers/claude-code", nil, nil), 403)
	expect(t, "carol deletes team key", carol.do("DELETE", "/teams/"+team.Id+"/providers/claude-code", nil, nil), 204)
	gotTeam = alice.agent(teamAg.Id)
	if gotTeam.Login.Source != gen.AgentLoginSourceOrg || !gotTeam.Login.Connected {
		t.Fatalf("expected fallback to org api key, got %+v", gotTeam.Login)
	}

	// Sandbox subscription credential files are scrubbed on team agent Prepare.
	var fakeTeam gen.Agent
	expect(t, "create fake team agent", alice.do("POST", "/agents", gen.AgentInput{
		Name: "fake-team", Harness: ptr("fake"), Kind: ptr(gen.AgentKindTeam), TeamId: &team.Id,
	}, &fakeTeam), 201)
	e.sandboxes.Wait()
	credPath := filepath.Join(e.home(fakeTeam.Id), ".fakeagent", "credentials")
	if err := os.MkdirAll(filepath.Dir(credPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credPath, []byte("personal-sub-leftover"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Prompting runs logins.Prepare, which scrubs CredentialPaths on team agents
	// and never delivers Alice's personal fake token.
	if ans := e.ask(alice, fakeTeam.Id, "whoami"); ans != "token= account=" {
		t.Fatalf("team fake agent saw %q, want empty", ans)
	}
	if _, err := os.Stat(credPath); !os.IsNotExist(err) {
		t.Fatalf("sandbox credential file was not scrubbed on team agent: %v", err)
	}

	// Now configure a team API key for fake and verify delivery through proxy.
	expect(t, "team fake key", carol.do("PUT", "/teams/"+team.Id+"/providers/fake", gen.TeamProviderLoginInput{
		Kind:       gen.TeamProviderLoginInputKindApiKey,
		Credential: ptr("fake-team-api-key-8888"),
		Enabled:    ptr(true),
	}, nil), 200)
	if ans := e.ask(alice, fakeTeam.Id, "whoami"); !strings.Contains(ans, "agenthold-placeholder-") || strings.Contains(ans, "8888") {
		t.Fatalf("team fake agent should see placeholder, got %q", ans)
	}
	if injs := e.injections(fakeTeam.Id).Injections; len(injs) != 1 || injs[0].Value != "fake-team-api-key-8888" {
		t.Fatalf("team fake injections = %+v", injs)
	}
	_ = logins.SourceTeam
}

func TestConvertAndClonePersonalVsTeamGuards(t *testing.T) {
	t.Parallel()
	e := localEnv(t, "root", "pw pw pw")
	root, _ := e.localLogin("root", "pw pw pw")
	alice := e.login("alice", "Alice", "alice@example.com")
	expect(t, "role", root.do("POST", "/admin/roles", gen.RoleInput{Name: "ops"}, nil), 201)
	var team gen.Team
	expect(t, "team", root.do("POST", "/admin/teams", gen.TeamInput{
		Name:  "Ops",
		Roles: []gen.TeamRoleGrant{{Role: "ops", Access: gen.TeamAccessMaintainer}},
	}, &team), 201)
	expect(t, "give ops", root.do("PUT", "/admin/users/"+alice.me().Id+"/roles", gen.UserRolesInput{Roles: []string{"ops"}}, nil), 200)
	expect(t, "alice fake", alice.connect("fake", "token", "fake-alice-personal-9999"), 200)

	// Clean personal agent can be converted to team; doing so clears login_user_id immediately.
	clean := e.fakeAgent(alice, "clean")
	if clean.Kind != gen.AgentKindPersonal || !clean.Login.Connected || clean.Login.Source != gen.AgentLoginSourceAccount {
		t.Fatalf("clean = %+v", clean)
	}
	var converted gen.Agent
	expect(t, "convert clean to team", alice.do("PATCH", "/agents/"+clean.Id, gen.AgentPatch{
		Kind: ptr(gen.AgentKindTeam), TeamId: &team.Id,
	}, &converted), 200)
	if converted.Kind != gen.AgentKindTeam || converted.Team == nil || converted.Team.Id != team.Id || converted.Login.User != nil || converted.Login.Connected {
		t.Fatalf("converted = %+v", converted)
	}
	if injs := e.injections(clean.Id).Injections; len(injs) != 0 {
		t.Fatalf("personal injections survived conversion to team: %+v", injs)
	}

	// Personal agent with credentials inside sandbox CANNOT be converted or cloned as a team agent.
	dirty := e.fakeAgent(alice, "dirty")
	if err := e.store.MarkCredentialsInSandbox(t.Context(), dirty.Id); err != nil {
		t.Fatal(err)
	}
	expect(t, "refuse convert dirty to team", alice.do("PATCH", "/agents/"+dirty.Id, gen.AgentPatch{
		Kind: ptr(gen.AgentKindTeam), TeamId: &team.Id,
	}, nil), http.StatusConflict)
	expect(t, "refuse clone dirty as team", alice.do("POST", "/agents/"+dirty.Id+"/clone", gen.CloneInput{
		Name: "dirty-team-clone", Kind: ptr(gen.AgentKindTeam), TeamId: &team.Id,
	}, nil), http.StatusConflict)

	// Clean agent cloned as a team agent starts as team with no personal login binding.
	clean2 := e.fakeAgent(alice, "clean2")
	var teamClone gen.Agent
	expect(t, "clone clean as team", alice.do("POST", "/agents/"+clean2.Id+"/clone", gen.CloneInput{
		Name: "team-clone", Kind: ptr(gen.AgentKindTeam), TeamId: &team.Id,
	}, &teamClone), 201)
	e.sandboxes.Wait()
	if teamClone.Kind != gen.AgentKindTeam || teamClone.Team == nil || teamClone.Team.Id != team.Id || teamClone.Login.User != nil || teamClone.Login.Connected {
		t.Fatalf("teamClone = %+v", teamClone)
	}

	// Deleting the team returns its agents to personal kind (without auto-binding personal logins).
	expect(t, "delete team", root.do("DELETE", "/admin/teams/"+team.Id, nil, nil), 204)
	after := alice.agent(teamClone.Id)
	if after.Kind != gen.AgentKindPersonal || after.Team != nil {
		t.Fatalf("after team delete = %+v", after)
	}
}
