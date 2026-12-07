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

const skillsCLIUsage = `Manage global organization skills, browse skills.sh, and install skills from GitHub.

Usage:
  agenthold skills list [--json]                                  List global and tool-provided skills
  agenthold skills get <slug>                                     Print full JSON + SKILL.md for a skill
  agenthold skills search <query> [--limit N] [--json]            Search skills on skills.sh
  agenthold skills browse [--tab all-time|trending|hot] [--page N] Browse skills.sh leaderboard
  agenthold skills inspect <repo-or-url> [--json]                 Inspect skills in any public GitHub repo
  agenthold skills install <source> [--skill <id>] [--path <p>] [--slug <s>] [--overwrite]
                                                                  Install a global skill from skills.sh or GitHub (admin)
  agenthold skills apply [-f <file.json>|-]                       Create or update a manual global skill (admin)
  agenthold skills refresh <slug>                                 Re-fetch a global skill from its source (admin)
  agenthold skills enable <slug>                                  Enable a global skill (admin)
  agenthold skills disable <slug>                                 Disable a global skill (admin)
  agenthold skills delete <slug>                                  Delete a global skill (admin)

Notes:
  - Global skills are automatically synced to ~/.agents/skills/<slug>/ and symlinked into
    every harness's skills directory (.claude/skills, .codex/skills, .config/opencode/skills,
    .gemini/config/skills).
  - Individual CLI/MCP tools can also install an optional skill via config.skill in
    ` + "`agenthold tools apply`" + `.
`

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
		var parsed struct {
			Skills []struct {
				Slug        string `json:"slug"`
				Name        string `json:"name"`
				Description string `json:"description"`
				SourceType  string `json:"sourceType"`
				SourceRepo  string `json:"sourceRepo"`
				Enabled     bool   `json:"enabled"`
			} `json:"skills"`
			ToolSkills []struct {
				ToolSlug    string `json:"toolSlug"`
				Slug        string `json:"slug"`
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"toolSkills"`
		}
		if err := json.Unmarshal(res, &parsed); err != nil {
			return printPrettyJSON(stdout, res)
		}
		if len(parsed.Skills) > 0 {
			_, _ = fmt.Fprintln(stdout, "Global skills:")
			for _, sk := range parsed.Skills {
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
		if len(parsed.ToolSkills) > 0 {
			_, _ = fmt.Fprintln(stdout, "Tool-provided skills:")
			for _, ts := range parsed.ToolSkills {
				_, _ = fmt.Fprintf(stdout, "  %-28s tool:%-22s %s\n", ts.Slug, ts.ToolSlug, ts.Name)
			}
		}
		if len(parsed.Skills) == 0 && len(parsed.ToolSkills) == 0 {
			_, _ = fmt.Fprintln(stdout, "No skills installed yet. Run `agenthold skills browse` or `agenthold skills search <query>` to discover skills.")
		}
		return nil

	case "get":
		if len(rest) != 1 {
			return errors.New("usage: agenthold skills get <slug>")
		}
		res, err := callPlatformSocket("_skills_get", map[string]any{"slug": rest[0]})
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
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: agenthold skills inspect <repo-or-url> [--json]")
		}
		res, err := callPlatformSocket("_skills_inspect", map[string]any{"source": fs.Arg(0)})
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
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: agenthold skills install <source> [--skill <id>] [--path <p>] [--slug <s>] [--overwrite]")
		}
		res, err := callPlatformSocket("_skills_install", map[string]any{
			"source":    fs.Arg(0),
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
		res, err := callPlatformSocket("_skills_apply", map[string]any{"skill": skillObj})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "refresh":
		if len(rest) != 1 {
			return errors.New("usage: agenthold skills refresh <slug>")
		}
		res, err := callPlatformSocket("_skills_refresh", map[string]any{"slug": rest[0]})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "enable", "disable":
		if len(rest) != 1 {
			return fmt.Errorf("usage: agenthold skills %s <slug>", sub)
		}
		res, err := callPlatformSocket("_skills_toggle", map[string]any{
			"slug":    rest[0],
			"enabled": sub == "enable",
		})
		if err != nil {
			return err
		}
		return printPrettyJSON(stdout, res)

	case "delete":
		if len(rest) != 1 {
			return errors.New("usage: agenthold skills delete <slug>")
		}
		res, err := callPlatformSocket("_skills_delete", map[string]any{"slug": rest[0]})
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
