package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/tunnel"
)

// claudeProtoClient speaks Claude Code's native stream-json control protocol
// directly (`claude -p --input-format stream-json --output-format stream-json
// --verbose --include-partial-messages --dangerously-skip-permissions`),
// matching T3 Code's ClaudeAgentSdkQueryRunner without needing claude-agent-acp.
//
// Because each `claude -p` process serves one conversation thread,
// claudeProtoClient uses a short-lived control process only for initialize/model
// discovery (closed immediately afterward) and spawns per-session processes
// over the sandbox tunnel as needed (with `--resume <id>`, `--mcp-config <json>`,
// and the thread's `cwd`).
type claudeProtoClient struct {
	conn *harnessConn
	env  map[string]string
	// spawn opens a new Claude CLI process in dir with extraArgs appended to
	// the connection's command. Tests override it to inject in-memory pipes.
	spawn func(ctx context.Context, dir string, extraArgs []string) (io.ReadWriteCloser, error)

	mu       sync.Mutex
	initProc *claudeProc
	procs    map[string]*claudeProc // sessionID -> live Claude process
	cfg      map[string]*claudeSessionCfg
	catalog  []ConfigOption
	byModel  map[string][]ConfigOption
	commands []SlashCommand
	initResp acp.InitializeResponse
	done     chan struct{}
	once     sync.Once
}

type claudeSessionCfg struct {
	model  string
	effort string
	fast   bool
	cwd    string
	mcp    []acp.McpServer
}

type claudeProc struct {
	parent    *claudeProtoClient
	sessionID string // bound native Claude session id (set on init/system)
	stdioRPC[string, claudeControlResponse]

	mu     sync.Mutex
	turnCh chan claudeTurnOutcome
	// lastContext is the context size the latest model call saw (its input,
	// cached input and output tokens), reported at the end of the turn.
	lastContext int64
	// tasks are the background tasks (Monitors, background shells,
	// subagents) running in this process, by task id, with their start.
	// They outlive the turn that started them and end with the process.
	tasks map[string]time.Time
	// taskDescs are the tasks' descriptions (what Claude Code calls them),
	// by task id, when it gave one.
	taskDescs map[string]string
	// subagentMu serializes transcript routing against process shutdown.
	subagentMu    sync.Mutex
	subagents     map[string]*claudeSubagent // Agent tool use ID
	subagentTasks map[string]*claudeSubagent // Claude's background task ID
	// selfTurn is when Claude Code started a turn nobody prompted (it wakes
	// itself when a background task finishes); zero while none runs. Such a
	// turn is not a prompt, so the manager does not see it as running.
	selfTurn time.Time
	done     chan struct{}
	once     sync.Once
}

type claudeControlResponse struct {
	Subtype   string          `json:"subtype"` // "success" | "error"
	RequestID string          `json:"request_id"`
	Response  json.RawMessage `json:"response"`
	Error     string          `json:"error"`
}

type claudeTurnOutcome struct {
	stopReason acp.StopReason
	err        error
}

func newClaudeProtoClient(c *harnessConn, proc *tunnel.Process, env map[string]string) *claudeProtoClient {
	p := &claudeProtoClient{
		conn:  c,
		env:   env,
		procs: map[string]*claudeProc{},
		cfg:   map[string]*claudeSessionCfg{},
		done:  make(chan struct{}),
	}
	p.spawn = func(ctx context.Context, dir string, extraArgs []string) (io.ReadWriteCloser, error) {
		// The command of the connection, not of the adapter: a thread runs the
		// version the connection reports, and not a second copy of Claude Code
		// that a machine just woken has to read from its disk as well.
		argv := append(slices.Clone(c.command), extraArgs...)
		// The stream lives as long as the process, not as long as the request
		// (a setup step) that spawned it: on a remote node a stream closes with
		// the context it was opened with. ctx only bounds the opening.
		sctx, scancel := context.WithCancel(c.m.ctx)
		octx, ocancel := context.WithTimeout(ctx, c.m.openTimeoutDur())
		defer ocancel()
		detach := context.AfterFunc(octx, scancel)
		pr, err := c.ts.StartHarnessInDir(sctx, argv, dir, env, func(line string) {
			c.m.lg.Debug("harness stderr", "agent", c.agentID, "line", line)
			c.stderr(line)
		})
		detached := detach()
		if err == nil && !detached {
			_ = pr.Close() // opened just as the deadline or the cancel hit
			err = octx.Err()
		}
		if err != nil {
			scancel()
			return nil, err
		}
		return &procRWC{proc: pr, stop: scancel}, nil
	}
	if proc != nil {
		p.initProc = p.attachProc(&procRWC{proc: proc}, "")
	}
	return p
}

func (p *claudeProtoClient) attachProc(rw io.ReadWriteCloser, sessionID string) *claudeProc {
	cp := &claudeProc{
		parent:    p,
		sessionID: sessionID,
		done:      make(chan struct{}),
	}
	cp.rw = rw
	go cp.readLoop()
	return cp
}

func (p *claudeProtoClient) Done() <-chan struct{} { return p.done }

func (p *claudeProtoClient) Close() {
	p.once.Do(func() {
		close(p.done)
		p.mu.Lock()
		var all []*claudeProc
		if p.initProc != nil {
			all = append(all, p.initProc)
			p.initProc = nil
		}
		for sid, cp := range p.procs {
			all = append(all, cp)
			delete(p.procs, sid)
		}
		p.mu.Unlock()
		for _, cp := range all {
			cp.close()
		}
	})
}

func (p *claudeProtoClient) Initialize(ctx context.Context) (acp.InitializeResponse, []ConfigOption, map[string][]ConfigOption, error) {
	p.mu.Lock()
	cp := p.initProc
	p.mu.Unlock()
	if cp == nil {
		rw, err := p.spawn(ctx, "", nil)
		if err != nil {
			return acp.InitializeResponse{}, nil, nil, err
		}
		cp = p.attachProc(rw, "")
		p.mu.Lock()
		p.initProc = cp
		p.mu.Unlock()
	}

	raw, err := cp.controlRequest(ctx, map[string]any{"subtype": "initialize"})
	if err != nil {
		return acp.InitializeResponse{}, nil, nil, err
	}
	ver, cmds, opts, byModel := parseClaudeInit(raw)

	initResp := acp.InitializeResponse{
		AgentInfo: &acp.Implementation{Name: "claude-code", Version: ver},
		AgentCapabilities: acp.AgentCapabilities{
			LoadSession:     true,
			McpCapabilities: acp.McpCapabilities{Http: true},
			SessionCapabilities: acp.SessionCapabilities{
				Resume: &acp.SessionResumeCapabilities{},
				Close:  &acp.SessionCloseCapabilities{},
			},
		},
		AuthMethods: []acp.AuthMethod{
			{Terminal: &acp.AuthMethodTerminalInline{
				Id:          "claude-login",
				Name:        "Claude login",
				Description: ptr("Run `claude auth login` inside the sandbox"),
				Args:        []string{"auth", "login"},
			}},
		},
	}

	p.mu.Lock()
	p.catalog = opts
	p.byModel = byModel
	p.commands = cmds
	p.initResp = initResp
	if p.initProc == cp {
		p.initProc = nil
	}
	p.mu.Unlock()
	// Every session spawns its own `claude -p` process (with cwd, --mcp-config,
	// and --resume). Close the temporary initialize process immediately so it
	// does not sit idle in the VM consuming ~220 MiB for the connection's life.
	cp.close()
	if p.conn != nil {
		p.conn.releaseInitProc()
	}

	return initResp, opts, byModel, nil
}

func parseClaudeInit(raw json.RawMessage) (string, []SlashCommand, []ConfigOption, map[string][]ConfigOption) {
	var res struct {
		Version  string `json:"claude_code_version"`
		Commands []struct {
			Name         string `json:"name"`
			Description  string `json:"description"`
			ArgumentHint string `json:"argumentHint"`
		} `json:"commands"`
		Models []struct {
			Value                 string   `json:"value"`
			DisplayName           string   `json:"displayName"`
			Description           string   `json:"description"`
			SupportsEffort        bool     `json:"supportsEffort"`
			SupportedEffortLevels []string `json:"supportedEffortLevels"`
			SupportsFastMode      bool     `json:"supportsFastMode"`
		} `json:"models"`
	}
	_ = json.Unmarshal(raw, &res)

	var cmds []SlashCommand
	for _, c := range res.Commands {
		if strings.TrimSpace(c.Name) != "" {
			cmds = append(cmds, SlashCommand{Name: c.Name, Description: c.Description, InputHint: c.ArgumentHint})
		}
	}

	mo := ConfigOption{
		ID:       "model",
		Name:     "Model",
		Category: "model",
		Kind:     KindModel,
		Type:     "select",
	}
	byModel := map[string][]ConfigOption{}
	var firstModelOpts []ConfigOption
	for i, m := range res.Models {
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = m.Value
		}
		mo.Values = append(mo.Values, ConfigValue{
			Value:       m.Value,
			Name:        name,
			Description: m.Description,
			Group:       "Claude",
		})
		if i == 0 {
			mo.Current = m.Value
		}
		var mOpts []ConfigOption
		if m.SupportsEffort && len(m.SupportedEffortLevels) > 0 {
			eo := ConfigOption{
				ID:       "effort",
				Name:     "Effort",
				Category: "thought_level",
				Kind:     KindEffort,
				Type:     "select",
				Current:  "medium",
			}
			for _, lvl := range m.SupportedEffortLevels {
				eo.Values = append(eo.Values, ConfigValue{Value: lvl, Name: capitalize(lvl)})
			}
			if !eo.Has(eo.Current) {
				eo.Current = eo.Values[0].Value
			}
			mOpts = append(mOpts, eo)
		}
		if m.SupportsFastMode {
			mOpts = append(mOpts, ConfigOption{
				ID:      "fast",
				Name:    "Fast mode",
				Kind:    KindToggle,
				Type:    "boolean",
				Current: "false",
			})
		}
		byModel[m.Value] = mOpts
		if i == 0 {
			firstModelOpts = mOpts
		}
	}

	var opts []ConfigOption
	if len(mo.Values) > 0 {
		opts = append([]ConfigOption{mo}, firstModelOpts...)
	}
	return res.Version, cmds, opts, byModel
}

func (p *claudeProtoClient) updateCatalog(cmds []SlashCommand, opts []ConfigOption, byModel map[string][]ConfigOption) {
	if len(opts) == 0 && len(cmds) == 0 {
		return
	}
	p.mu.Lock()
	if len(opts) > 0 {
		p.catalog = opts
		p.byModel = byModel
	}
	if len(cmds) > 0 {
		p.commands = cmds
	}
	sids := make([]string, 0, len(p.cfg))
	for sid := range p.cfg {
		sids = append(sids, sid)
	}
	p.mu.Unlock()
	if len(opts) > 0 && p.conn != nil {
		for _, sid := range sids {
			sOpts := p.sessionOptions(sid)
			p.conn.mu.Lock()
			if _, tracked := p.conn.config[sid]; tracked {
				p.conn.config[sid] = sOpts
			}
			p.conn.mu.Unlock()
		}
	}
}

// RefreshModels spawns a fresh short-lived Claude control process, queries its
// initialize payload for the latest models, and updates the cached catalog.
func (p *claudeProtoClient) RefreshModels(ctx context.Context) ([]ConfigOption, map[string][]ConfigOption, error) {
	rw, err := p.spawn(ctx, "", nil)
	if err != nil {
		return nil, nil, err
	}
	cp := p.attachProc(rw, "")
	defer cp.close()
	raw, err := cp.controlRequest(ctx, map[string]any{"subtype": "initialize"})
	if err != nil {
		return nil, nil, err
	}
	_, cmds, opts, byModel := parseClaudeInit(raw)
	p.updateCatalog(cmds, opts, byModel)
	return opts, byModel, nil
}

func (p *claudeProtoClient) Authenticate(_ context.Context, _ string) error {
	return nil
}

func claudeMCPArgs(mcp []acp.McpServer) []string {
	if len(mcp) == 0 {
		return nil
	}
	servers := map[string]any{}
	for _, s := range mcp {
		switch {
		case s.Stdio != nil:
			entry := map[string]any{
				"command": s.Stdio.Command,
				"args":    s.Stdio.Args,
			}
			if len(s.Stdio.Env) > 0 {
				env := map[string]string{}
				for _, kv := range s.Stdio.Env {
					env[kv.Name] = kv.Value
				}
				entry["env"] = env
			}
			servers[s.Stdio.Name] = entry
		case s.Http != nil:
			entry := map[string]any{
				"type": "http",
				"url":  s.Http.Url,
			}
			if len(s.Http.Headers) > 0 {
				hdrs := map[string]string{}
				for _, h := range s.Http.Headers {
					hdrs[h.Name] = h.Value
				}
				entry["headers"] = hdrs
			}
			servers[s.Http.Name] = entry
		}
	}
	if len(servers) == 0 {
		return nil
	}
	raw, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		return nil
	}
	return []string{"--mcp-config", string(raw)}
}

func (p *claudeProtoClient) sessionOptions(sessionID string) []ConfigOption {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.catalog) == 0 {
		return nil
	}
	cfg := p.cfg[sessionID]
	opts := slices.Clone(p.catalog)
	model := opts[0].Current
	if cfg != nil && cfg.model != "" {
		model = cfg.model
		opts[0].Current = model
	}
	if mOpts, ok := p.byModel[model]; ok {
		opts = append([]ConfigOption{opts[0]}, slices.Clone(mOpts)...)
	}
	if cfg != nil {
		for i := range opts {
			if opts[i].Kind == KindEffort && cfg.effort != "" && opts[i].Has(cfg.effort) {
				opts[i].Current = cfg.effort
			}
			if opts[i].ID == "fast" {
				if cfg.fast {
					opts[i].Current = "true"
				} else {
					opts[i].Current = "false"
				}
			}
		}
	}
	return opts
}

func (p *claudeProtoClient) openSessionProc(ctx context.Context, sessionID, resumeID, cwd string, mcp []acp.McpServer) (*claudeProc, error) {
	extra := claudeMCPArgs(mcp)
	if resumeID != "" {
		extra = append(extra, "--resume", resumeID)
	}
	p.mu.Lock()
	cfg := p.cfg[sessionID]
	if cfg != nil && cfg.model != "" {
		extra = append(extra, "--model", cfg.model)
	}
	if cfg != nil && cfg.effort != "" {
		extra = append(extra, "--effort", cfg.effort)
	}
	p.mu.Unlock()

	rw, err := p.spawn(ctx, cwd, extra)
	if err != nil {
		return nil, err
	}
	cp := p.attachProc(rw, sessionID)
	raw, err := cp.controlRequest(ctx, map[string]any{"subtype": "initialize"})
	if err != nil {
		cp.close()
		return nil, err
	}
	_, cmds, opts, byModel := parseClaudeInit(raw)
	p.updateCatalog(cmds, opts, byModel)
	if len(opts) > 0 && p.conn != nil && p.conn.m != nil {
		p.conn.m.observeOptions(p.conn, "", opts, byModel, true)
	}
	return cp, nil
}

func (p *claudeProtoClient) NewSession(ctx context.Context, cwd string, mcp []acp.McpServer) (string, []ConfigOption, error) {
	sid := id.New("cl")
	cp, err := p.openSessionProc(ctx, sid, "", cwd, mcp)
	if err != nil {
		return "", nil, err
	}
	p.mu.Lock()
	p.procs[sid] = cp
	p.cfg[sid] = &claudeSessionCfg{cwd: cwd, mcp: mcp}
	cmds := slices.Clone(p.commands)
	p.mu.Unlock()
	if p.conn != nil && len(cmds) > 0 {
		p.conn.setCommands(sid, cmds)
	}
	return sid, p.sessionOptions(sid), nil
}

func (p *claudeProtoClient) ResumeSession(ctx context.Context, sessionID, cwd string, mcp []acp.McpServer) ([]ConfigOption, error) {
	cp, err := p.openSessionProc(ctx, sessionID, sessionID, cwd, mcp)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	old := p.procs[sessionID]
	p.procs[sessionID] = cp
	p.cfg[sessionID] = &claudeSessionCfg{cwd: cwd, mcp: mcp}
	cmds := slices.Clone(p.commands)
	p.mu.Unlock()
	if old != nil {
		old.close()
	}
	if p.conn != nil && len(cmds) > 0 {
		p.conn.setCommands(sessionID, cmds)
	}
	return p.sessionOptions(sessionID), nil
}

func (p *claudeProtoClient) LoadSession(ctx context.Context, sessionID, cwd string, mcp []acp.McpServer) ([]ConfigOption, error) {
	return p.ResumeSession(ctx, sessionID, cwd, mcp)
}

func (p *claudeProtoClient) CloseSession(_ context.Context, sessionID string) error {
	p.mu.Lock()
	cp := p.procs[sessionID]
	delete(p.procs, sessionID)
	delete(p.cfg, sessionID)
	p.mu.Unlock()
	if cp != nil {
		cp.close()
	}
	return nil
}

func (p *claudeProtoClient) SetConfigOption(ctx context.Context, sessionID string, opt ConfigOption, value string) ([]ConfigOption, error) {
	p.mu.Lock()
	cfg := p.cfg[sessionID]
	if cfg == nil {
		cfg = &claudeSessionCfg{}
		p.cfg[sessionID] = cfg
	}
	cp := p.procs[sessionID]
	switch {
	case opt.Kind == KindModel:
		cfg.model = value
	case opt.Kind == KindEffort:
		cfg.effort = value
	case opt.ID == "fast":
		cfg.fast = value == "true" || value == "on"
	}
	p.mu.Unlock()

	if cp != nil && opt.Kind == KindModel {
		if _, err := cp.controlRequest(ctx, map[string]any{"subtype": "set_model", "model": value}); err != nil {
			return nil, err
		}
	}
	return p.sessionOptions(sessionID), nil
}

func (p *claudeProtoClient) InjectHistory(_ context.Context, _, _ string, _ HandoffSelection) (bool, error) {
	return false, nil
}

func (p *claudeProtoClient) Prompt(ctx context.Context, sessionID, text string, images []PromptImage) (acp.PromptResponse, error) {
	p.mu.Lock()
	cp := p.procs[sessionID]
	cfg := p.cfg[sessionID]
	p.mu.Unlock()
	if cp == nil || cp.closed() {
		var cwd string
		var mcp []acp.McpServer
		if cfg != nil {
			cwd, mcp = cfg.cwd, cfg.mcp
		}
		var err error
		resumeID := sessionID
		// A temporary ID has no Claude transcript until the first native binding.
		if strings.HasPrefix(sessionID, "cl_") {
			resumeID = ""
		}
		cp, err = p.openSessionProc(ctx, sessionID, resumeID, cwd, mcp)
		if err != nil {
			return acp.PromptResponse{}, err
		}
		p.mu.Lock()
		p.procs[sessionID] = cp
		p.mu.Unlock()
	}

	// Apply the thread's permission mode before the prompt (including resumed
	// sessions). Default full-access uses bypassPermissions inside the microVM.
	claudeMode := "bypassPermissions"
	switch p.conn.sessionPermissionMode(sessionID) {
	case PermissionAutoAcceptEdits:
		claudeMode = "acceptEdits"
	case PermissionSupervised:
		claudeMode = "default"
	case PermissionPlan:
		claudeMode = "plan"
	}
	if _, err := cp.controlRequest(ctx, map[string]any{"subtype": "set_permission_mode", "mode": claudeMode}); err != nil {
		return acp.PromptResponse{}, fmt.Errorf("set Claude permission mode: %w", err)
	}

	turnCh := make(chan claudeTurnOutcome, 1)
	cp.mu.Lock()
	cp.turnCh = turnCh
	cp.selfTurn = time.Time{}
	cp.mu.Unlock()
	defer func() {
		cp.mu.Lock()
		if cp.turnCh == turnCh {
			cp.turnCh = nil
		}
		cp.mu.Unlock()
	}()

	var content any = text
	if len(images) > 0 {
		blocks := []map[string]any{{"type": "text", "text": text}}
		for _, im := range images {
			blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{
				"type": "base64", "media_type": im.MimeType, "data": im.Data,
			}})
		}
		content = blocks
	}
	if err := cp.writeLine(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	}); err != nil {
		return acp.PromptResponse{}, err
	}

	select {
	case out := <-turnCh:
		if out.err != nil {
			return acp.PromptResponse{}, out.err
		}
		return acp.PromptResponse{StopReason: out.stopReason}, nil
	case <-ctx.Done():
		return acp.PromptResponse{}, ctx.Err()
	case <-cp.done:
		return acp.PromptResponse{}, errors.New("claude code exited during the turn")
	}
}

func (p *claudeProtoClient) Cancel(ctx context.Context, sessionID string) error {
	p.mu.Lock()
	cp := p.procs[sessionID]
	p.mu.Unlock()
	if cp == nil {
		return nil
	}
	_, err := cp.controlRequest(ctx, map[string]any{"subtype": "interrupt"})
	return err
}

func (cp *claudeProc) closed() bool {
	select {
	case <-cp.done:
		return true
	default:
		return false
	}
}

func (cp *claudeProc) close() {
	cp.once.Do(func() {
		close(cp.done)
		_ = cp.rw.Close()
		cp.mu.Lock()
		cp.tasks = nil
		cp.taskDescs = nil
		wasSelf := !cp.selfTurn.IsZero()
		cp.selfTurn = time.Time{}
		sid := cp.sessionID
		if cp.turnCh != nil {
			select {
			case cp.turnCh <- claudeTurnOutcome{err: errors.New("claude code process closed")}:
			default:
			}
		}
		cp.mu.Unlock()
		cp.failAll(claudeControlResponse{Subtype: "error", Error: "claude code process closed"})
		cp.subagentMu.Lock()
		for _, child := range cp.subagents {
			cp.finishSubagent(child, "failed", "Claude Code closed before this subagent finished.")
		}
		cp.subagentMu.Unlock()
		if wasSelf && cp.parent.conn != nil {
			cp.parent.conn.onSelfTurnChange(sid, false)
		}
	})
}

func (cp *claudeProc) controlRequest(ctx context.Context, req map[string]any) (json.RawMessage, error) {
	reqID := fmt.Sprintf("req_%d", cp.nextID.Add(1))
	res, err := cp.call(ctx, reqID, cp.done, func() error {
		return cp.writeLine(map[string]any{
			"type":       "control_request",
			"request_id": reqID,
			"request":    req,
		})
	}, "claude code process closed", "claude code exited")
	if err != nil {
		return nil, err
	}
	if res.Subtype == "error" {
		return nil, errors.New(res.Error)
	}
	return res.Response, nil
}

func (cp *claudeProc) readLoop() {
	defer cp.close()
	cp.readLines(cp.parent.conn, cp.handleLine)
}

func (cp *claudeProc) handleLine(line []byte) {
	var env struct {
		Type      string          `json:"type"`
		Subtype   string          `json:"subtype"`
		SessionID string          `json:"session_id"`
		RequestID string          `json:"request_id"`
		Request   json.RawMessage `json:"request"`
		Response  json.RawMessage `json:"response"`
		Event     json.RawMessage `json:"event"`
		Message   json.RawMessage `json:"message"`
		IsError   bool            `json:"is_error"`
		Result    string          `json:"result"`
		Errors    []string        `json:"errors"`
		Usage     *struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
		} `json:"usage"`
		ModelUsage map[string]struct {
			ContextWindow int64 `json:"contextWindow"`
		} `json:"modelUsage"`
		// system status / compact_boundary (context compaction)
		Status          *string            `json:"status"`
		CompactResult   string             `json:"compact_result"`
		CompactError    string             `json:"compact_error"`
		CompactMetadata *claudeCompactMeta `json:"compact_metadata"`
		// system task_started / task_updated / task_notification
		ParentToolUseID string           `json:"parent_tool_use_id"`
		ToolUseID       string           `json:"tool_use_id"`
		TaskType        string           `json:"task_type"`
		Background      *bool            `json:"is_backgrounded"`
		Summary         string           `json:"summary"`
		ToolUseResult   json.RawMessage  `json:"tool_use_result"`
		TaskID          string           `json:"task_id"`
		Patch           *claudeTaskPatch `json:"patch"`
		Description     string           `json:"description"`
	}
	if json.Unmarshal(line, &env) != nil {
		return
	}

	// Remember Claude's real session UUID when reported so DB stores it for --resume.
	if env.ParentToolUseID == "" && env.SessionID != "" && cp.sessionID != "" && env.SessionID != cp.sessionID && cp.parent.conn != nil {
		cp.parent.conn.rebindNativeID(cp.sessionID, env.SessionID)
		cp.parent.mu.Lock()
		if cp.parent.procs[cp.sessionID] == cp {
			delete(cp.parent.procs, cp.sessionID)
			cp.parent.procs[env.SessionID] = cp
		}
		if cfg := cp.parent.cfg[cp.sessionID]; cfg != nil {
			delete(cp.parent.cfg, cp.sessionID)
			cp.parent.cfg[env.SessionID] = cfg
		}
		cp.parent.mu.Unlock()
		cp.mu.Lock()
		cp.sessionID = env.SessionID
		cp.mu.Unlock()
	}

	cp.subagentMu.Lock()
	defer cp.subagentMu.Unlock()
	if cp.closed() {
		return
	}
	child := cp.subagents[env.ParentToolUseID]
	switch env.Type {
	case "control_response":
		var resp claudeControlResponse
		if json.Unmarshal(env.Response, &resp) == nil && resp.RequestID != "" {
			cp.resolve(resp.RequestID, resp)
		}
	case "control_request":
		go cp.handleControlRequest(env.RequestID, env.Request)
	case "stream_event":
		// Subagent text is recorded from complete assistant messages, which
		// also arrive for subagents that do not send partial deltas.
		if env.ParentToolUseID == "" {
			cp.noteSelfTurn()
			cp.handleStreamEvent(env.Event)
		}
	case "system":
		cp.handleTask(env.Subtype, env.TaskID, env.Patch, env.Description)
		task := claudeTaskEvent{
			Subtype: env.Subtype, TaskID: env.TaskID, ToolUseID: env.ToolUseID,
			Summary: env.Summary, Background: env.Background,
		}
		if env.Subtype == "task_notification" && env.Status != nil {
			task.Status = *env.Status
		}
		if env.Patch != nil {
			task.Status = env.Patch.Status
			if env.Patch.Background != nil {
				task.Background = env.Patch.Background
			}
		}
		if env.Subtype == "task_started" && env.TaskType == "local_agent" && env.ToolUseID != "" {
			cp.startSubagent(child, env.ToolUseID, env.Description)
		}
		cp.handleSubagentTask(task)
		cp.handleSystem(env.Subtype, env.Status, env.CompactResult, env.CompactError, env.CompactMetadata)
	case "assistant":
		if env.ParentToolUseID == "" {
			cp.noteSelfTurn()
		}
		if child != nil || env.ParentToolUseID == "" {
			cp.handleAssistantMessage(child, env.Message)
		}
	case "user":
		if child != nil || env.ParentToolUseID == "" {
			cp.handleToolResultMessage(child, env.Message, env.ToolUseResult)
		}
	case "result":
		if env.ParentToolUseID != "" {
			return
		}
		for _, child := range cp.subagents {
			if !child.background {
				cp.finishSubagent(child, "failed", "Claude Code ended the turn before this subagent returned a result.")
			}
		}
		cp.mu.Lock()
		wasSelf := !cp.selfTurn.IsZero()
		cp.selfTurn = time.Time{}
		sid := cp.sessionID
		cp.mu.Unlock()
		// Emit context window update before ending the turn.
		if env.Usage != nil {
			// The result's usage sums every model call of the turn; the
			// context is what the last call saw.
			cp.mu.Lock()
			used := cp.lastContext
			cp.lastContext = 0
			cp.mu.Unlock()
			if used == 0 {
				used = env.Usage.InputTokens + env.Usage.CacheCreationInputTokens + env.Usage.CacheReadInputTokens + env.Usage.OutputTokens
			}
			var maxWin int64
			for _, mu := range env.ModelUsage {
				if mu.ContextWindow > maxWin {
					maxWin = mu.ContextWindow
				}
			}
			if used > 0 {
				cp.emitUpdate(map[string]any{
					"sessionUpdate": "usage_update",
					"used":          used,
					"size":          maxWin,
				})
			}
		}
		var out claudeTurnOutcome
		switch {
		case env.IsError || env.Subtype == "error_during_execution":
			msg := env.Result
			if msg == "" && len(env.Errors) > 0 {
				msg = strings.Join(env.Errors, "; ")
			}
			if msg == "" {
				msg = "Claude Code turn failed"
			}
			out.err = errors.New(msg)
		case env.Subtype == "interrupted":
			out.stopReason = acp.StopReasonCancelled
		default:
			out.stopReason = acp.StopReasonEndTurn
		}
		cp.mu.Lock()
		ch := cp.turnCh
		cp.mu.Unlock()
		if ch != nil {
			select {
			case ch <- out:
			default:
			}
		} else if wasSelf && cp.parent.conn != nil {
			cp.parent.conn.onSelfTurnChange(sid, false)
		}
	}
}

func (cp *claudeProc) handleStreamEvent(raw json.RawMessage) {
	var ev struct {
		Type  string `json:"type"`
		Delta struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.Type != "content_block_delta" {
		return
	}
	switch ev.Delta.Type {
	case "text_delta":
		if ev.Delta.Text != "" {
			cp.emitUpdate(map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": ev.Delta.Text},
			})
		}
	case "thinking_delta":
		if ev.Delta.Thinking != "" {
			cp.emitUpdate(map[string]any{
				"sessionUpdate": "agent_thought_chunk",
				"content":       map[string]any{"type": "text", "text": ev.Delta.Thinking},
			})
		}
	}
}

func (cp *claudeProc) handleAssistantMessage(child *claudeSubagent, raw json.RawMessage) {
	var msg struct {
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			OutputTokens             int64 `json:"output_tokens"`
		} `json:"usage"`
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	if u := msg.Usage; child == nil && u != nil && msg.Model != "<synthetic>" {
		if used := u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens + u.OutputTokens; used > 0 {
			cp.mu.Lock()
			cp.lastContext = used
			cp.mu.Unlock()
		}
	}
	for _, block := range msg.Content {
		if child != nil && block.Type == "text" && block.Text != "" {
			child.hasText = true
			cp.emitClaudeUpdate(child, map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": block.Text},
			})
		}
		if block.Type == "tool_use" && block.ID != "" {
			if block.Name == "Agent" || block.Name == "Task" {
				var input struct {
					Description string `json:"description"`
					Prompt      string `json:"prompt"`
					Background  bool   `json:"run_in_background"`
				}
				_ = json.Unmarshal(block.Input, &input)
				if launched := cp.startSubagent(child, block.ID, input.Description); launched != nil {
					if input.Background {
						launched.background = true
					}
					if input.Prompt != "" && !launched.hasPrompt {
						launched.hasPrompt = true
						cp.emitClaudeUpdate(launched, map[string]any{
							"sessionUpdate": "user_message_chunk",
							"content":       map[string]any{"type": "text", "text": input.Prompt},
						})
					}
					continue
				}
			}
			cp.emitClaudeUpdate(child, map[string]any{
				"sessionUpdate": "tool_call",
				"toolCallId":    block.ID,
				"title":         block.Name,
				"kind":          claudeToolKind(block.Name),
				"status":        "in_progress",
				"rawInput":      block.Input,
			})
		}
	}
}

// handleTask tracks Claude Code's background tasks: task_started begins one,
// task_notification (sent once, when it is done) or a task_updated to a
// final status ends it.
func (cp *claudeProc) handleTask(subtype, taskID string, patch *claudeTaskPatch, desc string) {
	if taskID == "" {
		return
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	switch subtype {
	case "task_started":
		if cp.closed() {
			return
		}
		if cp.tasks == nil {
			cp.tasks = map[string]time.Time{}
		}
		if _, ok := cp.tasks[taskID]; !ok {
			cp.tasks[taskID] = time.Now()
		}
		if desc != "" {
			if cp.taskDescs == nil {
				cp.taskDescs = map[string]string{}
			}
			cp.taskDescs[taskID] = desc
		}
	case "task_notification":
		delete(cp.tasks, taskID)
		delete(cp.taskDescs, taskID)
	case "task_updated":
		if patch != nil {
			if _, ok := cp.tasks[taskID]; ok && patch.Description != "" {
				if cp.taskDescs == nil {
					cp.taskDescs = map[string]string{}
				}
				cp.taskDescs[taskID] = patch.Description
			}
			switch patch.Status {
			case "completed", "failed", "stopped", "killed":
				delete(cp.tasks, taskID)
				delete(cp.taskDescs, taskID)
			}
		}
	}
}

// noteSelfTurn records output arriving while no prompt is in flight: Claude
// Code woke itself, so the agent is at work until that turn's result.
func (cp *claudeProc) noteSelfTurn() {
	cp.mu.Lock()
	started := cp.turnCh == nil && cp.selfTurn.IsZero() && !cp.closed()
	if started {
		cp.selfTurn = time.Now()
	}
	sid := cp.sessionID
	cp.mu.Unlock()
	if started && cp.parent.conn != nil {
		cp.parent.conn.onSelfTurnChange(sid, true)
	}
}

// claudeTaskPatch is what a task_updated changes.
type claudeTaskPatch struct {
	Status      string `json:"status"`
	Description string `json:"description"`
	Background  *bool  `json:"is_backgrounded"`
}

// maxBackgroundTask bounds how long a background task counts as work: a
// forgotten endless Monitor must not keep an agent awake for good.
var maxBackgroundTask = 12 * time.Hour

// backgroundTasks counts the session's running background tasks.
func (p *claudeProtoClient) backgroundTasks(sessionID string) int {
	return len(p.backgroundTaskList(sessionID))
}

// backgroundTaskList lists the session's running background tasks, oldest
// first.
func (p *claudeProtoClient) backgroundTaskList(sessionID string) []BackgroundTask {
	p.mu.Lock()
	cp := p.procs[sessionID]
	p.mu.Unlock()
	if cp == nil {
		return nil
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	var out []BackgroundTask
	for id, started := range cp.tasks {
		if time.Since(started) < maxBackgroundTask {
			out = append(out, BackgroundTask{Description: cp.taskDescs[id], StartedAt: started})
		}
	}
	slices.SortFunc(out, func(a, b BackgroundTask) int { return a.StartedAt.Compare(b.StartedAt) })
	return out
}

// selfTurnRunning reports whether Claude Code is currently running a turn it
// started on its own (without a prompt from the manager).
func (p *claudeProtoClient) selfTurnRunning(sessionID string) bool {
	p.mu.Lock()
	cp := p.procs[sessionID]
	p.mu.Unlock()
	if cp == nil {
		return false
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return !cp.selfTurn.IsZero() && time.Since(cp.selfTurn) < maxBackgroundTask
}

// claudeCompactMeta is a compact_boundary's compact_metadata.
type claudeCompactMeta struct {
	Trigger    string `json:"trigger"`
	PreTokens  int64  `json:"pre_tokens"`
	PostTokens int64  `json:"post_tokens"`
}

// handleSystem turns Claude Code's compaction reports (a "compacting" status,
// the compact_boundary, or a failed compact_result) into context_compaction
// updates.
func (cp *claudeProc) handleSystem(subtype string, status *string, result, errMsg string, meta *claudeCompactMeta) {
	switch subtype {
	case "status":
		switch {
		case status != nil && *status == "compacting":
			cp.emitUpdate(compactionUpdate("in_progress", "", 0, 0, ""))
		case result == "failed":
			if errMsg == "" {
				errMsg = "compaction failed"
			}
			cp.emitUpdate(compactionUpdate("failed", "", 0, 0, errMsg))
		}
	case "compact_boundary":
		var trigger string
		var pre, post int64
		if meta != nil {
			trigger, pre, post = meta.Trigger, meta.PreTokens, meta.PostTokens
		}
		cp.emitUpdate(compactionUpdate("completed", trigger, pre, post, ""))
		cp.mu.Lock()
		cp.lastContext = 0
		cp.mu.Unlock()
	}
}

func (cp *claudeProc) handleToolResultMessage(child *claudeSubagent, raw, toolUseResult json.RawMessage) {
	var msg struct {
		Content []struct {
			Type      string          `json:"type"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil {
		return
	}
	var result struct {
		Status  string `json:"status"`
		AgentID string `json:"agentId"`
	}
	_ = json.Unmarshal(toolUseResult, &result)
	for _, block := range msg.Content {
		if block.Type == "tool_result" && block.ToolUseID != "" {
			status := "completed"
			if block.IsError {
				status = "failed"
			}
			if launched := cp.subagents[block.ToolUseID]; launched != nil {
				text := claudeTextResult(block.Content)
				if !block.IsError && (result.Status == "async_launched" || strings.HasPrefix(text, "Async agent launched successfully.")) {
					launched.background = true
					if result.AgentID != "" {
						if cp.subagentTasks == nil {
							cp.subagentTasks = make(map[string]*claudeSubagent)
						}
						cp.subagentTasks[result.AgentID] = launched
					}
				} else if block.IsError || !launched.background {
					cp.finishSubagent(launched, status, text)
				}
				continue
			}
			cp.emitClaudeUpdate(child, map[string]any{
				"sessionUpdate": "tool_call_update",
				"toolCallId":    block.ToolUseID,
				"status":        status,
				"rawOutput":     block.Content,
			})
		}
	}
}

func (cp *claudeProc) handleControlRequest(reqID string, raw json.RawMessage) {
	var req struct {
		Subtype   string          `json:"subtype"`
		ToolName  string          `json:"tool_name"`
		ToolUseID string          `json:"tool_use_id"`
		Input     json.RawMessage `json:"input"`
	}
	if json.Unmarshal(raw, &req) != nil {
		return
	}
	reply := func(payload map[string]any) {
		_ = cp.writeLine(map[string]any{
			"type": "control_response",
			"response": map[string]any{
				"subtype":    "success",
				"request_id": reqID,
				"response":   payload,
			},
		})
	}

	if req.Subtype != "can_use_tool" {
		reply(map[string]any{})
		return
	}

	if cp.parent.conn == nil || cp.parent.conn.m == nil {
		reply(map[string]any{"behavior": "deny", "message": "No active session"})
		return
	} else {
		allowed, _ := cp.parent.conn.requestToolApproval(
			cp.parent.conn.m.ctx,
			cp.sessionID,
			req.ToolUseID,
			req.ToolName,
			claudeToolKind(req.ToolName),
			req.Input,
		)
		if !allowed {
			reply(map[string]any{"behavior": "deny", "message": "Permission denied by user"})
			return
		}
	}
	var inputObj any
	_ = json.Unmarshal(req.Input, &inputObj)
	if inputObj == nil {
		inputObj = map[string]any{}
	}
	reply(map[string]any{"behavior": "allow", "updatedInput": inputObj})
}

func (cp *claudeProc) emitUpdate(update map[string]any) {
	emitUpdate(cp.parent.conn, cp.sessionID, update)
}

func claudeToolKind(name string) string {
	switch strings.ToLower(name) {
	case "bash", "shell":
		return "execute"
	case "read":
		return "read"
	case "edit", "write", "multiedit", "notebookedit":
		return "edit"
	case "grep", "glob":
		return "search"
	case "webfetch", "websearch":
		return "fetch"
	default:
		return "other"
	}
}
