package tools

import (
	"context"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestProviderPlatformServer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	servers, err := Provider{}.MCPServers(ctx, "ag1", "sess1", acp.McpCapabilities{})
	if err != nil || len(servers) != 0 {
		t.Fatalf("no platform command: %+v %v", servers, err)
	}
	p := Provider{PlatformCommand: "/usr/local/bin/sandboxd"}
	servers, err = p.MCPServers(ctx, "ag1", "sess1", acp.McpCapabilities{})
	if err != nil || len(servers) != 1 || servers[0].Stdio == nil {
		t.Fatalf("platform server: %+v %v", servers, err)
	}
	s := servers[0].Stdio
	if s.Name != PlatformServerName || s.Command != "/usr/local/bin/sandboxd" || len(s.Args) != 1 || s.Args[0] != "mcp" {
		t.Fatalf("unexpected platform server: %+v", s)
	}
	if len(s.Env) != 1 || s.Env[0].Name != "AGENTHOLD_SESSION" || s.Env[0].Value != "sess1" {
		t.Fatalf("unexpected env: %+v", s.Env)
	}
}
