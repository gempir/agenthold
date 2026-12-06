package api

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/tunnel"
)

const (
	cliLoginStartTimeout  = 15 * time.Second
	cliLoginSubmitTimeout = 30 * time.Second
	cliLoginTTL           = 10 * time.Minute
	cliLoginHomes         = ".cache/agenthold-cli-sign-in"
	cliLoginMaxOutput     = 16 * 1024
)

var defaultLoginURLRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

type activeCLILogin struct {
	id           string
	key          string
	userID       string
	userRole     string
	toolID       string
	home         string
	callbackMode string
	ts           *tunnel.Session
	proc         *tunnel.Process
	cancel       context.CancelFunc
	timer        *time.Timer
	credPaths    []string

	mu        sync.Mutex
	authURL   string
	output    strings.Builder
	completed bool
	failed    string
	label     string
	closeOnce sync.Once
	doneCh    chan struct{}
}

func (f *activeCLILogin) noteLine(line string, urlRe *regexp.Regexp) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.output.Len() < cliLoginMaxOutput {
		f.output.WriteString(line)
		f.output.WriteByte('\n')
	}
	if f.authURL == "" && urlRe != nil {
		if m := urlRe.FindString(line); m != "" {
			cleaned := strings.TrimRight(m, ".,;)]}")
			if u, err := url.Parse(cleaned); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
				// Skip localhost listener URLs when looking for the browser sign-in URL.
				host := strings.ToLower(u.Hostname())
				if host != "localhost" && host != "127.0.0.1" && host != "::1" {
					f.authURL = cleaned
					return true
				}
			}
		}
	}
	return false
}

func (f *activeCLILogin) snapshot() gen.CLILoginFlow {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := gen.CLILoginFlow{
		FlowId:       f.id,
		Status:       gen.CLILoginFlowStatusWaiting,
		CallbackMode: ptrStr(f.callbackMode),
	}
	if f.authURL != "" {
		out.AuthorizationUrl = ptrStr(f.authURL)
	}
	if s := strings.TrimSpace(f.output.String()); s != "" {
		out.Output = &s
	}
	if f.completed {
		out.Status = gen.CLILoginFlowStatusCompleted
		if f.label != "" {
			out.Label = ptrStr(f.label)
			msg := "Connected " + f.label + "."
			out.Message = &msg
		}
	} else if f.failed != "" {
		out.Status = gen.CLILoginFlowStatusFailed
		out.Message = ptrStr(f.failed)
	}
	return out
}

func (f *activeCLILogin) close() {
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
		if f.ts != nil && f.home != "" {
			rctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = f.ts.Remove(rctx, f.home, true)
		}
	})
}

type cliLoginManager struct {
	mu    sync.Mutex
	flows map[string]*activeCLILogin
}

func newCLILoginManager() *cliLoginManager {
	return &cliLoginManager{flows: map[string]*activeCLILogin{}}
}

func cliFlowKey(userID, toolID string) string { return "cli:" + userID + "/" + toolID }

func (m *cliLoginManager) put(f *activeCLILogin) {
	m.mu.Lock()
	prev := m.flows[f.key]
	m.flows[f.key] = f
	m.mu.Unlock()
	if prev != nil && prev != f {
		prev.close()
	}
}

func (m *cliLoginManager) get(key, flowID string) *activeCLILogin {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.flows[key]
	if f == nil || (flowID != "" && f.id != flowID) {
		return nil
	}
	return f
}

func (m *cliLoginManager) take(key, flowID string) *activeCLILogin {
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

func (m *cliLoginManager) cancel(key, flowID string) {
	if f := m.take(key, flowID); f != nil {
		f.close()
	}
}

func ptrStr(s string) *string { return &s }

// StartCLILogin implements gen.StrictServerInterface.
// Runs the CLI's login command inside a throwaway $HOME on one of the user's
// sandboxes, captures any browser URL / terminal prompt, and waits for either
// automatic completion (device-code CLIs) or user input (code or localhost
// callback URL replay).
func (a *API) StartCLILogin(ctx context.Context, req gen.StartCLILoginRequestObject) (gen.StartCLILoginResponseObject, error) {
	if auth.ViaToken(ctx) {
		return nil, errStatus(http.StatusForbidden, "interactive CLI sign-in requires a browser session")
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
	if tool.Row.OwnerID != "" {
		if tool.Row.OwnerID != u.ID {
			return nil, errNotFound
		}
	} else {
		if tool.Row.Enabled == 0 {
			return nil, errNotFound
		}
		if !clis.RoleAllowed(role, tool.AllowedRoles) {
			return nil, errStatus(http.StatusForbidden, clis.ErrNotAllowed.Error())
		}
	}
	tool.Config = tool.Config.ForMode(clis.AuthModeCLILogin)
	if tool.Config.Auth.Mode != clis.AuthModeCLILogin || tool.Config.Auth.CLILogin == nil {
		return nil, badRequest("this CLI tool does not use interactive CLI login")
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
	flow := &activeCLILogin{
		id:           flowID,
		key:          cliFlowKey(u.ID, tool.Row.ID),
		userID:       u.ID,
		userRole:     role,
		toolID:       tool.Row.ID,
		home:         home,
		callbackMode: cl.CallbackMode,
		ts:           ts,
		credPaths:    cl.CredentialPaths,
		doneCh:       make(chan struct{}),
	}

	// Seed any preset config files into the throwaway home first (e.g. gcx keychain: off).
	if err := ts.Mkdir(ctx, home, true); err != nil {
		flow.close()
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
			flow.close()
			return nil, errStatus(http.StatusConflict, fmt.Sprintf("write preset file %s: %v", relPath, err))
		}
	}

	urlRe := defaultLoginURLRe
	if cl.URLPattern != "" {
		if compiled, rerr := regexp.Compile(cl.URLPattern); rerr == nil {
			urlRe = compiled
		}
	}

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

	procCtx, procCancel := context.WithTimeout(context.Background(), cliLoginTTL+time.Minute)
	flow.cancel = procCancel

	urlFound := make(chan struct{}, 1)
	inspect := func(line string) {
		if flow.noteLine(line, urlRe) {
			select {
			case urlFound <- struct{}{}:
			default:
			}
		}
	}

	cmd := []string{
		"/bin/sh", "-c",
		`HOME="$HOME/$1" && XDG_CONFIG_HOME="$HOME/.config" && XDG_DATA_HOME="$HOME/.local/share" && export HOME XDG_CONFIG_HOME XDG_DATA_HOME && mkdir -p "$HOME" && exec /bin/sh -c "$2"`,
		"cli-login", home, cl.Command,
	}
	proc, err := ts.StartHarness(procCtx, cmd, env, inspect)
	if err != nil {
		flow.close()
		return nil, errStatus(http.StatusConflict, fmt.Sprintf("could not start CLI login: %v", err))
	}
	flow.proc = proc

	go func() {
		sc := bufio.NewScanner(proc.Stdout)
		sc.Buffer(make([]byte, 4096), 256*1024)
		for sc.Scan() {
			inspect(sc.Text())
		}
	}()

	// Watch for process completion in background (handles device-code and auto-completing CLIs).
	go func() {
		defer close(flow.doneCh)
		<-proc.Done()
		code, procErr := proc.ExitCode()
		if procErr != nil || code != 0 {
			msg := cliLoginExitMessage(code, cl.Command, agentName)
			if procErr != nil {
				msg = procErr.Error()
			}
			flow.mu.Lock()
			if !flow.completed && flow.failed == "" {
				flow.failed = msg
			}
			flow.mu.Unlock()
			return
		}
		saveCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		label, err := a.captureCLILoginFiles(saveCtx, flow)
		flow.mu.Lock()
		if err != nil {
			flow.failed = err.Error()
		} else {
			flow.completed = true
			flow.label = label
		}
		flow.mu.Unlock()
	}()

	flow.timer = time.AfterFunc(cliLoginTTL, func() {
		a.cliLogins.cancel(flow.key, flow.id)
	})
	a.cliLogins.put(flow)

	// Wait briefly for either a browser URL, completion, or initial output.
	waitCtx, cancel := context.WithTimeout(ctx, cliLoginStartTimeout)
	defer cancel()
	select {
	case <-urlFound:
		// Give a brief 250ms grace for companion device code / prompt lines.
		select {
		case <-flow.doneCh:
		case <-time.After(250 * time.Millisecond):
		}
	case <-flow.doneCh:
		snap := flow.snapshot()
		a.cliLogins.cancel(flow.key, flow.id)
		return gen.StartCLILogin200JSONResponse(snap), nil
	case <-waitCtx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			a.cliLogins.cancel(flow.key, flow.id)
			return nil, ctx.Err()
		}
		// Keep flow alive — some CLIs print a prompt without a URL or take longer.
	}

	return gen.StartCLILogin200JSONResponse(flow.snapshot()), nil
}

// PollCLILogin implements gen.StrictServerInterface.
func (a *API) PollCLILogin(ctx context.Context, req gen.PollCLILoginRequestObject) (gen.PollCLILoginResponseObject, error) {
	key := cliFlowKey(me(ctx).ID, req.ToolId)
	flow := a.cliLogins.get(key, req.FlowId)
	if flow == nil {
		return nil, errStatus(http.StatusNotFound, clis.ErrFlowNotFound.Error())
	}
	snap := flow.snapshot()
	if snap.Status != gen.CLILoginFlowStatusWaiting {
		a.cliLogins.cancel(key, req.FlowId)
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
	flow := a.cliLogins.get(key, req.Body.FlowId)
	if flow == nil {
		return nil, errStatus(http.StatusNotFound, clis.ErrFlowNotFound.Error())
	}

	if isLocalhostCallbackURL(input) && flow.callbackMode != clis.CLILoginCallbackStdin {
		if err := replayLocalhostCallback(ctx, flow.ts, input); err != nil {
			return nil, badRequest(fmt.Sprintf("could not deliver localhost callback inside sandbox: %v", err))
		}
	} else {
		if _, err := flow.proc.Write([]byte(input + "\n")); err != nil {
			return nil, errStatus(http.StatusConflict, fmt.Sprintf("could not write to CLI login process: %v", err))
		}
	}

	waitCtx, cancel := context.WithTimeout(ctx, cliLoginSubmitTimeout)
	defer cancel()
	select {
	case <-flow.doneCh:
		snap := flow.snapshot()
		a.cliLogins.cancel(key, flow.id)
		return gen.SubmitCLILogin200JSONResponse(snap), nil
	case <-waitCtx.Done():
		return gen.SubmitCLILogin200JSONResponse(flow.snapshot()), nil
	}
}

// CancelCLILogin implements gen.StrictServerInterface.
func (a *API) CancelCLILogin(ctx context.Context, req gen.CancelCLILoginRequestObject) (gen.CancelCLILoginResponseObject, error) {
	flowID := ""
	if req.Body != nil {
		flowID = req.Body.FlowId
	}
	a.cliLogins.cancel(cliFlowKey(me(ctx).ID, req.ToolId), flowID)
	return gen.CancelCLILogin204Response{}, nil
}

func (a *API) captureCLILoginFiles(ctx context.Context, flow *activeCLILogin) (string, error) {
	captured := make(map[string][]byte, len(flow.credPaths))
	for _, rel := range flow.credPaths {
		var buf bytes.Buffer
		if err := flow.ts.ReadFile(ctx, flow.home+"/"+rel, nil, &limitedWriter{w: &buf, n: clis.MaxCapturedFileBytes}); err != nil {
			continue
		}
		if buf.Len() > 0 {
			captured[rel] = buf.Bytes()
		}
	}
	if len(captured) == 0 {
		return "", errors.New("CLI login finished without writing any of the configured credential files")
	}
	st, err := a.CLIs.SaveCLILoginFiles(ctx, flow.userID, flow.userRole, flow.toolID, captured, "")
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
