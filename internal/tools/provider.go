// Package tools provides the MCP servers an agent's harness sees in each
// session: the platform server (agent-to-agent and platform tools) plus any
// connected org or personal MCP tools configured for the agent's owner.
package tools

import (
	"context"
	"maps"
	"slices"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/store/db"
)

// AgentLookup loads an agent record by ID.
type AgentLookup interface {
	GetAgent(ctx context.Context, id string) (db.Agent, error)
}

// CLISource resolves MCP servers configured via org or personal tools.
type CLISource interface {
	MCPServers(ctx context.Context, ag db.Agent) ([]clis.ResolvedMCPServer, error)
}

// Provider implements session.Tools.
type Provider struct {
	// PlatformCommand runs the platform MCP server inside the sandbox
	// ("<sandboxd> mcp"). Empty leaves the platform tools out.
	PlatformCommand string
	// PlatformArgs are its arguments. Default ["mcp"].
	PlatformArgs []string
	// PlatformHTTPURL, when non-empty and the harness advertises HTTP MCP
	// support (caps.Http), connects directly to sandboxd's in-process loopback
	// MCP endpoint instead of spawning a separate `sandboxd mcp` process per
	// session (~18 MiB RSS saved per session).
	PlatformHTTPURL string
	// Store looks up the calling agent so CLIs can resolve its owner's MCP tools.
	Store AgentLookup
	// CLIs resolves org and personal MCP servers for the agent's owner.
	CLIs CLISource
}

// PlatformServerName is the platform MCP server's name.
const PlatformServerName = "agenthold"

// MCPServers returns the platform server plus any active org/personal MCP servers
// configured for agentID's owner.
func (p Provider) MCPServers(ctx context.Context, agentID, sessionID string, caps acp.McpCapabilities) ([]acp.McpServer, error) {
	out := []acp.McpServer{}
	switch {
	case p.PlatformHTTPURL != "" && caps.Http:
		out = append(out, acp.McpServer{Http: &acp.McpServerHttpInline{
			Type:    "http",
			Name:    PlatformServerName,
			Url:     p.PlatformHTTPURL,
			Headers: []acp.HttpHeader{{Name: "X-Agenthold-Session", Value: sessionID}},
		}})
	case p.PlatformCommand != "":
		args := p.PlatformArgs
		if args == nil {
			args = []string{"mcp"}
		}
		out = append(out, acp.McpServer{Stdio: &acp.McpServerStdio{
			Name: PlatformServerName, Command: p.PlatformCommand, Args: args,
			Env: []acp.EnvVariable{{Name: "AGENTHOLD_SESSION", Value: sessionID}},
		}})
	}
	if p.CLIs == nil || p.Store == nil || agentID == "" {
		return out, nil
	}
	ag, err := p.Store.GetAgent(ctx, agentID)
	if err != nil {
		return out, err
	}
	resolved, err := p.CLIs.MCPServers(ctx, ag)
	if err != nil {
		return out, err
	}
	for _, srv := range resolved {
		if srv.Slug == "" || srv.Slug == PlatformServerName {
			continue
		}
		switch srv.Transport {
		case clis.MCPTransportHTTP:
			hdrs := make([]acp.HttpHeader, 0, len(srv.Headers))
			for _, k := range slices.Sorted(maps.Keys(srv.Headers)) {
				hdrs = append(hdrs, acp.HttpHeader{Name: k, Value: srv.Headers[k]})
			}
			out = append(out, acp.McpServer{Http: &acp.McpServerHttpInline{
				Type:    "http",
				Name:    srv.Slug,
				Url:     srv.URL,
				Headers: hdrs,
			}})
		case clis.MCPTransportStdio:
			env := make([]acp.EnvVariable, 0, len(srv.Env))
			for _, k := range slices.Sorted(maps.Keys(srv.Env)) {
				env = append(env, acp.EnvVariable{Name: k, Value: srv.Env[k]})
			}
			args := srv.Args
			if args == nil {
				args = []string{}
			}
			out = append(out, acp.McpServer{Stdio: &acp.McpServerStdio{
				Name:    srv.Slug,
				Command: srv.Command,
				Args:    args,
				Env:     env,
			}})
		}
	}
	return out, nil
}
