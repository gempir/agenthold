package sandboxd

import (
	"bytes"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunToolsCLI(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "platform.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()

	var seen []PlatformRequest
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				var req PlatformRequest
				if err := json.NewDecoder(conn).Decode(&req); err != nil {
					return
				}
				seen = append(seen, req)
				var res any
				switch req.Tool {
				case "_cli_tools_schema":
					res = "schema-doc"
				case "_cli_tools_apply":
					res = map[string]any{"action": "created", "scope": "personal"}
				case "_cli_tools_list":
					res = map[string]any{
						"isAdmin": false,
						"org":     []any{},
						"personal": []map[string]any{
							{"id": "cli_1", "slug": "linear", "name": "Linear MCP", "hasMcp": true, "enabled": true, "userEnabled": true, "connected": true},
						},
					}
				default:
					res = map[string]any{"ok": true}
				}
				raw, _ := json.Marshal(res)
				_ = json.NewEncoder(conn).Encode(PlatformResponse{Result: raw})
			}(c)
		}
	}()

	t.Setenv("AGENTHOLD_PLATFORM_SOCKET", sock)

	var out, errBuf bytes.Buffer
	if err := RunToolsCLI([]string{"schema"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if !strings.Contains(out.String(), "schema-doc") {
		t.Fatalf("unexpected schema output: %q", out.String())
	}

	out.Reset()
	payload := `{"slug":"linear","name":"Linear MCP","config":{"auth":{"mode":"none"}}}`
	if err := RunToolsCLI([]string{"apply", "-f", "-"}, strings.NewReader(payload), &out, &errBuf); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(out.String(), `"action": "created"`) {
		t.Fatalf("unexpected apply output: %q", out.String())
	}

	out.Reset()
	if err := RunToolsCLI([]string{"list"}, strings.NewReader(""), &out, &errBuf); err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(out.String(), "linear") || !strings.Contains(out.String(), "MCP") {
		t.Fatalf("unexpected list output: %q", out.String())
	}
}
