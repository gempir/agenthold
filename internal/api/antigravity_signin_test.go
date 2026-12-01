package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/harness/antigravity"
	"github.com/gempir/agenthold/internal/logins"
)

// fakeAgyLogin is a stand-in for `agy acp --login`: it prints Google's
// sign-in URL, reads the code and, for the right one, stores a sign-in in
// $HOME the way agy does without a keyring.
const fakeAgyLogin = `#!/bin/sh
echo "Open this link in a browser to log in with Google:"
echo
echo "  https://accounts.google.com/o/oauth2/auth?access_type=offline&client_id=test&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&response_type=code&state=st-1"
IFS= read -r line
if [ "$line" != "good-code" ]; then
  echo "login failed: invalid code" >&2
  exit 1
fi
mkdir -p "$HOME/.gemini/antigravity-cli"
printf '%s' '{"token":{"refresh_token":"1//real-refresh-token"},"user":{"email":"alice@gmail.com"}}' > "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"
echo "Logged in."
`

func TestAntigravityGoogleAccountSignIn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	script := filepath.Join(t.TempDir(), "fake-agy-login.sh")
	if err := os.WriteFile(script, []byte(fakeAgyLogin), 0o755); err != nil {
		t.Fatal(err)
	}
	e.api.AntigravityLoginCmd = []string{"/bin/sh", script}
	alice := e.login("alice", "Alice", "a@example.com")

	// The Google account is a sign-in kind: it cannot be pasted.
	var list []gen.ProviderLoginInfo
	expect(t, "list", alice.do("GET", "/me/provider-logins", nil, &list), 200)
	var google *gen.ProviderLoginKind
	for _, p := range list {
		for i, k := range p.Kinds {
			if p.Provider == "antigravity" && k.Id == antigravity.KindGoogle {
				google = &p.Kinds[i]
			}
		}
	}
	if google == nil || !google.SignIn {
		t.Fatalf("antigravity kinds %+v", list)
	}
	expect(t, "paste a sign-in", alice.connect("antigravity", antigravity.KindGoogle, `{"token":"x"}`), 400)
	expect(t, "no sign-in for codex", alice.do("POST", "/me/provider-logins/codex/sign-in", nil, nil), 404)

	// Signing in needs a sandbox to run agy in.
	expect(t, "no agent yet", alice.do("POST", "/me/provider-logins/antigravity/sign-in", nil, nil), 409)
	host := e.fakeAgent(alice, "")

	var flow gen.HarnessAuthFlow
	expect(t, "start", alice.do("POST", "/me/provider-logins/antigravity/sign-in", map[string]any{}, &flow), 200)
	if flow.Status != gen.HarnessAuthFlowStatusWaitingForCode || flow.AuthorizationUrl == nil || !strings.Contains(*flow.AuthorizationUrl, "state=st-1") {
		t.Fatalf("start %+v", flow)
	}
	expect(t, "malformed code", alice.do("POST", "/me/provider-logins/antigravity/sign-in/submit", gen.SubmitProviderSignInJSONBody{FlowId: flow.FlowId, Code: "not a code"}, nil), 400)
	var done gen.HarnessAuthFlow
	expect(t, "submit", alice.do("POST", "/me/provider-logins/antigravity/sign-in/submit", gen.SubmitProviderSignInJSONBody{FlowId: flow.FlowId, Code: "good-code"}, &done), 200)
	if done.Status != gen.HarnessAuthFlowStatusCompleted {
		t.Fatalf("submit %+v", done)
	}

	// Connected on the account; nothing left in the sandbox that ran it.
	alice.do("GET", "/me/provider-logins", nil, &list)
	for _, p := range list {
		if p.Provider == "antigravity" && (p.Login == nil || p.Login.Kind != antigravity.KindGoogle || p.Login.Label != "Google account alice@gmail.com") {
			t.Fatalf("login %+v", p.Login)
		}
	}
	if left, _ := os.ReadDir(filepath.Join(e.home(host.Id), ".cache/agenthold-sign-in")); len(left) != 0 {
		t.Fatalf("throwaway home left: %v", left)
	}
	if _, err := e.readHome(host.Id, antigravity.TokenFile); err == nil {
		t.Fatal("the sign-in landed in the host agent's own home")
	}

	// An Antigravity agent gets the sign-in in its home when its harness
	// starts, marked as the platform's, and loses it with the login.
	var ag gen.Agent
	expect(t, "create antigravity agent", alice.do("POST", "/agents", gen.AgentInput{Name: "agy", Harness: ptr("antigravity")}, &ag), 201)
	e.sandboxes.Wait()
	if l := ag.Login; l.Source != "account" || !l.Connected || l.Kind == nil || *l.Kind != antigravity.KindGoogle {
		t.Fatalf("agent login %+v", ag.Login)
	}
	prepare := func() {
		t.Helper()
		row, err := e.store.GetAgent(t.Context(), ag.Id)
		if err != nil {
			t.Fatal(err)
		}
		ts, err := e.api.Wake(t.Context(), ag.Id, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.logins.Prepare(t.Context(), row, ts); err != nil {
			t.Fatal(err)
		}
	}
	prepare()
	if got, err := e.readHome(ag.Id, antigravity.TokenFile); err != nil || !strings.Contains(got, "1//real-refresh-token") {
		t.Fatalf("token file %q %v", got, err)
	}
	if _, err := e.readHome(ag.Id, antigravity.TokenFile+logins.DeliveredSuffix); err != nil {
		t.Fatal("no delivery marker")
	}
	if !alice.agent(ag.Id).CredentialsInSandbox {
		t.Fatal("credentials inside the sandbox are not flagged")
	}

	expect(t, "disconnect", alice.do("DELETE", "/me/provider-logins/antigravity", nil, nil), 204)
	prepare()
	if _, err := e.readHome(ag.Id, antigravity.TokenFile); err == nil {
		t.Fatal("token file kept after disconnecting")
	}
	if _, err := e.readHome(ag.Id, antigravity.TokenFile+logins.DeliveredSuffix); err == nil {
		t.Fatal("marker kept after disconnecting")
	}

	// A sign-in made inside the sandbox is not the platform's to remove.
	e.writeHome(ag.Id, antigravity.TokenFile, `{"own":"sign-in"}`)
	prepare()
	if got, _ := e.readHome(ag.Id, antigravity.TokenFile); got != `{"own":"sign-in"}` {
		t.Fatalf("own sign-in touched: %q", got)
	}

	// Cancelling ends the flow.
	expect(t, "start again", alice.do("POST", "/me/provider-logins/antigravity/sign-in", map[string]any{"agentId": host.Id}, &flow), 200)
	expect(t, "cancel", alice.do("POST", "/me/provider-logins/antigravity/sign-in/cancel", map[string]any{"flowId": flow.FlowId}, nil), 204)
	expect(t, "submit after cancel", alice.do("POST", "/me/provider-logins/antigravity/sign-in/submit", gen.SubmitProviderSignInJSONBody{FlowId: flow.FlowId, Code: "good-code"}, nil), 404)
}
