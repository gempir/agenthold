package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/harness/antigravity"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/logins"
	"github.com/gempir/agenthold/internal/tunnel"
)

// Antigravity's Google sign-in is agy's own: `agy acp --login`, the command
// of the ACP terminal-auth method it advertises. It prints Google's sign-in
// URL (redirecting to a page that shows a code), reads the code from stdin
// and stores the sign-in. The server runs it in a sandbox, hands the URL to
// the browser and the pasted code to agy; it never talks to Google itself.
//
// Two flows use it: signing in one agent's sandbox (/agents/{id}/harness/auth)
// and connecting the Google account as an account login
// (/me/provider-logins/antigravity/sign-in), which runs agy with a throwaway
// home and keeps the token file it wrote.

const (
	authFlowURLTimeout    = 25 * time.Second
	authFlowSubmitTimeout = 30 * time.Second
)

func agentFlowKey(agentID string) string { return "agent:" + agentID }

func accountFlowKey(userID, provider string) string { return "login:" + userID + "/" + provider }

// agyLoginCmd is the command of agy's terminal-auth login.
func (a *API) agyLoginCmd() []string {
	if len(a.AntigravityLoginCmd) > 0 {
		return a.AntigravityLoginCmd
	}
	return []string{"agy", "acp", "--disable-telemetry", "--login"}
}

// startAgyLogin runs agy's login in ts (in a throwaway home under homes,
// if not empty) and waits for Google's sign-in URL. The flow under key is
// kept waiting for the code, or finished if agy exited successfully without
// asking for one; finish persists the sign-in and returns the message to
// show.
func (a *API) startAgyLogin(ctx context.Context, ts *tunnel.Session, key, homes string, env map[string]string, finish func(context.Context, *signInFlow) (string, error)) (gen.HarnessAuthFlow, error) {
	flowID := id.New("af")
	home := ""
	if homes != "" {
		home = homes + "/" + flowID
	}
	flow := newSignInFlow(flowID, key, ts, home)
	flow.matchURL = func(line string) (string, bool) {
		parsed, ok := antigravity.ExtractAuthorizationURL(line)
		return parsed.URL, ok
	}
	flow.finish = finish
	// agy's last output line, or what failed.
	flow.exitMessage = func(code int, err error) string {
		st := flow.state()
		if st.lastLine != "" {
			return st.lastLine
		}
		if err != nil {
			return err.Error()
		}
		what := "Antigravity sign-in failed"
		if st.url == "" {
			what = "sign-in exited before producing a login URL"
		}
		return fmt.Sprintf("%s (exit code %d)", what, code)
	}
	if err := flow.start(ctx, a.agyLoginCmd(), env, false); err != nil {
		return gen.HarnessAuthFlow{}, errStatus(http.StatusConflict, fmt.Sprintf("could not start Antigravity sign-in: %v", err))
	}

	waitCtx, cancel := context.WithTimeout(ctx, authFlowURLTimeout)
	defer cancel()

	select {
	case <-flow.urlFound:
		a.signIns.keep(flow)
		u := flow.state().url
		return gen.HarnessAuthFlow{FlowId: flow.id, Status: gen.HarnessAuthFlowStatusWaitingForCode, AuthorizationUrl: &u}, nil

	case <-flow.done:
		defer flow.close()
		st := flow.state()
		if st.completed {
			return gen.HarnessAuthFlow{FlowId: flow.id, Status: gen.HarnessAuthFlowStatusCompleted, Message: &st.value}, nil
		}
		if st.err != nil {
			return gen.HarnessAuthFlow{}, st.err
		}
		return gen.HarnessAuthFlow{}, errStatus(http.StatusConflict, st.failed)

	case <-waitCtx.Done():
		flow.close()
		if errors.Is(ctx.Err(), context.Canceled) {
			return gen.HarnessAuthFlow{}, ctx.Err()
		}
		if out := flow.state().lastLine; out != "" {
			return gen.HarnessAuthFlow{}, errStatus(http.StatusGatewayTimeout, "timed out waiting for Google sign-in URL: "+out)
		}
		return gen.HarnessAuthFlow{}, errStatus(http.StatusGatewayTimeout, "timed out waiting for Antigravity to print a Google sign-in URL")
	}
}

// submitAgyLogin hands the user's code to the flow under key and waits for
// agy to finish. A malformed code keeps the flow for another try.
func (a *API) submitAgyLogin(ctx context.Context, key, flowID, code string) (gen.HarnessAuthFlow, error) {
	if strings.TrimSpace(flowID) == "" {
		return gen.HarnessAuthFlow{}, badRequest("flowId is required")
	}
	flow := a.signIns.take(key, flowID)
	if flow == nil {
		return gen.HarnessAuthFlow{}, errStatus(http.StatusNotFound, "sign-in session expired or not found; start sign-in again")
	}
	pending, err := antigravity.ParseAuthorizationURL(flow.state().url)
	validated := ""
	if err == nil {
		validated, err = antigravity.ValidateLoginResponse(pending, code)
	}
	if err != nil {
		// Keep the flow so the user can fix a typo without starting over.
		a.signIns.keep(flow)
		return gen.HarnessAuthFlow{}, badRequest(err.Error())
	}
	defer flow.close()
	failed := func(msg string) gen.HarnessAuthFlow {
		return gen.HarnessAuthFlow{FlowId: flow.id, Status: gen.HarnessAuthFlowStatusFailed, Message: &msg}
	}

	if err := flow.write(validated); err != nil {
		return failed(fmt.Sprintf("could not deliver code to Antigravity: %v", err)), nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, authFlowSubmitTimeout)
	defer cancel()
	select {
	case <-flow.done:
		st := flow.state()
		if st.completed {
			return gen.HarnessAuthFlow{FlowId: flow.id, Status: gen.HarnessAuthFlowStatusCompleted, Message: &st.value}, nil
		}
		var in *logins.InputError
		if st.err != nil && !errors.As(st.err, &in) {
			return gen.HarnessAuthFlow{}, st.err
		}
		return failed(st.failed), nil
	case <-waitCtx.Done():
		msg := "timed out waiting for Antigravity to finish signing in"
		if out := flow.state().lastLine; out != "" {
			msg += ": " + out
		}
		return failed(msg), nil
	}
}

// StartHarnessAuth implements gen.StrictServerInterface: Google sign-in
// inside the agent's own sandbox (the agent can read it).
func (a *API) StartHarnessAuth(ctx context.Context, req gen.StartHarnessAuthRequestObject) (gen.StartHarnessAuthResponseObject, error) {
	u := me(ctx)
	acc, err := a.authz.Agent(ctx, u.ID, req.AgentId, authz.AgentAuthLogin)
	if err != nil {
		return nil, err
	}
	ag := acc.Row.Agent
	if logins.IsTeamAgent(ag) {
		return nil, errStatus(http.StatusForbidden, "team agents cannot sign in with a personal account; use team or organization API credentials instead")
	}
	if ag.Harness != "antigravity" {
		return nil, badRequest("interactive browser sign-in is only supported for the Antigravity harness")
	}
	ad, ok := harness.Get(ag.Harness)
	if !ok {
		return nil, errStatus(http.StatusInternalServerError, "antigravity harness adapter is not registered")
	}
	ts, err := a.Wake(ctx, ag.ID, func(string) {})
	if err != nil {
		return nil, err
	}
	finish := func(ctx context.Context, _ *signInFlow) (string, error) {
		err := a.Store.MarkCredentialsInSandbox(context.WithoutCancel(ctx), ag.ID)
		a.Sessions.Disconnect(ag.ID)
		if err != nil {
			return "", fmt.Errorf("record sandbox credentials: %w", err)
		}
		a.record(ctx, ag, audit.HarnessLogin, "oauth-personal", nil)
		return "Signed in to Antigravity.", nil
	}
	out, err := a.startAgyLogin(ctx, ts, agentFlowKey(ag.ID), "", ad.Environment(harness.Config{Model: ag.Model}), finish)
	if err != nil {
		return nil, err
	}
	return gen.StartHarnessAuth200JSONResponse(out), nil
}

// SubmitHarnessAuth implements gen.StrictServerInterface.
func (a *API) SubmitHarnessAuth(ctx context.Context, req gen.SubmitHarnessAuthRequestObject) (gen.SubmitHarnessAuthResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentAuthLogin)
	if err != nil {
		return nil, err
	}
	if logins.IsTeamAgent(acc.Row.Agent) {
		return nil, errStatus(http.StatusForbidden, "team agents cannot sign in with a personal account; use team or organization API credentials instead")
	}
	if req.Body == nil {
		return nil, badRequest("flowId is required")
	}
	out, err := a.submitAgyLogin(ctx, agentFlowKey(req.AgentId), req.Body.FlowId, req.Body.Code)
	if err != nil {
		return nil, err
	}
	return gen.SubmitHarnessAuth200JSONResponse(out), nil
}

// CancelHarnessAuth implements gen.StrictServerInterface.
func (a *API) CancelHarnessAuth(ctx context.Context, req gen.CancelHarnessAuthRequestObject) (gen.CancelHarnessAuthResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentAuthLogin)
	if err != nil {
		return nil, err
	}
	if logins.IsTeamAgent(acc.Row.Agent) {
		return nil, errStatus(http.StatusForbidden, "team agents cannot sign in with a personal account; use team or organization API credentials instead")
	}
	flowID := ""
	if req.Body != nil && req.Body.FlowId != nil {
		flowID = *req.Body.FlowId
	}
	a.signIns.cancel(agentFlowKey(req.AgentId), flowID)
	return gen.CancelHarnessAuth204Response{}, nil
}

// signInAdapter returns the harness of an account sign-in: one of this
// server's account-login harnesses with a sign-in kind.
func (a *API) signInAdapter(provider string) (*harness.Adapter, harness.LoginKind, bool) {
	ad, al, ok := a.loginAdapter(provider)
	if !ok || a.Logins == nil || provider != "antigravity" {
		return nil, harness.LoginKind{}, false
	}
	for _, k := range al.LoginKinds() {
		if k.SignIn {
			return ad, k, true
		}
	}
	return nil, harness.LoginKind{}, false
}

// signInSandbox picks the agent whose sandbox runs an account sign-in: the
// one asked for, else one the user may sign in, preferring a running one.
// Never picks a team agent's sandbox for a personal account sign-in.
func (a *API) signInSandbox(ctx context.Context, userID string, agentID *string) (string, error) {
	if agentID != nil && *agentID != "" {
		acc, err := a.authz.Agent(ctx, userID, *agentID, authz.AgentAuthLogin)
		if err != nil {
			return "", err
		}
		if logins.IsTeamAgent(acc.Row.Agent) {
			return "", errStatus(http.StatusForbidden, "personal sign-in cannot run in a team agent's sandbox; use a personal agent instead")
		}
		return *agentID, nil
	}
	rows, err := a.Store.ListUserAgents(ctx, userID)
	if err != nil {
		return "", err
	}
	pick := ""
	for _, r := range rows {
		if r.Agent.OwnerID != userID || logins.IsTeamAgent(r.Agent) {
			continue
		}
		role, err := a.authz.RoleOf(ctx, userID, r.Agent)
		if err != nil {
			return "", err
		}
		if !authz.Can(role, authz.AgentAuthLogin) {
			continue
		}
		if ok, err := a.Node.Connected(ctx, r.Agent.ID); err == nil && ok {
			return r.Agent.ID, nil
		}
		if pick == "" {
			pick = r.Agent.ID
		}
	}
	if pick == "" {
		return "", errStatus(http.StatusConflict, "signing in runs Antigravity in the sandbox of one of your agents: create an agent first")
	}
	return pick, nil
}

// StartProviderSignIn implements gen.StrictServerInterface: connects the
// user's Google account as their Antigravity account login. agy runs with a
// throwaway home in one of the user's sandboxes; the token file it writes
// there is stored and the home removed.
func (a *API) StartProviderSignIn(ctx context.Context, req gen.StartProviderSignInRequestObject) (gen.StartProviderSignInResponseObject, error) {
	if auth.ViaToken(ctx) {
		return nil, errStatus(http.StatusForbidden, "provider logins can only be connected when signed in, not with a token")
	}
	ad, kind, ok := a.signInAdapter(req.Provider)
	if !ok {
		return nil, errNotFound
	}
	u := me(ctx)
	var want *string
	if req.Body != nil {
		want = req.Body.AgentId
	}
	agentID, err := a.signInSandbox(ctx, u.ID, want)
	if err != nil {
		return nil, err
	}
	ts, err := a.Wake(ctx, agentID, func(string) {})
	if err != nil {
		return nil, err
	}

	// agy runs in a throwaway home: it keeps the sign-in there, not in the
	// agent's own home, and the home is removed when the flow ends.
	finish := func(ctx context.Context, f *signInFlow) (string, error) {
		var buf bytes.Buffer
		if err := ts.ReadFile(ctx, f.home+"/"+antigravity.TokenFile, nil, tunnel.LimitWriter(&buf, 64*1024)); err != nil {
			return "", &logins.InputError{Err: errors.New("the Antigravity login finished without storing a Google sign-in")}
		}
		l, err := a.Logins.Connect(ctx, u.ID, ad.ID, kind.ID, buf.String())
		if err != nil {
			return "", err
		}
		return "Connected " + l.Label + ".", nil
	}
	out, err := a.startAgyLogin(ctx, ts, accountFlowKey(u.ID, ad.ID), signInHomes, ad.Environment(harness.Config{}), finish)
	if err != nil {
		return nil, err
	}
	return gen.StartProviderSignIn200JSONResponse(out), nil
}

// SubmitProviderSignIn implements gen.StrictServerInterface.
func (a *API) SubmitProviderSignIn(ctx context.Context, req gen.SubmitProviderSignInRequestObject) (gen.SubmitProviderSignInResponseObject, error) {
	if _, _, ok := a.signInAdapter(req.Provider); !ok {
		return nil, errNotFound
	}
	if req.Body == nil {
		return nil, badRequest("flowId is required")
	}
	out, err := a.submitAgyLogin(ctx, accountFlowKey(me(ctx).ID, req.Provider), req.Body.FlowId, req.Body.Code)
	if err != nil {
		return nil, err
	}
	return gen.SubmitProviderSignIn200JSONResponse(out), nil
}

// CancelProviderSignIn implements gen.StrictServerInterface.
func (a *API) CancelProviderSignIn(ctx context.Context, req gen.CancelProviderSignInRequestObject) (gen.CancelProviderSignInResponseObject, error) {
	if _, _, ok := a.signInAdapter(req.Provider); !ok {
		return nil, errNotFound
	}
	flowID := ""
	if req.Body != nil && req.Body.FlowId != nil {
		flowID = *req.Body.FlowId
	}
	a.signIns.cancel(accountFlowKey(me(ctx).ID, req.Provider), flowID)
	return gen.CancelProviderSignIn204Response{}, nil
}
