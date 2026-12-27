package sandboxd

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Loopback address where sandboxd serves the platform MCP server over
// Streamable HTTP inside a microVM, eliminating a separate `sandboxd mcp`
// Go process (~18 MiB RSS) per harness session for HTTP-capable harnesses.
const (
	MCPHTTPAddr = "127.0.0.1:41937"
	MCPHTTPURL  = "http://127.0.0.1:41937/mcp"
)

type mcpCallFunc func(ctx context.Context, tool string, args json.RawMessage) (json.RawMessage, error)

type mcpRPCMessage struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// dispatchMCP handles one JSON-RPC 2.0 MCP message and returns the response
// object (nil for notifications that expect no reply).
func dispatchMCP(ctx context.Context, call mcpCallFunc, home string, msg mcpRPCMessage) map[string]any {
	if len(msg.ID) == 0 {
		return nil // notification (initialized, cancelled, ...)
	}
	okReply := func(result any) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}
	}
	errReply := func(code int, m string) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": code, "message": m}}
	}
	switch msg.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		return okReply(map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "agenthold", "version": "1"},
			"instructions":    "Manage your own threads, workflows and machine, and work with other agents your owner can access.",
		})
	case "ping":
		return okReply(map[string]any{})
	case "tools/list":
		res, err := call(ctx, "_list_tools", nil)
		if err != nil {
			return errReply(-32603, err.Error())
		}
		var tools any
		_ = json.Unmarshal(res, &tools)
		return okReply(map[string]any{"tools": tools})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return errReply(-32602, "invalid params")
		}
		res, err := call(ctx, p.Name, p.Arguments)
		if err != nil {
			return okReply(map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": err.Error()}}})
		}
		if blocks, ok := mcpContent(res, home); ok {
			return okReply(map[string]any{"content": blocks})
		}
		var text string
		if json.Unmarshal(res, &text) != nil {
			text = string(res)
		}
		return okReply(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
	default:
		return errReply(-32601, "method not found")
	}
}

// serveMCPHTTP serves the platform MCP server over Streamable HTTP on addr
// (loopback only) inside the sandbox, sharing sandboxd's own process instead
// of spawning a separate `sandboxd mcp` Go runtime per session.
func (d *Daemon) serveMCPHTTP(ctx context.Context, addr string) {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		d.log.Warn("mcp http listener", "addr", addr, "err", err)
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", d.handleMCPHTTP)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && ctx.Err() == nil {
		d.log.Warn("mcp http server", "err", err)
	}
}

func (d *Daemon) handleMCPHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		w.WriteHeader(http.StatusOK)
		return
	case http.MethodGet:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	case http.MethodPost:
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	var msg mcpRPCMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	sessionID := r.Header.Get("X-Agenthold-Session")
	call := func(ctx context.Context, tool string, args json.RawMessage) (json.RawMessage, error) {
		res := d.platformCall(ctx, PlatformRequest{Tool: tool, Session: sessionID, Args: args})
		if res.Error != "" {
			return nil, errors.New(res.Error)
		}
		return res.Result, nil
	}
	resp := dispatchMCP(r.Context(), call, d.acct.home, msg)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// ServeMCP runs the platform MCP server on stdio ("sandboxd mcp"). Harnesses
// that do not support HTTP MCP start it per session; it forwards tool calls
// through the platform socket of the sandbox's sandboxd to the agenthold server.
func ServeMCP(in io.Reader, out io.Writer) error {
	session := os.Getenv("AGENTHOLD_SESSION")
	home, _ := os.UserHomeDir()
	if h := os.Getenv("HOME"); h != "" {
		home = h
	}
	sock := filepath.Join(home, PlatformSocket)
	if s := os.Getenv("AGENTHOLD_PLATFORM_SOCKET"); s != "" {
		sock = s
	}

	call := func(ctx context.Context, tool string, args json.RawMessage) (json.RawMessage, error) {
		var d net.Dialer
		c, err := d.DialContext(ctx, "unix", sock)
		if err != nil {
			return nil, fmt.Errorf("agenthold platform unavailable: %w", err)
		}
		defer c.Close()
		if err := json.NewEncoder(c).Encode(PlatformRequest{Tool: tool, Session: session, Args: args}); err != nil {
			return nil, err
		}
		var res PlatformResponse
		dec := json.NewDecoder(c)
		if err := dec.Decode(&res); err != nil {
			return nil, err
		}
		if res.Error != "" {
			return nil, errors.New(res.Error)
		}
		return res.Result, nil
	}

	enc := json.NewEncoder(out)
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 16<<20)
	for sc.Scan() {
		var msg mcpRPCMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		if resp := dispatchMCP(context.Background(), call, home, msg); resp != nil {
			_ = enc.Encode(resp)
		}
	}
	return sc.Err()
}

// mcpMaxImage bounds an image file inlined into a tool result.
const mcpMaxImage = 8 << 20

// mcpContent turns a result of the form {"mcpContent": [blocks]} into MCP
// content blocks. An image block naming a file (below the screenshots
// directory of the home) is read and inlined here, in the sandbox.
func mcpContent(res json.RawMessage, home string) ([]any, bool) {
	var r struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			File     string `json:"file"`
		} `json:"mcpContent"`
	}
	if len(res) == 0 || res[0] != '{' || json.Unmarshal(res, &r) != nil || len(r.Content) == 0 {
		return nil, false
	}
	dir := filepath.Join(home, ScreenshotDir) + string(filepath.Separator)
	out := make([]any, 0, len(r.Content))
	for _, b := range r.Content {
		switch b.Type {
		case "text":
			out = append(out, map[string]any{"type": "text", "text": b.Text})
		case "image":
			data := b.Data
			if b.File != "" {
				f := filepath.Clean(b.File)
				fi, err := os.Stat(f)
				if !strings.HasPrefix(f, dir) || err != nil || fi.Size() > mcpMaxImage {
					continue
				}
				raw, err := os.ReadFile(f)
				if err != nil {
					continue
				}
				data = base64.StdEncoding.EncodeToString(raw)
			}
			if data != "" {
				out = append(out, map[string]any{"type": "image", "data": data, "mimeType": b.MimeType})
			}
		}
	}
	return out, len(out) > 0
}
