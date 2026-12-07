package api

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/tunnel"
)

// Interactive sign-ins run a login command in one of the user's sandboxes:
// a CLI tool's login (/me/clis/{id}/cli-login) or Antigravity's Google
// sign-in (/agents/{id}/harness/auth, /me/provider-logins/{p}/sign-in). The
// command prints a browser URL and, for most, reads a code from stdin; the
// server hands the URL to the browser and the pasted input to the command,
// and persists the result once the command exits successfully. signInFlow
// is one such run, signInManager the flows waiting for the user.

const (
	// signInTTL is how long a flow waits for the user.
	signInTTL = 10 * time.Minute
	// signInMaxOutput caps the command output a flow keeps.
	signInMaxOutput = 16 * 1024
	// signInFinishTimeout bounds persisting a finished sign-in.
	signInFinishTimeout = 30 * time.Second

	// Throwaway homes, relative to the home of the sandbox that runs the
	// sign-in: the command keeps its sign-in there, not in the agent's own
	// home, and the home is removed when the flow ends.
	cliLoginHomes = ".cache/agenthold-cli-sign-in"
	signInHomes   = ".cache/agenthold-sign-in"
)

// throwawayHomeCmd runs the rest of its arguments with $HOME (and the XDG
// config and data dirs) set to the home-relative directory $1.
var throwawayHomeCmd = []string{
	"/bin/sh", "-c",
	`HOME="$HOME/$1" && XDG_CONFIG_HOME="$HOME/.config" && XDG_DATA_HOME="$HOME/.local/share" && export HOME XDG_CONFIG_HOME XDG_DATA_HOME && mkdir -p "$HOME" && shift && exec "$@"`,
	"sign-in",
}

// signInFlow is a login command running in a sandbox.
type signInFlow struct {
	id string
	// key identifies what the flow signs in (a user's CLI tool, an agent, a
	// user's account login); at most one flow per key is active.
	key string
	ts  *tunnel.Session
	// home is the throwaway home the command runs in, relative to the
	// sandbox's home, removed when the flow ends; "" runs it in the
	// sandbox's own home.
	home string
	// matchURL finds the browser sign-in URL in a line of output.
	matchURL func(line string) (string, bool)
	// finish persists the sign-in once the command exited successfully; its
	// result is what the handler shows (a label or a message).
	finish func(ctx context.Context, f *signInFlow) (string, error)
	// exitMessage explains an unsuccessful exit.
	exitMessage func(code int, err error) string
	// callbackMode is a CLI login's clis.CLILoginCallback* mode.
	callbackMode string

	proc        *tunnel.Process
	cancel      context.CancelFunc
	timer       *time.Timer
	urlFound    chan struct{}
	promptReady chan struct{}
	done        chan struct{} // closed once the command exited and finish ran
	closeOnce   sync.Once

	mu       sync.Mutex
	authURL  string
	output   strings.Builder
	prompt   string
	lastLine string
	closed   bool
	result   signInResult
}

// signInResult is how a flow ended.
type signInResult struct {
	completed bool
	value     string // finish's result
	failed    string // why it failed
	err       error  // finish's error, if that is why
}

func newSignInFlow(flowID, key string, ts *tunnel.Session, home string) *signInFlow {
	return &signInFlow{
		id: flowID, key: key, ts: ts, home: home,
		urlFound: make(chan struct{}, 1),
		done:     make(chan struct{}),
	}
}

// start runs cmd (in the throwaway home, if the flow has one) and watches
// it. The command outlives ctx, the request starting it; finish runs with
// ctx's values.
func (f *signInFlow) start(ctx context.Context, cmd []string, env map[string]string, terminal bool) error {
	if f.home != "" {
		cmd = append(append(append([]string{}, throwawayHomeCmd...), f.home), cmd...)
	}
	// A detached context: the sign-in outlives this request (also across
	// remote edge nodes, where streams end with their opener's context).
	procCtx, procCancel := context.WithTimeout(context.Background(), signInTTL+time.Minute)
	f.cancel = procCancel
	var proc *tunnel.Process
	var err error
	if terminal {
		f.promptReady = make(chan struct{}, 1)
		proc, err = f.ts.StartTerminalProcess(procCtx, cmd, env)
	} else {
		proc, err = f.ts.StartHarness(procCtx, cmd, env, f.noteLine)
	}
	if err != nil {
		f.close()
		return err
	}
	f.proc = proc
	// Drain stdout so the command never blocks on the pipe.
	go func() {
		sc := bufio.NewScanner(proc.Stdout)
		sc.Buffer(make([]byte, 4096), 256*1024)
		if terminal {
			sc.Split(f.scanTerminalLine)
		}
		for sc.Scan() {
			f.noteLine(sc.Text())
		}
		if sc.Err() != nil {
			_, _ = io.Copy(io.Discard, proc.Stdout)
		}
		f.watch(context.WithoutCancel(ctx))
	}()
	return nil
}

func (f *signInFlow) watch(ctx context.Context) {
	defer close(f.done)
	<-f.proc.Done()
	code, procErr := f.proc.ExitCode()
	if procErr != nil || code != 0 {
		msg := f.exitMessage(code, procErr)
		f.mu.Lock()
		if !f.result.completed && f.result.failed == "" {
			f.result.failed = msg
		}
		f.mu.Unlock()
		return
	}
	f.mu.Lock()
	closed := f.closed
	f.mu.Unlock()
	if closed {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, signInFinishTimeout)
	defer cancel()
	v, err := f.finish(ctx, f)
	f.mu.Lock()
	if err != nil {
		f.result.failed, f.result.err = err.Error(), err
	} else {
		f.result.completed, f.result.value = true, v
	}
	f.mu.Unlock()
}

// Terminal prompts can wait for input without printing a newline. Keep the
// current partial line visible while matching URLs only on complete lines.
func (f *signInFlow) scanTerminalLine(data []byte, atEOF bool) (int, []byte, error) {
	advance, line, err := bufio.ScanLines(data, atEOF)
	f.mu.Lock()
	f.prompt = ""
	if advance == 0 && !atEOF {
		remaining := max(0, signInMaxOutput-f.output.Len())
		f.prompt = string(data[:min(len(data), remaining)])
		if strings.TrimSpace(f.prompt) != "" {
			select {
			case f.promptReady <- struct{}{}:
			default:
			}
		}
	}
	f.mu.Unlock()
	return advance, line, err
}

func (f *signInFlow) noteLine(line string) {
	found := false
	f.mu.Lock()
	if f.output.Len() < signInMaxOutput {
		f.output.WriteString(line)
		f.output.WriteByte('\n')
	}
	if t := strings.TrimSpace(line); t != "" {
		f.lastLine = t
	}
	if f.authURL == "" && f.matchURL != nil {
		if u, ok := f.matchURL(line); ok {
			f.authURL, found = u, true
		}
	}
	f.mu.Unlock()
	if found {
		select {
		case f.urlFound <- struct{}{}:
		default:
		}
	}
}

// signInState is a snapshot of a flow.
type signInState struct {
	url      string
	output   string // the command's output so far, capped
	lastLine string // its last non-empty line
	signInResult
}

func (f *signInFlow) state() signInState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return signInState{
		url:          f.authURL,
		output:       strings.TrimSpace(f.output.String() + f.prompt),
		lastLine:     f.lastLine,
		signInResult: f.result,
	}
}

// write hands the user's input to the command's stdin.
func (f *signInFlow) write(input string) error {
	_, err := f.proc.Write([]byte(input + "\n"))
	return err
}

// close stops the command and removes the throwaway home.
func (f *signInFlow) close() {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
		if f.timer != nil {
			f.timer.Stop()
		}
		if f.proc != nil {
			_ = f.proc.Close()
		}
		if f.cancel != nil {
			f.cancel()
		}
		if f.home != "" {
			rctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = f.ts.Remove(rctx, f.home, true)
		}
	})
}

// signInManager holds the flows waiting for the user, by key.
type signInManager struct {
	mu    sync.Mutex
	flows map[string]*signInFlow
}

func newSignInManager() *signInManager {
	return &signInManager{flows: map[string]*signInFlow{}}
}

// keep (re)registers a flow waiting for the user and arms its expiry; a
// flow it replaces ends.
func (m *signInManager) keep(f *signInFlow) {
	f.timer = time.AfterFunc(signInTTL, func() { m.cancel(f.key, f.id) })
	m.mu.Lock()
	prev := m.flows[f.key]
	m.flows[f.key] = f
	m.mu.Unlock()
	if prev != nil && prev != f {
		prev.close()
	}
}

// get returns the flow under key, if its id is flowID (or flowID is empty).
func (m *signInManager) get(key, flowID string) *signInFlow {
	m.mu.Lock()
	defer m.mu.Unlock()
	f := m.flows[key]
	if f == nil || (flowID != "" && f.id != flowID) {
		return nil
	}
	return f
}

// take unregisters and returns the flow get would, disarming its expiry.
func (m *signInManager) take(key, flowID string) *signInFlow {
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

// cancel ends the flow take would return.
func (m *signInManager) cancel(key, flowID string) {
	if f := m.take(key, flowID); f != nil {
		f.close()
	}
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
