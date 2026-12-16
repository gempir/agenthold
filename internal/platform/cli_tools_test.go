package platform_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/platform"
	"github.com/gempir/agenthold/internal/secrets"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

func TestCLIToolsInternalOpsAndZeroMCPBloat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().Unix()
	createUser := func(id, email, name, role string) {
		if err := st.CreateUser(ctx, db.CreateUserParams{
			ID: id, Email: email, Name: name, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("create user %s: %v", id, err)
		}
		if err := st.AddUserRole(ctx, db.AddUserRoleParams{Role: role, UserID: id, Source: "config"}); err != nil {
			t.Fatalf("set role %s: %v", id, err)
		}
	}
	createUser("u_admin", "admin@example.com", "Admin", "admin")
	createUser("u_alice", "alice@example.com", "Alice", "user")

	createAgent := func(id, ownerID, name string) {
		if err := st.CreateAgent(ctx, db.CreateAgentParams{
			ID: id, OwnerID: ownerID, Name: name, Image: "base", Harness: "claude",
			Cpus: 1, MemoryMb: 1024, CreatedAt: now, UpdatedAt: now,
		}); err != nil {
			t.Fatalf("create agent %s: %v", id, err)
		}
	}
	createAgent("ag_admin", "u_admin", "admin-bot")
	createAgent("ag_alice", "u_alice", "alice-bot")

	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 7)
	}
	box, err := secrets.NewBox(key)
	if err != nil {
		t.Fatalf("box: %v", err)
	}
	cliSvc := &clis.Service{Store: st, Box: box}
	svc := &platform.Service{Store: st, CLIs: cliSvc}

	// 1. Verify MCP tools/list has ZERO CLI/MCP management tools (no context bloat).
	rawTools, err := svc.Call(ctx, "ag_alice", "", "_list_tools", nil)
	if err != nil {
		t.Fatalf("_list_tools: %v", err)
	}
	b, _ := json.Marshal(rawTools)
	if strings.Contains(string(b), "cli_tool") || strings.Contains(string(b), "layer") {
		t.Fatalf("CLI/MCP management ops must not appear in MCP tools/list: %s", string(b))
	}

	// 2. Non-admin agent can apply a personal MCP tool.
	applyArgs, _ := json.Marshal(map[string]any{
		"scope": "personal",
		"tool": map[string]any{
			"slug": "linear-mcp",
			"name": "Linear MCP",
			"config": map[string]any{
				"mcp": map[string]any{
					"transport": "http",
					"url":       "https://mcp.linear.app/mcp",
					"headers":   map[string]string{"Authorization": "Bearer {{placeholder}}"},
				},
				"auth": map[string]any{
					"mode":   "token",
					"egress": map[string]any{"hosts": []string{"mcp.linear.app"}, "header": "Authorization", "placeholderOnly": true},
				},
			},
		},
	})
	res, err := svc.Call(ctx, "ag_alice", "", "_cli_tools_apply", applyArgs)
	if err != nil {
		t.Fatalf("alice apply personal: %v", err)
	}
	resMap, _ := res.(map[string]any)
	if resMap["action"] != "created" || resMap["scope"] != "personal" {
		t.Fatalf("unexpected apply result: %+v", resMap)
	}

	// 3. Non-admin agent cannot apply --org or inspect layer.
	orgArgs, _ := json.Marshal(map[string]any{
		"scope": "org",
		"tool": map[string]any{
			"slug":   "org-cli",
			"name":   "Org CLI",
			"config": map[string]any{"auth": map[string]any{"mode": "none"}},
		},
	})
	if _, err := svc.Call(ctx, "ag_alice", "", "_cli_tools_apply", orgArgs); err == nil {
		t.Fatal("expected error when non-admin applies --org")
	}
	if _, err := svc.Call(ctx, "ag_alice", "", "_cli_tools_layer_status", nil); err == nil {
		t.Fatal("expected error when non-admin queries layer status")
	}

	// 4. Admin lists --all, sees Alice's personal tool, and promotes it to org.
	allArgs, _ := json.Marshal(map[string]any{"all": true})
	allRes, err := svc.Call(ctx, "ag_admin", "", "_cli_tools_list", allArgs)
	if err != nil {
		t.Fatalf("admin list --all: %v", err)
	}
	rawAll, _ := json.Marshal(allRes)
	var parsed struct {
		Personal []struct {
			ID         string `json:"id"`
			Slug       string `json:"slug"`
			OwnerEmail string `json:"ownerEmail"`
		} `json:"personal"`
	}
	if err := json.Unmarshal(rawAll, &parsed); err != nil || len(parsed.Personal) != 1 || parsed.Personal[0].OwnerEmail != "alice@example.com" {
		t.Fatalf("expected alice's personal tool in admin --all: %s", string(rawAll))
	}

	promArgs, _ := json.Marshal(map[string]any{"id": parsed.Personal[0].ID})
	if _, err := svc.Call(ctx, "ag_admin", "", "_cli_tools_promote", promArgs); err != nil {
		t.Fatalf("admin promote: %v", err)
	}

	// 5. Promoted tool is now org-wide.
	got, err := cliSvc.GetToolByOwnerSlug(ctx, "", "linear-mcp")
	if err != nil || got.Scope() != clis.ScopeOrg {
		t.Fatalf("expected promoted tool in org scope: %+v err=%v", got, err)
	}
}
