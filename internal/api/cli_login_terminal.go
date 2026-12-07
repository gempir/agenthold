package api

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/go-chi/chi/v5"

	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/tunnel"
)

type cliLoginTermMsg struct {
	Type    string `json:"type"`
	Message string `json:"message,omitempty"`
	Code    int    `json:"code,omitempty"`
	Cols    uint16 `json:"cols,omitempty"`
	Rows    uint16 `json:"rows,omitempty"`
	URL     string `json:"url,omitempty"`
	Label   string `json:"label,omitempty"`
	Needed  bool   `json:"needed,omitempty"`
	OK      bool   `json:"ok,omitempty"`
}

var (
	ansiEscapeRe        = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
	localhostRedirectRe = regexp.MustCompile(`(?i)(?:http://(?:localhost|127\.0\.0\.1):\d+|redirect_uri=http%3a%2f%2f(?:localhost|127\.0\.0\.1)(?:%3a\d+)?)`)
)

func stripANSI(s string) string {
	return ansiEscapeRe.ReplaceAllString(s, "")
}

func effectiveCLILoginCredPaths(cl *clis.CLILoginConfig) []string {
	paths := append([]string{}, cl.CredentialPaths...)
	if isTWGCommand(cl.Command) {
		for _, extra := range []string{".config/twg/auth.conf", ".config/twg/consent.json", ".config/twg/auth-profiles.json"} {
			if !slices.Contains(paths, extra) {
				paths = append(paths, extra)
			}
		}
	}
	return paths
}

func isTWGCommand(command string) bool {
	fields := strings.Fields(strings.TrimSpace(command))
	if len(fields) == 0 {
		return false
	}
	return path.Base(fields[0]) == "twg"
}

func cliLoginTerminalURLMatcher(customRe *regexp.Regexp) func(string) (string, bool) {
	defaultMatch := cliLoginURLMatcher(defaultLoginURLRe)
	if customRe == nil {
		return defaultMatch
	}
	customMatch := cliLoginURLMatcher(customRe)
	return func(line string) (string, bool) {
		if u, ok := customMatch(line); ok {
			return u, true
		}
		// Surface secondary setup URLs (such as TWG's Bitbucket token page)
		// printed with an explicit "Visit: https://..." prompt.
		if idx := strings.Index(strings.ToLower(line), "visit:"); idx >= 0 {
			return defaultMatch(line[idx+len("visit:"):])
		}
		return "", false
	}
}

type safeWS struct {
	mu sync.Mutex
	ws *websocket.Conn
}

func (s *safeWS) writeBinary(ctx context.Context, p []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ws.Write(ctx, websocket.MessageBinary, p)
}

func (s *safeWS) writeJSON(ctx context.Context, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return wsjson.Write(ctx, s.ws, v)
}

// cliLoginTerminalWriter forwards raw PTY bytes to the browser WebSocket while
// scanning ANSI-stripped output lines for sign-in URLs and localhost redirects.
type cliLoginTerminalWriter struct {
	ctx           context.Context
	ws            *safeWS
	matchURL      func(string) (string, bool)
	checkCallback bool

	buf          bytes.Buffer
	lastURL      string
	sentCallback bool
}

func (w *cliLoginTerminalWriter) Write(p []byte) (int, error) {
	if err := w.ws.writeBinary(w.ctx, p); err != nil {
		return 0, err
	}
	w.scan(p)
	return len(p), nil
}

func (w *cliLoginTerminalWriter) scan(p []byte) {
	const maxLineBuf = 8 * 1024
	for _, b := range p {
		if b == '\n' || b == '\r' {
			if w.buf.Len() > 0 {
				w.inspectLine(w.buf.String())
				w.buf.Reset()
			}
			continue
		}
		if w.buf.Len() < maxLineBuf {
			_ = w.buf.WriteByte(b)
		}
	}
}

func (w *cliLoginTerminalWriter) inspectLine(raw string) {
	clean := stripANSI(raw)
	if w.matchURL != nil {
		if u, ok := w.matchURL(clean); ok && u != w.lastURL {
			w.lastURL = u
			_ = w.ws.writeJSON(w.ctx, cliLoginTermMsg{Type: "url", URL: u})
		}
	}
	if w.checkCallback && !w.sentCallback && localhostRedirectRe.MatchString(clean) {
		w.sentCallback = true
		_ = w.ws.writeJSON(w.ctx, cliLoginTermMsg{Type: "needs_callback", Needed: true})
	}
}

// cliLoginTerminal bridges a browser WebSocket to a PTY running a CLI tool's
// login command inside a throwaway $HOME on one of the user's sandboxes.
func (a *API) cliLoginTerminal(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeError(w, r, errUnauthorized)
		return
	}
	toolID := chi.URLParam(r, "toolId")
	tool, role, err := a.authorizeCLILoginTool(r.Context(), u, toolID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	cl := tool.Config.Auth.CLILogin

	// Accept verifies that Origin matches Host, protecting the
	// cookie-authenticated socket against cross-site use.
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()

	ctx, cancel := context.WithTimeout(r.Context(), signInTTL)
	defer cancel()
	defer a.guardSocket(ctx, u.ID, ws)()

	sw := &safeWS{ws: ws}
	status := func(m string) { _ = sw.writeJSON(ctx, cliLoginTermMsg{Type: "status", Message: m}) }
	fail := func(err error) {
		_, msg := toHTTP(err)
		_ = sw.writeJSON(ctx, cliLoginTermMsg{Type: "error", Message: msg})
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}

	var wantAgent *string
	if ag := strings.TrimSpace(r.URL.Query().Get("agentId")); ag != "" {
		wantAgent = &ag
	}
	agentID, err := a.signInSandbox(ctx, u.ID, wantAgent)
	if err != nil {
		fail(err)
		return
	}
	s, err := a.Wake(ctx, agentID, status)
	if err != nil {
		fail(err)
		return
	}
	agentName := agentID
	if ag, err := a.Store.GetAgent(ctx, agentID); err == nil && ag.Name != "" {
		agentName = ag.Name
	}

	if a.Idle != nil {
		a.Idle.Tracker.TerminalOpened(agentID)
		defer a.Idle.Tracker.TerminalClosed(agentID)
	}

	status("Starting sign-in…")
	home := cliLoginHomes + "/" + id.New("cliflow")
	vars, err := prepareCLILoginHome(ctx, s, home, u, tool)
	if err != nil {
		fail(err)
		return
	}
	var cleanOnce sync.Once
	cleanHome := func() {
		cleanOnce.Do(func() {
			rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer rcancel()
			_ = s.Remove(rctx, home, true)
		})
	}
	defer cleanHome()

	env := map[string]string{
		"BROWSER":   "echo",
		"TERM":      "xterm-256color",
		"COLORTERM": "truecolor",
	}
	for k, v := range tool.Config.Env {
		env[k] = clis.RenderSimpleTemplate(v, vars)
	}
	for k, v := range cl.Env {
		env[k] = v
	}

	command := cl.Command
	if isTWGCommand(command) {
		// Unset agent defaults (which disable interactive auth) and TWG's plain
		// TUI fallback (which breaks the Bitbucket clipboard prompt on a PTY).
		delete(env, "TWG_AGENT_DEFAULTS")
		delete(env, "TWG_PLAIN_TUI")
		command = "unset TWG_AGENT_DEFAULTS TWG_PLAIN_TUI && exec " + command
	}

	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	cmd := append(append(append([]string{}, throwawayHomeCmd...), home), "/bin/sh", "-c", command)
	term, err := s.PTY(ctx, tunnel.Open{
		Cmd:  cmd,
		Env:  env,
		Cols: uint16(cols),
		Rows: uint16(rows),
	})
	if err != nil {
		fail(errStatus(http.StatusConflict, fmt.Sprintf("could not start CLI login: %v", err)))
		return
	}
	defer term.Close()

	var customRe *regexp.Regexp
	if cl.URLPattern != "" {
		if compiled, rerr := regexp.Compile(cl.URLPattern); rerr == nil {
			customRe = compiled
		}
	}
	checkCallback := cl.CallbackMode != clis.CLILoginCallbackPoll && cl.CallbackMode != clis.CLILoginCallbackStdin
	writer := &cliLoginTerminalWriter{
		ctx:           ctx,
		ws:            sw,
		matchURL:      cliLoginTerminalURLMatcher(customRe),
		checkCallback: checkCallback,
	}

	// Sandbox -> browser.
	done := make(chan struct{})
	go func() {
		defer close(done)
		code, readErr := term.ReadOutput(writer)
		switch {
		case readErr == nil && code == 0 && ctx.Err() == nil:
			status("Saving credentials…")
			fctx, fcancel := context.WithTimeout(context.WithoutCancel(ctx), signInFinishTimeout)
			label, capErr := a.captureCLILoginFilesFromHome(fctx, s, home, u.ID, role, tool.Row.ID, effectiveCLILoginCredPaths(cl))
			fcancel()
			cleanHome()
			if capErr != nil {
				_ = sw.writeJSON(ctx, cliLoginTermMsg{Type: "error", Message: capErr.Error()})
			} else {
				msg := "Signed in."
				if label != "" {
					if strings.HasPrefix(strings.ToLower(label), "signed in") {
						msg = label + "."
					} else {
						msg = "Connected " + label + "."
					}
				}
				_ = sw.writeJSON(ctx, cliLoginTermMsg{Type: "completed", Label: label, Message: msg})
			}
		case readErr != nil && ctx.Err() == nil:
			_ = sw.writeJSON(ctx, cliLoginTermMsg{Type: "error", Message: "the sign-in terminal connection was lost"})
		case ctx.Err() == nil:
			_ = sw.writeJSON(ctx, cliLoginTermMsg{
				Type:    "exit",
				Code:    code,
				Message: cliLoginExitMessage(code, cl.Command, agentName),
			})
		}
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}()

	// Browser -> sandbox.
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			break
		}
		if typ == websocket.MessageBinary {
			if _, err := term.Write(data); err != nil {
				break
			}
			continue
		}
		var m cliLoginTermMsg
		if err := jsonUnmarshal(data, &m); err != nil {
			continue
		}
		switch m.Type {
		case "resize":
			if m.Cols > 0 && m.Rows > 0 {
				_ = term.Resize(m.Cols, m.Rows)
			}
		case "callback":
			cbURL := strings.TrimSpace(m.URL)
			if !checkCallback {
				_ = sw.writeJSON(ctx, cliLoginTermMsg{
					Type:    "callback_result",
					OK:      false,
					Message: "this CLI does not accept localhost callbacks",
				})
				continue
			}
			if !isLocalhostCallbackURL(cbURL) {
				_ = sw.writeJSON(ctx, cliLoginTermMsg{
					Type:    "callback_result",
					OK:      false,
					Message: "paste the full http://localhost:<port>/... URL from your browser",
				})
				continue
			}
			if err := replayLocalhostCallback(ctx, s, cbURL); err != nil {
				_ = sw.writeJSON(ctx, cliLoginTermMsg{
					Type:    "callback_result",
					OK:      false,
					Message: fmt.Sprintf("could not deliver localhost callback: %v", err),
				})
				continue
			}
			_ = sw.writeJSON(ctx, cliLoginTermMsg{
				Type:    "callback_result",
				OK:      true,
				Message: "Callback delivered to the sign-in process.",
			})
		}
	}
	_ = term.Close()
	<-done
}
