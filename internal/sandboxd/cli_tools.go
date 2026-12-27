package sandboxd

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
)

func platformSocketPath() string {
	if s := os.Getenv("AGENTHOLD_PLATFORM_SOCKET"); s != "" {
		return s
	}
	home, _ := os.UserHomeDir()
	if h := os.Getenv("HOME"); h != "" {
		home = h
	}
	return filepath.Join(home, PlatformSocket)
}

func callPlatformSocket(tool string, args any) (json.RawMessage, error) {
	var rawArgs json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return nil, err
		}
		rawArgs = b
	}
	var d net.Dialer
	c, err := d.DialContext(context.Background(), "unix", platformSocketPath())
	if err != nil {
		return nil, fmt.Errorf("agenthold platform socket unavailable (%s): %w", platformSocketPath(), err)
	}
	defer c.Close()
	if err := json.NewEncoder(c).Encode(PlatformRequest{
		Tool:    tool,
		Session: os.Getenv("AGENTHOLD_SESSION"),
		Args:    rawArgs,
	}); err != nil {
		return nil, err
	}
	var res PlatformResponse
	if err := json.NewDecoder(c).Decode(&res); err != nil {
		return nil, err
	}
	if res.Error != "" {
		return nil, errors.New(res.Error)
	}
	return res.Result, nil
}

const toolsCLIUsage = `Manage personal and organization CLI tools and MCP servers.

Usage:
  agenthold tools list [--all] [--json]            List configured CLIs and MCP servers
  agenthold tools get <slug> [--org]               Print full JSON config for one tool
  agenthold tools presets [--id <preset>]          Show starter CLI & MCP templates
  agenthold tools schema                           Print the JSON schema and notes
  agenthold tools apply [-f <file.json>|-] [--org] Create or update a tool from JSON
  agenthold tools delete <slug> [--org]            Delete a tool
  agenthold tools enable <slug> [--org]            Enable a tool for your agents
  agenthold tools disable <slug> [--org]           Disable a tool for your agents
  agenthold tools promote <id> [--slug <new>]      Promote a personal tool to org-wide (admin)
  agenthold tools layer status                     Show shared org CLI layer status (admin)
  agenthold tools layer build                      Rebuild the shared org CLI layer (admin)
  agenthold tools layer log [build-id]             Print build log for the org CLI layer (admin)

Notes:
  - By default, apply/delete operate on your owner's personal tools (affecting only
    your owner's agents). Admins may pass --org for organization-wide tools.
  - Secrets (API tokens, OAuth client secrets) are never set here; after configuring
    a tool, ask the user to connect credentials in Settings -> Tools.
`

// RunToolsCLI executes `agenthold tools ...` inside a sandbox, talking to the
// server over ~/.agenthold/platform.sock without exposing extra MCP tools.
func RunToolsCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = io.WriteString(stdout, toolsCLIUsage)
		return nil
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "schema":
		res, err := callPlatformSocket("_cli_tools_schema", nil)
		if err != nil {
			return err
		}
		var s string
		if json.Unmarshal(res, &s) == nil {
			_, _ = fmt.Fprintln(stdout, s)
			return nil
		}
		_, _ = fmt.Fprintln(stdout, string(res))
		return nil

	case "presets":
		fs := flag.NewFlagSet("presets", flag.ContinueOnError)
		fs.SetOutput(stderr)
		presetID := fs.String("id", "", "preset id or slug")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := callPlatformSocket("_cli_tools_presets", map[string]any{"presetId": *presetID})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "list":
		fs := flag.NewFlagSet("list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		all := fs.Bool("all", false, "include all users' personal tools (admin)")
		asJSON := fs.Bool("json", false, "output raw JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := callPlatformSocket("_cli_tools_list", map[string]any{"all": *all})
		if err != nil {
			return err
		}
		if *asJSON {
			return printPrettyJSON(stdout, res)
		}
		var parsed struct {
			IsAdmin  bool `json:"isAdmin"`
			Org      []cliToolListItem
			Personal []cliToolListItem
		}
		if err := json.Unmarshal(res, &parsed); err != nil {
			return printPrettyJSON(stdout, res)
		}
		printToolListSection(stdout, "Personal tools", parsed.Personal)
		printToolListSection(stdout, "Organization tools", parsed.Org)
		if len(parsed.Personal) == 0 && len(parsed.Org) == 0 {
			_, _ = fmt.Fprintln(stdout, "No tools configured yet. Run `agenthold tools presets` or `agenthold tools schema` to get started.")
		}
		return nil

	case "get":
		fs := flag.NewFlagSet("get", flag.ContinueOnError)
		fs.SetOutput(stderr)
		org := fs.Bool("org", false, "fetch organization-wide tool")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return errors.New("usage: agenthold tools get <slug> [--org]")
		}
		scope := ""
		if *org {
			scope = "org"
		}
		res, err := callPlatformSocket("_cli_tools_get", map[string]any{"slug": operand, "scope": scope})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "apply":
		fs := flag.NewFlagSet("apply", flag.ContinueOnError)
		fs.SetOutput(stderr)
		filePath := fs.String("f", "-", "path to JSON tool definition ('-' for stdin)")
		org := fs.Bool("org", false, "save as organization-wide tool (admin only)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		var raw []byte
		var err error
		if *filePath == "" || *filePath == "-" {
			raw, err = io.ReadAll(io.LimitReader(stdin, 2<<20))
		} else {
			raw, err = os.ReadFile(*filePath)
		}
		if err != nil {
			return fmt.Errorf("read tool JSON: %w", err)
		}
		var toolObj map[string]any
		if err := json.Unmarshal(raw, &toolObj); err != nil {
			return fmt.Errorf("parse tool JSON: %w", err)
		}
		scope := "personal"
		if *org {
			scope = "org"
		}
		res, err := callPlatformSocket("_cli_tools_apply", map[string]any{
			"scope": scope,
			"tool":  toolObj,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "delete":
		fs := flag.NewFlagSet("delete", flag.ContinueOnError)
		fs.SetOutput(stderr)
		org := fs.Bool("org", false, "delete organization-wide tool (admin only)")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return errors.New("usage: agenthold tools delete <slug> [--org]")
		}
		scope := "personal"
		if *org {
			scope = "org"
		}
		res, err := callPlatformSocket("_cli_tools_delete", map[string]any{"slug": operand, "scope": scope})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "enable", "disable":
		fs := flag.NewFlagSet(sub, flag.ContinueOnError)
		fs.SetOutput(stderr)
		org := fs.Bool("org", false, "target organization-wide tool")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return fmt.Errorf("usage: agenthold tools %s <slug> [--org]", sub)
		}
		scope := ""
		if *org {
			scope = "org"
		}
		res, err := callPlatformSocket("_cli_tools_toggle", map[string]any{
			"slug":    operand,
			"scope":   scope,
			"enabled": sub == "enable",
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "promote":
		fs := flag.NewFlagSet("promote", flag.ContinueOnError)
		fs.SetOutput(stderr)
		newSlug := fs.String("slug", "", "optional new slug for the org tool")
		rolesCSV := fs.String("roles", "", "comma-separated allowed roles (admin,user)")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return errors.New("usage: agenthold tools promote <tool-id> [--slug <new>] [--roles admin,user]")
		}
		var roles []string
		if strings.TrimSpace(*rolesCSV) != "" {
			for _, r := range strings.Split(*rolesCSV, ",") {
				if r = strings.TrimSpace(r); r != "" {
					roles = append(roles, r)
				}
			}
		}
		res, err := callPlatformSocket("_cli_tools_promote", map[string]any{
			"id":           operand,
			"newSlug":      *newSlug,
			"allowedRoles": roles,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "layer":
		if len(rest) == 0 {
			return errors.New("usage: agenthold tools layer <status|build|log> [build-id]")
		}
		switch rest[0] {
		case "status":
			res, err := callPlatformSocket("_cli_tools_layer_status", nil)
			if err != nil {
				return err
			}
			return printPrettyJSON(stdout, res)
		case "build":
			res, err := callPlatformSocket("_cli_tools_layer_build", nil)
			if err != nil {
				return err
			}
			return printPrettyJSON(stdout, res)
		case "log":
			buildID := ""
			if len(rest) > 1 {
				buildID = rest[1]
			}
			res, err := callPlatformSocket("_cli_tools_layer_log", map[string]any{"buildId": buildID})
			if err != nil {
				return err
			}
			var parsed struct {
				ID       string `json:"id"`
				Revision int64  `json:"revision"`
				Arch     string `json:"arch"`
				Status   string `json:"status"`
				Error    string `json:"error"`
				Log      string `json:"log"`
			}
			if err := json.Unmarshal(res, &parsed); err != nil {
				return printPrettyJSON(stdout, res)
			}
			_, _ = fmt.Fprintf(stdout, "Build %s (rev %d, %s): %s\n", parsed.ID, parsed.Revision, parsed.Arch, parsed.Status)
			if parsed.Error != "" {
				_, _ = fmt.Fprintf(stdout, "Error: %s\n", parsed.Error)
			}
			if parsed.Log != "" {
				_, _ = fmt.Fprintln(stdout, "---")
				_, _ = fmt.Fprintln(stdout, parsed.Log)
			}
			return nil
		default:
			return fmt.Errorf("unknown layer subcommand %q (use status, build, or log)", rest[0])
		}

	default:
		return fmt.Errorf("unknown subcommand %q; run `agenthold tools --help`", sub)
	}
}

type cliToolListItem struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	OwnerEmail  string `json:"ownerEmail"`
	HasMCP      bool   `json:"hasMcp"`
	Enabled     bool   `json:"enabled"`
	UserEnabled bool   `json:"userEnabled"`
	Connected   bool   `json:"connected"`
	AuthSource  string `json:"authSource"`
	Config      struct {
		Auth struct {
			Mode string `json:"mode"`
		} `json:"auth"`
	} `json:"config"`
}

func printToolListSection(w io.Writer, title string, items []cliToolListItem) {
	if len(items) == 0 {
		return
	}
	_, _ = fmt.Fprintf(w, "%s:\n", title)
	for _, it := range items {
		kind := "CLI"
		if it.HasMCP {
			kind = "MCP"
		}
		state := "enabled"
		if !it.UserEnabled {
			state = "disabled"
		}
		auth := it.Config.Auth.Mode
		if auth == "" {
			auth = "none"
		}
		if auth != "none" {
			if it.Connected {
				auth += " (connected)"
			} else {
				auth += " (not connected)"
			}
		}
		owner := ""
		if it.OwnerEmail != "" {
			owner = " [" + it.OwnerEmail + "]"
		}
		_, _ = fmt.Fprintf(w, "  %-20s %-4s %-9s %-24s %s (%s)%s\n", it.Slug, kind, state, auth, it.Name, it.ID, owner)
	}
}

func printPrettyJSON(w io.Writer, raw json.RawMessage) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		_, err = fmt.Fprintln(w, string(raw))
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}
