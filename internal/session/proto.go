package session

import (
	"context"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// protoClient is the wire-protocol driver owned by a harnessConn.
// Implementations speak ACP (Antigravity, OpenCode, ACP Store, local ACP, fake),
// native Codex App Server JSON-RPC (`codex app-server`), or native Claude Code
// `stream-json` control protocol (`claude -p`).
type protoClient interface {
	Initialize(ctx context.Context) (acp.InitializeResponse, []ConfigOption, map[string][]ConfigOption, error)
	Authenticate(ctx context.Context, methodID string) error
	NewSession(ctx context.Context, cwd string, mcp []acp.McpServer) (string, []ConfigOption, error)
	ResumeSession(ctx context.Context, sessionID, cwd string, mcp []acp.McpServer) ([]ConfigOption, error)
	LoadSession(ctx context.Context, sessionID, cwd string, mcp []acp.McpServer) ([]ConfigOption, error)
	CloseSession(ctx context.Context, sessionID string) error
	SetConfigOption(ctx context.Context, sessionID string, opt ConfigOption, value string) ([]ConfigOption, error)
	InjectHistory(ctx context.Context, sessionID, threadID string, sel HandoffSelection) (bool, error)
	Prompt(ctx context.Context, sessionID, text string, images []PromptImage) (acp.PromptResponse, error)
	Cancel(ctx context.Context, sessionID string) error
	Done() <-chan struct{}
	Close()
}

// modelRefresher is implemented by drivers that can re-query their harness's
// model catalog on a live connection (e.g. Codex `model/list`, Claude
// `initialize`).
type modelRefresher interface {
	RefreshModels(ctx context.Context) ([]ConfigOption, map[string][]ConfigOption, error)
}

// turnModelRefresher is implemented by drivers whose model refresh is a cheap
// RPC on the existing process (Codex `model/list`), safe to run after a turn
// so newly available models appear without restarting the harness.
type turnModelRefresher interface {
	modelRefresher
	refreshModelsAfterTurn() bool
}

// backgroundReporter is implemented by drivers whose harness runs background
// tasks (such as Claude Code's Monitors and background shells) that outlive
// the turn that started them, or starts turns on its own when one finishes.
type backgroundReporter interface {
	backgroundTasks(nativeID string) int
	backgroundTaskList(nativeID string) []BackgroundTask
	selfTurnRunning(nativeID string) bool
}

// BackgroundTask is a harness task (a Monitor, a background shell, a
// subagent) that runs on after the turn that started it.
type BackgroundTask struct {
	Description string // what the harness calls it; may be empty
	StartedAt   time.Time
}

// PromptImage is an image attached to a prompt: base64 data (no data: prefix)
// and its MIME type.
type PromptImage struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

// SlashCommand is a slash command reported by a harness (ACP
// available_commands_update or Claude initialize commands).
type SlashCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputHint   string `json:"inputHint,omitempty"`
}

// HarnessResolver resolves built-in and user-configured ACP Store / local ACP
// harnesses, installing Registry agents on demand inside the sandbox.
type HarnessResolver interface {
	AdapterFor(ctx context.Context, harnessID string) (any, bool, error)
}
