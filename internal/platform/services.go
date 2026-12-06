package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/services"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

const keepAlive = "Background processes you start from a turn (with & or nohup) are stopped when your harness ends, " +
	"so a dev server started that way dies. "

// serviceTools act on services of the calling agent's own machine.
var serviceTools = []map[string]any{
	{
		"name": "start_service",
		"description": keepAlive + "A service is how to keep something running: agenthold supervises it in your machine " +
			"(restarts it when it exits, keeps its logs) independent of your turns, until you stop it or the machine sleeps; " +
			"it starts again when the machine boots. start_service creates or updates the service and starts it " +
			"(restarts it if it runs). The command runs with sh -lc as your user in workdir. Pair it with expose_port to " +
			"get a URL for a dev server. Use service_logs to see its output.",
		"inputSchema": map[string]any{
			"type": "object", "required": []string{"name", "command"},
			"properties": map[string]any{
				"name":    map[string]any{"type": "string", "description": "Lowercase letters, digits and hyphens, up to 40."},
				"command": map[string]any{"type": "string", "description": "Shell command, for example \"bun run dev --port 5173\"."},
				"workdir": map[string]any{"type": "string", "description": "Directory relative to your home (default: home)."},
				"env":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
			},
		},
	},
	{
		"name":        "stop_service",
		"description": "Stop a service of your machine (and everything it started). It stays defined; start_service starts it again.",
		"inputSchema": map[string]any{
			"type": "object", "required": []string{"name"},
			"properties": map[string]any{"name": map[string]any{"type": "string"}},
		},
	},
	{
		"name":        "list_services",
		"description": "List the services of your machine with their state (running, backoff, stopped, failed), restarts and last exit.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
	},
	{
		"name":        "service_logs",
		"description": "Show the last lines of a service's output (stdout and stderr). Lines starting with \"agenthold:\" come from the supervisor.",
		"inputSchema": map[string]any{
			"type": "object", "required": []string{"name"},
			"properties": map[string]any{
				"name":  map[string]any{"type": "string"},
				"lines": map[string]any{"type": "integer", "description": "Default 100, at most 1000."},
			},
		},
	},
}

// toolArgs are the arguments of every platform tool.
type toolArgs struct {
	Agent    string            `json:"agent"`
	Text     string            `json:"text"`
	Port     int               `json:"port"`
	Name     string            `json:"name"`
	Access   string            `json:"access"`
	Command  string            `json:"command"`
	Workdir  string            `json:"workdir"`
	Env      map[string]string `json:"env"`
	Lines    int               `json:"lines"`
	ThreadID string            `json:"thread_id"`
	// IncludeSettled: list_threads also lists settled threads.
	IncludeSettled bool `json:"include_settled"`
	// read_thread pagination & item lookup.
	Seq      int64 `json:"seq"`
	AfterSeq int64 `json:"after_seq"`
	Limit    int   `json:"limit"`
	MaxChars int   `json:"max_chars"`
	Offset   int   `json:"offset"`
}

func (p *Service) agentAudit(ctx context.Context, caller db.Agent, machineID, action, target string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	details["fromAgent"], details["fromAgentId"] = caller.Name, caller.ID
	p.Audit.Record(ctx, audit.Entry{AgentID: machineID, UserID: caller.OwnerID, Action: action, Target: target, Details: details})
}

func describeStates(sts []tunnel.ServiceState, name string) string {
	for _, st := range sts {
		if st.Name == name {
			return describeState(st)
		}
	}
	return "defined (the machine starts it when it boots)"
}

func describeState(st tunnel.ServiceState) string {
	out := st.State
	if st.Pid != 0 {
		out += fmt.Sprintf(", pid %d", st.Pid)
	}
	if st.Restarts > 0 {
		out += fmt.Sprintf(", %d restarts", st.Restarts)
	}
	switch {
	case st.Signal != "":
		out += ", last ended by signal " + st.Signal
	case st.ExitCode != nil && st.State != tunnel.ServiceRunning:
		out += fmt.Sprintf(", last exit code %d", *st.ExitCode)
	}
	if st.Error != "" {
		out += ": " + st.Error
	}
	return out
}

func (p *Service) startService(ctx context.Context, caller db.Agent, in toolArgs) (string, error) {
	spec := services.Spec{Name: in.Name, Command: in.Command, Workdir: in.Workdir, Env: in.Env, Enabled: true}
	changed, sts, err := p.Services.Put(ctx, caller.ID, spec)
	if err != nil {
		return "", err
	}
	if !changed {
		if sts, err = p.Services.Restart(ctx, caller.ID, in.Name); err != nil {
			return "", err
		}
	}
	p.agentAudit(ctx, caller, caller.ID, audit.ServicePut, in.Name, map[string]any{"command": in.Command, "workdir": in.Workdir})
	return fmt.Sprintf("Service %s: %s. It keeps running across your turns; see service_logs for its output.", in.Name, describeStates(sts, in.Name)), nil
}

func (p *Service) stopService(ctx context.Context, caller db.Agent, name string) (string, error) {
	if _, err := p.Services.SetEnabled(ctx, caller.ID, name, false); err != nil {
		return "", err
	}
	p.agentAudit(ctx, caller, caller.ID, audit.ServiceStop, name, nil)
	return fmt.Sprintf("Service %s is stopped.", name), nil
}

type serviceInfo struct {
	Name    string `json:"name"`
	Command string `json:"command"`
	Workdir string `json:"workdir,omitempty"`
	Enabled bool   `json:"enabled"`
	Status  string `json:"status"`
}

func (p *Service) listServices(ctx context.Context, caller db.Agent) (string, error) {
	rows, err := p.Services.List(ctx, caller.ID)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "No services are defined. Use start_service to keep a process running.", nil
	}
	live, _, err := p.Services.Status(ctx, caller.ID)
	if err != nil {
		return "", err
	}
	out := make([]serviceInfo, 0, len(rows))
	for _, r := range rows {
		s := services.SpecOf(r)
		info := serviceInfo{Name: s.Name, Command: s.Command, Workdir: s.Workdir, Enabled: s.Enabled, Status: "not running"}
		if st, ok := live[s.Name]; ok {
			info.Status = describeState(st)
		}
		out = append(out, info)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return string(b), nil
}

func logLines(n int) int {
	if n <= 0 {
		return 100
	}
	return min(n, 1000)
}

func (p *Service) serviceLogs(ctx context.Context, machineID, name string, lines int) (string, error) {
	var buf bytes.Buffer
	if err := p.Services.Logs(ctx, machineID, name, logLines(lines), false, &buf); err != nil {
		return "", err
	}
	if buf.Len() == 0 {
		return "(no output yet)", nil
	}
	// The reply is one tunnel frame back to the guest: keep the end.
	if b := buf.Bytes(); len(b) > maxToolLog {
		b = b[len(b)-maxToolLog:]
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
		return "(earlier output cut)\n" + string(b), nil
	}
	return buf.String(), nil
}

// maxToolLog bounds the log text a tool returns.
const maxToolLog = 128 << 10
