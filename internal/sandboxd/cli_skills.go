package sandboxd

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const skillsCLIUsage = `Manage agent skills and global organization skills, browse skills.sh, and install skills from GitHub.

Usage:
  agenthold skills list [--json]                                  List agent, global, and tool-provided skills
  agenthold skills get <slug> [--global]                          Print full JSON + SKILL.md for a skill
  agenthold skills search <query> [--limit N] [--json]            Search skills on skills.sh
  agenthold skills browse [--tab all-time|trending|hot] [--page N] Browse skills.sh leaderboard
  agenthold skills inspect <repo-or-url> [--json]                 Inspect skills in any public GitHub repo
  agenthold skills install <source> [--skill <id>] [--path <p>] [--slug <s>] [--overwrite] [--global]
                                                                  Install a skill into this agent (or globally with --global)
  agenthold skills apply [-f <file.json>|-] [--global]            Create or update a manual skill
  agenthold skills refresh <slug> [--global]                      Re-fetch a skill from its source
  agenthold skills enable <slug> [--global]                       Enable a skill
  agenthold skills disable <slug> [--global]                      Disable a skill
  agenthold skills delete <slug> [--global]                       Delete a skill

Notes:
  - By default, install/apply/refresh/enable/disable/delete operate on this agent's skills.
    Admins may pass --global (or --org) to manage organization-wide global skills.
  - Skills are automatically synced to ~/.agents/skills/<slug>/ and symlinked into
    every harness's skills directory (.claude/skills, .codex/skills, .config/opencode/skills,
    .gemini/config/skills).
`

func skillScopeFlag(global, org bool) string {
	if global || org {
		return "global"
	}
	return "agent"
}

// RunSkillsCLI executes `agenthold skills ...` inside a sandbox over ~/.agenthold/platform.sock.
func RunSkillsCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = io.WriteString(stdout, skillsCLIUsage)
		return nil
	}
	sub := args[0]
	rest := args[1:]

	switch sub {
	case "list":
		fs := flag.NewFlagSet("list", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "output raw JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := callPlatformSocket("_skills_list", nil)
		if err != nil {
			return err
		}
		if *asJSON {
			return printPrettyJSON(stdout, res)
		}
		type skillSummary struct {
			Slug       string `json:"slug"`
			Name       string `json:"name"`
			SourceType string `json:"sourceType"`
			SourceRepo string `json:"sourceRepo"`
			Enabled    bool   `json:"enabled"`
		}
		var parsed struct {
			AgentSkills []skillSummary `json:"agentSkills"`
			Skills      []skillSummary `json:"skills"`
			ToolSkills  []struct {
				ToolSlug string `json:"toolSlug"`
				Slug     string `json:"slug"`
				Name     string `json:"name"`
			} `json:"toolSkills"`
		}
		if err := json.Unmarshal(res, &parsed); err != nil {
			return printPrettyJSON(stdout, res)
		}
		printSkillSection := func(title string, items []skillSummary) {
			if len(items) == 0 {
				return
			}
			_, _ = fmt.Fprintf(stdout, "%s:\n", title)
			for _, sk := range items {
				state := "enabled"
				if !sk.Enabled {
					state = "disabled"
				}
				src := sk.SourceType
				if sk.SourceRepo != "" {
					src += ":" + sk.SourceRepo
				}
				_, _ = fmt.Fprintf(stdout, "  %-28s %-8s %-28s %s\n", sk.Slug, state, src, sk.Name)
			}
		}
		printSkillSection("Agent skills", parsed.AgentSkills)
		printSkillSection("Global skills", parsed.Skills)
		if len(parsed.ToolSkills) > 0 {
			_, _ = fmt.Fprintln(stdout, "Tool-provided skills:")
			for _, ts := range parsed.ToolSkills {
				_, _ = fmt.Fprintf(stdout, "  %-28s tool:%-22s %s\n", ts.Slug, ts.ToolSlug, ts.Name)
			}
		}
		if len(parsed.AgentSkills) == 0 && len(parsed.Skills) == 0 && len(parsed.ToolSkills) == 0 {
			_, _ = fmt.Fprintln(stdout, "No skills installed yet. Run `agenthold skills browse` or `agenthold skills search <query>` to discover skills.")
		}
		return nil

	case "get":
		fs := flag.NewFlagSet("get", flag.ContinueOnError)
		fs.SetOutput(stderr)
		global := fs.Bool("global", false, "fetch global organization skill")
		org := fs.Bool("org", false, "alias for --global")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return errors.New("usage: agenthold skills get <slug> [--global]")
		}
		scope := ""
		if *global || *org {
			scope = "global"
		}
		res, err := callPlatformSocket("_skills_get", map[string]any{"slug": operand, "scope": scope})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "search":
		fs := flag.NewFlagSet("search", flag.ContinueOnError)
		fs.SetOutput(stderr)
		limit := fs.Int("limit", 20, "maximum results")
		asJSON := fs.Bool("json", false, "output raw JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return errors.New("usage: agenthold skills search <query> [--limit N]")
		}
		query := strings.Join(fs.Args(), " ")
		res, err := callPlatformSocket("_skills_catalog", map[string]any{
			"query": query,
			"limit": *limit,
		})
		if err != nil {
			return err
		}
		if *asJSON {
			return printPrettyJSON(stdout, res)
		}
		return printCatalogPage(stdout, res)

	case "browse":
		fs := flag.NewFlagSet("browse", flag.ContinueOnError)
		fs.SetOutput(stderr)
		tab := fs.String("tab", "all-time", "leaderboard tab: all-time, trending, or hot")
		page := fs.Int("page", 0, "0-based page number")
		limit := fs.Int("limit", 25, "maximum results")
		asJSON := fs.Bool("json", false, "output raw JSON")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := callPlatformSocket("_skills_catalog", map[string]any{
			"tab":   *tab,
			"page":  *page,
			"limit": *limit,
		})
		if err != nil {
			return err
		}
		if *asJSON {
			return printPrettyJSON(stdout, res)
		}
		return printCatalogPage(stdout, res)

	case "inspect":
		fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
		fs.SetOutput(stderr)
		asJSON := fs.Bool("json", false, "output raw JSON")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return errors.New("usage: agenthold skills inspect <repo-or-url> [--json]")
		}
		res, err := callPlatformSocket("_skills_inspect", map[string]any{"source": operand})
		if err != nil {
			return err
		}
		if *asJSON {
			return printPrettyJSON(stdout, res)
		}
		var parsed struct {
			Repo   string `json:"repo"`
			Skills []struct {
				Slug        string `json:"slug"`
				SkillID     string `json:"skillId"`
				Path        string `json:"path"`
				Description string `json:"description"`
			} `json:"skills"`
		}
		if err := json.Unmarshal(res, &parsed); err != nil {
			return printPrettyJSON(stdout, res)
		}
		if len(parsed.Skills) == 0 {
			_, _ = fmt.Fprintf(stdout, "No SKILL.md found in %s\n", parsed.Repo)
			return nil
		}
		_, _ = fmt.Fprintf(stdout, "Skills in %s:\n", parsed.Repo)
		for _, sk := range parsed.Skills {
			_, _ = fmt.Fprintf(stdout, "  %-30s %-30s %s\n", sk.SkillID, sk.Path, sk.Description)
		}
		return nil

	case "install":
		fs := flag.NewFlagSet("install", flag.ContinueOnError)
		fs.SetOutput(stderr)
		skillID := fs.String("skill", "", "specific skillId in multi-skill repositories")
		skillPath := fs.String("path", "", "specific directory path inside the repository")
		slug := fs.String("slug", "", "override installed skill slug")
		overwrite := fs.Bool("overwrite", false, "overwrite existing skill with the same slug")
		global := fs.Bool("global", false, "install globally for the organization (admin only)")
		org := fs.Bool("org", false, "alias for --global")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return errors.New("usage: agenthold skills install <source> [--skill <id>] [--path <p>] [--slug <s>] [--overwrite] [--global]")
		}
		res, err := callPlatformSocket("_skills_install", map[string]any{
			"scope":     skillScopeFlag(*global, *org),
			"source":    operand,
			"skillId":   *skillID,
			"path":      *skillPath,
			"slug":      *slug,
			"overwrite": *overwrite,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "apply":
		fs := flag.NewFlagSet("apply", flag.ContinueOnError)
		fs.SetOutput(stderr)
		filePath := fs.String("f", "-", "path to JSON skill definition ('-' for stdin)")
		global := fs.Bool("global", false, "save as global organization skill (admin only)")
		org := fs.Bool("org", false, "alias for --global")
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
			return fmt.Errorf("read skill JSON: %w", err)
		}
		var skillObj map[string]any
		if err := json.Unmarshal(raw, &skillObj); err != nil {
			return fmt.Errorf("parse skill JSON: %w", err)
		}
		res, err := callPlatformSocket("_skills_apply", map[string]any{
			"scope": skillScopeFlag(*global, *org),
			"skill": skillObj,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "refresh":
		fs := flag.NewFlagSet("refresh", flag.ContinueOnError)
		fs.SetOutput(stderr)
		global := fs.Bool("global", false, "refresh global organization skill (admin only)")
		org := fs.Bool("org", false, "alias for --global")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return errors.New("usage: agenthold skills refresh <slug> [--global]")
		}
		res, err := callPlatformSocket("_skills_refresh", map[string]any{
			"scope": skillScopeFlag(*global, *org),
			"slug":  operand,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "enable", "disable":
		fs := flag.NewFlagSet(sub, flag.ContinueOnError)
		fs.SetOutput(stderr)
		global := fs.Bool("global", false, "target global organization skill (admin only)")
		org := fs.Bool("org", false, "alias for --global")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return fmt.Errorf("usage: agenthold skills %s <slug> [--global]", sub)
		}
		res, err := callPlatformSocket("_skills_toggle", map[string]any{
			"scope":   skillScopeFlag(*global, *org),
			"slug":    operand,
			"enabled": sub == "enable",
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "delete":
		fs := flag.NewFlagSet("delete", flag.ContinueOnError)
		fs.SetOutput(stderr)
		global := fs.Bool("global", false, "delete global organization skill (admin only)")
		org := fs.Bool("org", false, "alias for --global")
		operand, err := parseOperand(fs, rest)
		if err != nil {
			return err
		}
		if operand == "" {
			return errors.New("usage: agenthold skills delete <slug> [--global]")
		}
		res, err := callPlatformSocket("_skills_delete", map[string]any{
			"scope": skillScopeFlag(*global, *org),
			"slug":  operand,
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	default:
		return fmt.Errorf("unknown subcommand %q; run `agenthold skills --help`", sub)
	}
}

func printCatalogPage(w io.Writer, raw json.RawMessage) error {
	var parsed struct {
		Tab    string `json:"tab"`
		Query  string `json:"query"`
		Skills []struct {
			Source   string `json:"source"`
			SkillID  string `json:"skillId"`
			Name     string `json:"name"`
			Installs int64  `json:"installs"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return printPrettyJSON(w, raw)
	}
	if len(parsed.Skills) == 0 {
		_, _ = fmt.Fprintln(w, "No matching skills found on skills.sh.")
		return nil
	}
	for _, sk := range parsed.Skills {
		_, _ = fmt.Fprintf(w, "  %-32s %-34s %d installs\n", sk.SkillID, sk.Source, sk.Installs)
	}
	return nil
}

// parseOperand accepts flags on either side of a single slug or source.
func parseOperand(fs *flag.FlagSet, args []string) (string, error) {
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() == 0 {
		return "", nil
	}
	operand := fs.Arg(0)
	if fs.NArg() > 1 {
		tail := fs.Args()[1:]
		consumed := len(args) - fs.NArg()
		if consumed > 0 && args[consumed-1] == "--" {
			return "", nil
		}
		if err := fs.Parse(tail); err != nil {
			return "", err
		}
		if fs.NArg() != 0 {
			return "", nil
		}
	}
	return operand, nil
}
