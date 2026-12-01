// Package tools provides the MCP servers an agent's harness sees in each
// session: the platform server (agent-to-agent and platform tools).
package tools

import (
	"context"

	acp "github.com/coder/acp-go-sdk"
)

// Provider implements session.Tools.
type Provider struct {
	// PlatformCommand runs the platform MCP server inside the sandbox
	// ("<sandboxd> mcp"). Empty leaves the platform tools out.
	PlatformCommand string
	// PlatformArgs are its arguments. Default ["mcp"].
	PlatformArgs []string
}

// PlatformServerName is the platform MCP server's name.
const PlatformServerName = "agenthold"

// MCPServers returns the platform server for the session.
func (p Provider) MCPServers(_ context.Context, _, sessionID string, _ acp.McpCapabilities) ([]acp.McpServer, error) {
	out := []acp.McpServer{}
	if p.PlatformCommand == "" {
		return out, nil
	}
	args := p.PlatformArgs
	if args == nil {
		args = []string{"mcp"}
	}
	out = append(out, acp.McpServer{Stdio: &acp.McpServerStdio{
		Name: PlatformServerName, Command: p.PlatformCommand, Args: args,
		Env: []acp.EnvVariable{{Name: "AGENTHOLD_SESSION", Value: sessionID}},
	}})
	return out, nil
}
