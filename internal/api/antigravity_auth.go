package api

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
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
	authFlowTTL           = 10 * time.Minute
	// signInHomes holds the throwaway homes of account sign-ins, relative
	// to the home of the sandbox that runs them.
	signInHomes = ".cache/agenthold-sign-in"
)

type activeHarnessAuth struct {
	id string
	// key identifies what the flow signs in (an agent, or a user's account
	// login); at most one flow per key is active.
	key     string
	authURL antigravity.AuthorizationURL
	proc    *tunnel.Process
	cancel  context.CancelFunc
	timer   *time.Timer
	// finish runs once agy exited successfully; it returns the message to
	// show.
	finish func(ctx context.Context) (string, error)
	// cleanup runs when the flow ends, however it ends.
	cleanup func()

	mu         sync.Mutex
	lastOutput string
	closeOnce  sync.Once
}

func (f *activeHarnessAuth) noteOutput(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	f.mu.Lock()
	f.lastOutput = line
	f.mu.Unlock()
}

func (f *activeHarnessAuth) output() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastOutput
}

func (f *activeHarnessAuth) close() {
	f.closeOnce.Do(func() {
		if f.timer != nil {
			f.timer.Stop()
		}
		if f.proc != nil {
			_ = f.proc.Close()
		}
		if f.cancel != nil {
			f.cancel()
		}
		if f.cleanup != nil {
			f.cleanup()
		}
	})
}

type harnessAuthManager struct {
	mu    sync.Mutex
	flows map[string]*activeHarnessAuth // by key
}

func newHarnessAuthManager() *harnessAuthManager {
	return &harnessAuthManager{flows: map[string]*activeHarnessAuth{}}
}

func (m *harnessAuthManager) put(flow *activeHarnessAuth) {
	m.mu.Lock()
	prev := m.flows[flow.key]
	m.flows[flow.key] = flow
	m.mu.Unlock()
	if prev != nil && prev != flow {
		prev.close()
	}
}

func (m *harnessAuthManager) take(key, flowID string) *activeHarnessAuth {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.flows[key]
	if f == nil || (flowID != "" && f.id != flowID) {
		return nil
	}
	delete(m.flows, key)
	if f.timer != nil {
		f.timer.Stop()
	}
	return f
}

func (m *harnessAuthManager) cancel(key, flowID string) bool {
	f := m.take(key, flowID)
	if f != nil {
		f.close()
	}
	return f != nil
}

func agentFlowKey(agentID string) string { return "agent:" + agentID }

func accountFlowKey(userID, provider string) string { return "login:" + userID + "/" + provider }

// keep (re)registers a flow waiting for its code and arms its expiry.
func (a *API) keep(flow *activeHarnessAuth) {
	flow.timer = time.AfterFunc(authFlowTTL, func() {
		a.authFlows.cancel(flow.key, flow.id)
	})
	a.authFlows.put(flow)
}

// agyLoginCmd is the command of agy's terminal-auth login.
func (a *API) agyLoginCmd() []string {
	if len(a.AntigravityLoginCmd) > 0 {
		return a.AntigravityLoginCmd
	}
	return []string{"agy", "acp", "--disable-telemetry", "--login"}
}

// startAgyLogin runs cmd in ts and waits for Google's sign-in URL. The flow
// is kept waiting for the code, or finished if agy exited successfully
// without asking for one.
func (a *API) startAgyLogin(ctx context.Context, ts *tunnel.Session, cmd []string, env map[string]string, flow *activeHarnessAuth) (gen.HarnessAuthFlow, error) {
	// A detached context: the sign-in outlives this request (also across
	// remote edge nodes, where streams end with their opener's context).
	procCtx, procCancel := context.WithTimeout(context.Background(), authFlowTTL+time.Minute)
	flow.cancel = procCancel
	urlCh := make(chan antigravity.AuthorizationURL, 1)
	inspectLine := func(line string) {
		flow.noteOutput(line)
		if parsed, ok := antigravity.ExtractAuthorizationURL(line); ok {
			select {
			case urlCh <- parsed:
			default:
			}
		}
	}

	proc, err := ts.StartHarness(procCtx, cmd, env, inspectLine)
	if err != nil {
		flow.close()
		return gen.HarnessAuthFlow{}, errStatus(http.StatusConflict, fmt.Sprintf("could not start Antigravity sign-in: %v", err))
	}
	flow.proc = proc

	// Drain stdout so agy never blocks on the pipe, looking for the URL.
	go func() {
		sc := bufio.NewScanner(proc.Stdout)
		sc.Buffer(make([]byte, 4096), 256*1024)
		for sc.Scan() {
			inspectLine(sc.Text())
		}
	}()

	waitCtx, cancel := context.WithTimeout(ctx, authFlowURLTimeout)
	defer cancel()

	select {
	case parsed := <-urlCh:
		flow.authURL = parsed
		a.keep(flow)
		u := parsed.URL
		return gen.HarnessAuthFlow{FlowId: flow.id, Status: gen.HarnessAuthFlowStatusWaitingForCode, AuthorizationUrl: &u}, nil

	case <-proc.Done():
		defer flow.close()
		if code, procErr := proc.ExitCode(); procErr == nil && code == 0 {
			msg, err := flow.finish(context.WithoutCancel(ctx))
			if err != nil {
				return gen.HarnessAuthFlow{}, err
			}
			return gen.HarnessAuthFlow{FlowId: flow.id, Status: gen.HarnessAuthFlowStatusCompleted, Message: &msg}, nil
		}
		return gen.HarnessAuthFlow{}, errStatus(http.StatusConflict, flow.failure("sign-in exited before producing a login URL"))

	case <-waitCtx.Done():
		flow.close()
		if errors.Is(ctx.Err(), context.Canceled) {
			return gen.HarnessAuthFlow{}, ctx.Err()
		}
		if out := flow.output(); out != "" {
			return gen.HarnessAuthFlow{}, errStatus(http.StatusGatewayTimeout, "timed out waiting for Google sign-in URL: "+out)
		}
		return gen.HarnessAuthFlow{}, errStatus(http.StatusGatewayTimeout, "timed out waiting for Antigravity to print a Google sign-in URL")
	}
}

// failure describes why agy failed: its last output line, or what.
func (f *activeHarnessAuth) failure(what string) string {
	if out := f.output(); out != "" {
		return out
	}
	code, err := f.proc.ExitCode()
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%s (exit code %d)", what, code)
}

// submitAgyLogin hands the user's code to the flow under key and waits for
// agy to finish. A malformed code keeps the flow for another try.
func (a *API) submitAgyLogin(ctx context.Context, key, flowID, code string) (gen.HarnessAuthFlow, error) {
	if strings.TrimSpace(flowID) == "" {
		return gen.HarnessAuthFlow{}, badRequest("flowId is required")
	}
	flow := a.authFlows.take(key, flowID)
	if flow == nil {
		return gen.HarnessAuthFlow{}, errStatus(http.StatusNotFound, "sign-in session expired or not found; start sign-in again")
	}
	validated, err := antigravity.ValidateLoginResponse(flow.authURL, code)
	if err != nil {
		// Keep the flow so the user can fix a typo without starting over.
		a.keep(flow)
		return gen.HarnessAuthFlow{}, badRequest(err.Error())
	}
	defer flow.close()
	failed := func(msg string) (gen.HarnessAuthFlow, error) {
		return gen.HarnessAuthFlow{FlowId: flow.id, Status: gen.HarnessAuthFlowStatusFailed, Message: &msg}, nil
	}

	if _, err := flow.proc.Write([]byte(validated + "\n")); err != nil {
		return failed(fmt.Sprintf("could not deliver code to Antigravity: %v", err))
	}
	waitCtx, cancel := context.WithTimeout(ctx, authFlowSubmitTimeout)
	defer cancel()
	select {
	case <-flow.proc.Done():
		if code, procErr := flow.proc.ExitCode(); procErr != nil || code != 0 {
			return failed(flow.failure("Antigravity sign-in failed"))
		}
		msg, err := flow.finish(context.WithoutCancel(ctx))
		if err != nil {
			var in *logins.InputError
			if errors.As(err, &in) {
				return failed(in.Error())
			}
			return gen.HarnessAuthFlow{}, err
		}
		return gen.HarnessAuthFlow{FlowId: flow.id, Status: gen.HarnessAuthFlowStatusCompleted, Message: &msg}, nil
	case <-waitCtx.Done():
		msg := "timed out waiting for Antigravity to finish signing in"
		if out := flow.output(); out != "" {
			msg += ": " + out
		}
		return failed(msg)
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
	flow := &activeHarnessAuth{id: id.New("af"), key: agentFlowKey(ag.ID)}
	flow.finish = func(ctx context.Context) (string, error) {
		_ = a.Store.MarkCredentialsInSandbox(ctx, ag.ID)
		a.Sessions.Disconnect(ag.ID)
		a.record(ctx, ag, audit.HarnessLogin, "oauth-personal", nil)
		return "Signed in to Antigravity.", nil
	}
	out, err := a.startAgyLogin(ctx, ts, a.agyLoginCmd(), ad.Environment(harness.Config{Model: ag.Model}), flow)
	if err != nil {
		return nil, err
	}
	return gen.StartHarnessAuth200JSONResponse(out), nil
}

// SubmitHarnessAuth implements gen.StrictServerInterface.
func (a *API) SubmitHarnessAuth(ctx context.Context, req gen.SubmitHarnessAuthRequestObject) (gen.SubmitHarnessAuthResponseObject, error) {
	if _, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentAuthLogin); err != nil {
		return nil, err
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
	if _, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentAuthLogin); err != nil {
		return nil, err
	}
	flowID := ""
	if req.Body != nil && req.Body.FlowId != nil {
		flowID = *req.Body.FlowId
	}
	a.authFlows.cancel(agentFlowKey(req.AgentId), flowID)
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
func (a *API) signInSandbox(ctx context.Context, userID string, agentID *string) (string, error) {
	if agentID != nil && *agentID != "" {
		if _, err := a.authz.Agent(ctx, userID, *agentID, authz.AgentAuthLogin); err != nil {
			return "", err
		}
		return *agentID, nil
	}
	rows, err := a.Store.ListUserAgents(ctx, userID)
	if err != nil {
		return "", err
	}
	pick := ""
	for _, r := range rows {
		role, err := a.authz.RoleOf(ctx, userID, r.Agent)
		if err != nil {
			return "", err
		}
		if !authz.Can(role, authz.AgentAuthLogin) || r.Agent.Kind == "app" {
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

	flow := &activeHarnessAuth{id: id.New("af"), key: accountFlowKey(u.ID, ad.ID)}
	home := signInHomes + "/" + flow.id
	flow.cleanup = func() {
		rctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = ts.Remove(rctx, home, true)
	}
	flow.finish = func(ctx context.Context) (string, error) {
		var buf bytes.Buffer
		if err := ts.ReadFile(ctx, home+"/"+antigravity.TokenFile, nil, &limitedWriter{w: &buf, n: 64 * 1024}); err != nil {
			return "", &logins.InputError{Err: errors.New("Antigravity finished without storing a Google sign-in")}
		}
		l, err := a.Logins.Connect(ctx, u.ID, ad.ID, kind.ID, buf.String())
		if err != nil {
			return "", err
		}
		return "Connected " + l.Label + ".", nil
	}
	// The throwaway home: agy keeps the sign-in there, not in the agent's
	// own home, and it is removed when the flow ends.
	cmd := append([]string{"/bin/sh", "-c", `HOME="$HOME/$0" && export HOME && mkdir -p "$HOME" && exec "$@"`, home}, a.agyLoginCmd()...)
	out, err := a.startAgyLogin(ctx, ts, cmd, ad.Environment(harness.Config{}), flow)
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
	a.authFlows.cancel(accountFlowKey(me(ctx).ID, req.Provider), flowID)
	return gen.CancelProviderSignIn204Response{}, nil
}

// limitedWriter fails once more than n bytes were written.
type limitedWriter struct {
	w interface{ Write([]byte) (int, error) }
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, errors.New("file too large")
	}
	l.n -= len(p)
	return l.w.Write(p)
}
