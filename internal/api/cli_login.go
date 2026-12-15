package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

const (
	cliLoginStartTimeout  = 15 * time.Second
	cliLoginSubmitTimeout = 30 * time.Second
)

var defaultLoginURLRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

// cliLoginURLMatcher finds the browser sign-in URL with re, skipping the
// CLI's localhost listener URLs.
func cliLoginURLMatcher(re *regexp.Regexp) func(string) (string, bool) {
	return func(line string) (string, bool) {
		m := re.FindString(line)
		if m == "" {
			return "", false
		}
		cleaned := strings.TrimRight(m, ".,;)]}")
		u, err := url.Parse(cleaned)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return "", false
		}
		switch strings.ToLower(u.Hostname()) {
		case "localhost", "127.0.0.1", "::1":
			return "", false
		}
		return cleaned, true
	}
}

// cliLoginSnapshot is what the UI sees of a CLI login flow.
func cliLoginSnapshot(f *signInFlow) gen.CLILoginFlow {
	st := f.state()
	out := gen.CLILoginFlow{
		FlowId:       f.id,
		Status:       gen.CLILoginFlowStatusWaiting,
		CallbackMode: ptrStr(f.callbackMode),
	}
	if st.url != "" {
		out.AuthorizationUrl = ptrStr(st.url)
	}
	if st.output != "" {
		out.Output = ptrStr(st.output)
	}
	if st.completed {
		out.Status = gen.CLILoginFlowStatusCompleted
		if st.value != "" {
			out.Label = ptrStr(st.value)
			out.Message = ptrStr("Connected " + st.value + ".")
		}
	} else if st.failed != "" {
		out.Status = gen.CLILoginFlowStatusFailed
		out.Message = ptrStr(st.failed)
	}
	return out
}

func cliFlowKey(userID, toolID string) string { return "cli:" + userID + "/" + toolID }

func ptrStr(s string) *string { return &s }

func (a *API) authorizeCLILoginTool(ctx context.Context, u *db.User, toolID string) (clis.ToolSummary, string, error) {
	if auth.ViaToken(ctx) {
		return clis.ToolSummary{}, "", errStatus(http.StatusForbidden, "interactive CLI sign-in requires a browser session")
	}
	if a.CLIs == nil {
		return clis.ToolSummary{}, "", errNotFound
	}
	role := string(authz.UserRole(*u))
	tool, err := a.CLIs.GetTool(ctx, toolID)
	if err != nil {
		return clis.ToolSummary{}, "", mapCLIErr(err)
	}
	if tool.Row.OwnerID != "" {
		if tool.Row.OwnerID != u.ID {
			return clis.ToolSummary{}, "", errNotFound
		}
	} else {
		if tool.Row.Enabled == 0 {
			return clis.ToolSummary{}, "", errNotFound
		}
		if !clis.RoleAllowed(role, tool.AllowedRoles) {
			return clis.ToolSummary{}, "", errStatus(http.StatusForbidden, clis.ErrNotAllowed.Error())
		}
	}
	tool.Config = tool.Config.ForMode(clis.AuthModeCLILogin)
	if tool.Config.Auth.Mode != clis.AuthModeCLILogin || tool.Config.Auth.CLILogin == nil {
		return clis.ToolSummary{}, "", badRequest("this CLI tool does not use interactive CLI login")
	}
	return tool, role, nil
}

func prepareCLILoginHome(ctx context.Context, ts *tunnel.Session, home string, u *db.User, tool clis.ToolSummary) (map[string]string, error) {
	if err := ts.Mkdir(ctx, home, true); err != nil {
		return nil, errStatus(http.StatusConflict, fmt.Sprintf("create throwaway home: %v", err))
	}
	vars := map[string]string{
		"user.email": u.Email,
		"user.name":  u.Name,
		"slug":       tool.Row.Slug,
	}
	for relPath, body := range tool.Config.Files {
		rendered := clis.RenderSimpleTemplate(body, vars)
		if err := ts.WriteFile(ctx, home+"/"+relPath, 0o600, strings.NewReader(rendered)); err != nil {
			return nil, errStatus(http.StatusConflict, fmt.Sprintf("write preset file %s: %v", relPath, err))
		}
	}
	return vars, nil
}

// StartCLILogin implements gen.StrictServerInterface.
// Runs the CLI's login command inside a throwaway $HOME on one of the user's
// sandboxes, captures any browser URL / terminal prompt, and waits for either
// automatic completion (device-code CLIs) or user input (code or localhost
// callback URL replay).
func (a *API) StartCLILogin(ctx context.Context, req gen.StartCLILoginRequestObject) (gen.StartCLILoginResponseObject, error) {
	u := me(ctx)
	tool, role, err := a.authorizeCLILoginTool(ctx, u, req.ToolId)
	if err != nil {
		return nil, err
	}
	cl := tool.Config.Auth.CLILogin

	var wantAgent *string
	if req.Body != nil {
		wantAgent = req.Body.AgentId
	}
	agentID, err := a.signInSandbox(ctx, u.ID, wantAgent)
	if err != nil {
		return nil, err
	}
	ts, err := a.Wake(ctx, agentID, func(string) {})
	if err != nil {
		return nil, err
	}
	agentName := agentID
	if ag, err := a.Store.GetAgent(ctx, agentID); err == nil && ag.Name != "" {
		agentName = ag.Name
	}

	flowID := id.New("cliflow")
	home := cliLoginHomes + "/" + flowID
	flow := newSignInFlow(flowID, cliFlowKey(u.ID, tool.Row.ID), ts, home)
	flow.callbackMode = cl.CallbackMode
	toolID, credPaths := tool.Row.ID, effectiveCLILoginCredPaths(cl)
	flow.finish = func(ctx context.Context, f *signInFlow) (string, error) {
		return a.captureCLILoginFilesFromHome(ctx, f.ts, f.home, u.ID, role, toolID, credPaths)
	}
	flow.exitMessage = func(code int, err error) string {
		if err != nil {
			return err.Error()
		}
		return cliLoginExitMessage(code, cl.Command, agentName)
	}

	// Seed any preset config files into the throwaway home first (e.g. gcx keychain: off).
	vars, err := prepareCLILoginHome(ctx, ts, home, u, tool)
	if err != nil {
		flow.close()
		return nil, err
	}

	urlRe := defaultLoginURLRe
	if cl.URLPattern != "" {
		if compiled, rerr := regexp.Compile(cl.URLPattern); rerr == nil {
			urlRe = compiled
		}
	}
	flow.matchURL = cliLoginURLMatcher(urlRe)

	env := map[string]string{
		"BROWSER":  "echo",
		"NO_COLOR": "1",
		"TERM":     "dumb",
	}
	for k, v := range tool.Config.Env {
		env[k] = clis.RenderSimpleTemplate(v, vars)
	}
	for k, v := range cl.Env {
		env[k] = v
	}

	// The flow finishes by itself once the command exits (device-code and
	// auto-completing CLIs), or after the user's input.
	command := cl.Command
	terminal := command == clis.TWGSetupCommand
	if terminal {
		// The preset enables agent defaults for everyday commands. Interactive
		// setup needs those defaults unset and must not echo prompt responses.
		command = "stty -echo && unset TWG_AGENT_DEFAULTS && exec " + command
	}
	if err := flow.start(ctx, []string{"/bin/sh", "-c", command}, env, terminal); err != nil {
		return nil, errStatus(http.StatusConflict, fmt.Sprintf("could not start CLI login: %v", err))
	}
	a.signIns.keep(flow)

	// Wait briefly for either a browser URL, completion, or initial output.
	waitCtx, cancel := context.WithTimeout(ctx, cliLoginStartTimeout)
	defer cancel()
	select {
	case <-flow.promptReady:
	case <-flow.urlFound:
		// Give a brief 250ms grace for companion device code / prompt lines.
		select {
		case <-flow.done:
		case <-time.After(250 * time.Millisecond):
		}
	case <-flow.done:
		snap := cliLoginSnapshot(flow)
		a.signIns.cancel(flow.key, flow.id)
		return gen.StartCLILogin200JSONResponse(snap), nil
	case <-waitCtx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			a.signIns.cancel(flow.key, flow.id)
			return nil, ctx.Err()
		}
		// Keep flow alive — some CLIs print a prompt without a URL or take longer.
	}

	return gen.StartCLILogin200JSONResponse(cliLoginSnapshot(flow)), nil
}

// PollCLILogin implements gen.StrictServerInterface.
func (a *API) PollCLILogin(ctx context.Context, req gen.PollCLILoginRequestObject) (gen.PollCLILoginResponseObject, error) {
	key := cliFlowKey(me(ctx).ID, req.ToolId)
	flow := a.signIns.get(key, req.FlowId)
	if flow == nil {
		return nil, errStatus(http.StatusNotFound, clis.ErrFlowNotFound.Error())
	}
	snap := cliLoginSnapshot(flow)
	if snap.Status != gen.CLILoginFlowStatusWaiting {
		a.signIns.cancel(key, req.FlowId)
	}
	return gen.PollCLILogin200JSONResponse(snap), nil
}

// SubmitCLILogin implements gen.StrictServerInterface.
// Supports two input kinds automatically:
//   - A localhost redirect URL (http://localhost:<port>/... or http://127.0.0.1:<port>/...):
//     replays the HTTP GET inside the throwaway sandbox so the CLI's local OAuth listener finishes.
//   - Any other text (authorization code / prompt response): writes it to the CLI's stdin.
func (a *API) SubmitCLILogin(ctx context.Context, req gen.SubmitCLILoginRequestObject) (gen.SubmitCLILoginResponseObject, error) {
	if req.Body == nil || strings.TrimSpace(req.Body.FlowId) == "" {
		return nil, badRequest("flowId is required")
	}
	input := strings.TrimSpace(req.Body.Input)
	if input == "" {
		return nil, badRequest("input is required")
	}
	key := cliFlowKey(me(ctx).ID, req.ToolId)
	flow := a.signIns.get(key, req.Body.FlowId)
	if flow == nil {
		return nil, errStatus(http.StatusNotFound, clis.ErrFlowNotFound.Error())
	}

	if isLocalhostCallbackURL(input) && flow.callbackMode != clis.CLILoginCallbackStdin {
		if err := replayLocalhostCallback(ctx, flow.ts, input); err != nil {
			return nil, badRequest(fmt.Sprintf("could not deliver localhost callback inside sandbox: %v", err))
		}
	} else {
		if err := flow.write(input); err != nil {
			return nil, errStatus(http.StatusConflict, fmt.Sprintf("could not write to CLI login process: %v", err))
		}
	}

	timeout := cliLoginSubmitTimeout
	if flow.promptReady != nil {
		// Terminal setup can ask several questions. Let the browser resume
		// polling promptly after forwarding each answer.
		timeout = time.Second
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case <-flow.done:
		snap := cliLoginSnapshot(flow)
		a.signIns.cancel(key, flow.id)
		return gen.SubmitCLILogin200JSONResponse(snap), nil
	case <-waitCtx.Done():
		return gen.SubmitCLILogin200JSONResponse(cliLoginSnapshot(flow)), nil
	}
}

// CancelCLILogin implements gen.StrictServerInterface.
func (a *API) CancelCLILogin(ctx context.Context, req gen.CancelCLILoginRequestObject) (gen.CancelCLILoginResponseObject, error) {
	flowID := ""
	if req.Body != nil {
		flowID = req.Body.FlowId
	}
	a.signIns.cancel(cliFlowKey(me(ctx).ID, req.ToolId), flowID)
	return gen.CancelCLILogin204Response{}, nil
}

func (a *API) captureCLILoginFilesFromHome(ctx context.Context, ts *tunnel.Session, home, userID, role, toolID string, credPaths []string) (string, error) {
	captured := make(map[string][]byte, len(credPaths))
	for _, rel := range credPaths {
		var buf bytes.Buffer
		if err := ts.ReadFile(ctx, home+"/"+rel, nil, &limitedWriter{w: &buf, n: clis.MaxCapturedFileBytes}); err != nil {
			continue
		}
		if buf.Len() > 0 {
			captured[rel] = buf.Bytes()
		}
	}
	if len(captured) == 0 {
		return "", errors.New("CLI login finished without writing any of the configured credential files")
	}
	st, err := a.CLIs.SaveCLILoginFiles(ctx, userID, role, toolID, captured, "")
	if err != nil {
		return "", err
	}
	return st.Label, nil
}

// cliLoginExitMessage explains a login command that exited with code. 127 is
// the shell's "command not found": org tools are installed by the sandbox's
// tools layer, which a sandbox started before the tool was added lacks.
func cliLoginExitMessage(code int, command, agentName string) string {
	if code == 127 {
		bin := command
		if f := strings.Fields(command); len(f) > 0 {
			bin = f[0]
		}
		return fmt.Sprintf("%s is not installed in the sandbox of agent %q yet: tools are installed when a sandbox starts. Restart that agent, then start sign-in again.", bin, agentName)
	}
	return fmt.Sprintf("CLI login exited with code %d", code)
}

func isLocalhostCallbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "localhost" && host != "127.0.0.1" {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port >= 1 && port <= 65535
}

func replayLocalhostCallback(ctx context.Context, ts *tunnel.Session, callbackURL string) error {
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Pass callbackURL strictly as positional argument $1 (no shell interpolation).
	cmd := []string{
		"/bin/sh", "-c",
		`if command -v curl >/dev/null 2>&1; then curl -fsS --max-time 10 "$1" >/dev/null; elif command -v wget >/dev/null 2>&1; then wget -q -T 10 -O /dev/null "$1"; else python3 -c 'import sys,urllib.request; urllib.request.urlopen(sys.argv[1], timeout=10).read()' "$1"; fi`,
		"cli-callback", callbackURL,
	}
	proc, err := ts.StartHarness(rctx, cmd, nil, nil)
	if err != nil {
		return err
	}
	defer proc.Close()
	<-proc.Done()
	code, err := proc.ExitCode()
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("callback listener returned exit code %d", code)
	}
	return nil
}
