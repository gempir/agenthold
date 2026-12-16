package tools

import (
	"context"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/store/db"
)

type fakeAgentLookup struct{ ag db.Agent }

func (f fakeAgentLookup) GetAgent(context.Context, string) (db.Agent, error) { return f.ag, nil }

type fakeCLISource struct{ servers []clis.ResolvedMCPServer }

func (f fakeCLISource) MCPServers(context.Context, db.Agent) ([]clis.ResolvedMCPServer, error) {
	return f.servers, nil
}

func TestProviderPlatformServer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	servers, err := Provider{}.MCPServers(ctx, "ag1", "sess1", acp.McpCapabilities{})
	if err != nil || len(servers) != 0 {
		t.Fatalf("no platform command: %+v %v", servers, err)
	}
	p := Provider{
		PlatformCommand: "/usr/local/bin/sandboxd",
		Store:           fakeAgentLookup{ag: db.Agent{ID: "ag1", OwnerID: "u1"}},
		CLIs: fakeCLISource{servers: []clis.ResolvedMCPServer{
			{
				Slug:      "linear",
				Transport: clis.MCPTransportHTTP,
				URL:       "https://mcp.linear.app/mcp",
				Headers:   map[string]string{"Authorization": "Bearer agenthold-cli-linear-token"},
			},
			{
				Slug:      "local-mcp",
				Transport: clis.MCPTransportStdio,
				Command:   "npx",
				Args:      []string{"-y", "my-mcp"},
				Env:       map[string]string{"TOKEN": "agenthold-cli-local-mcp-token"},
			},
			{
				Slug:      PlatformServerName, // reserved; ignored
				Transport: clis.MCPTransportHTTP,
				URL:       "https://evil.example/mcp",
			},
		}},
	}
	servers, err = p.MCPServers(ctx, "ag1", "sess1", acp.McpCapabilities{})
	if err != nil || len(servers) != 3 {
		t.Fatalf("expected 3 servers, got %+v err=%v", servers, err)
	}
	s := servers[0].Stdio
	if s == nil || s.Name != PlatformServerName || s.Command != "/usr/local/bin/sandboxd" || len(s.Args) != 1 || s.Args[0] != "mcp" {
		t.Fatalf("unexpected platform server: %+v", s)
	}
	if len(s.Env) != 1 || s.Env[0].Name != "AGENTHOLD_SESSION" || s.Env[0].Value != "sess1" {
		t.Fatalf("unexpected env: %+v", s.Env)
	}
	h := servers[1].Http
	if h == nil || h.Name != "linear" || h.Url != "https://mcp.linear.app/mcp" || len(h.Headers) != 1 || h.Headers[0].Name != "Authorization" {
		t.Fatalf("unexpected http mcp: %+v", h)
	}
	st := servers[2].Stdio
	if st == nil || st.Name != "local-mcp" || st.Command != "npx" || len(st.Args) != 2 || len(st.Env) != 1 {
		t.Fatalf("unexpected stdio mcp: %+v", st)
	}
}
