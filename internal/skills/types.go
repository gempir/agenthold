// Package skills manages organization-wide global agent skills, browsing the
// skills.sh catalog, inspecting and installing skills from public GitHub
// repositories (and .well-known/skills endpoints), and delivering skills into
// every agent sandbox across all supported harnesses.
package skills

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gempir/agenthold/internal/store/db"
)

const (
	// CanonicalSkillsDir is the home-relative directory where agenthold writes
	// managed skill folders. Per-harness skill directories symlink into it.
	CanonicalSkillsDir = ".agents/skills"

	// ManagedManifestPath tracks skill slugs, file hashes, and symlinks written
	// by agenthold so disabled or removed skills are cleaned up without touching
	// user-authored skills.
	ManagedManifestPath = ".cache/agenthold-skills.json"
)

// Skill source types and size limits.
const (
	SourceManual       = "manual"
	SourceGitHub       = "github"
	SourceSkillsSH     = "skills_sh"
	MaxContentBytes    = 256 << 10
	MaxFileBytes       = 256 << 10
	MaxFilesPerSkill   = 100
	MaxTotalSkillBytes = 2 << 20
	MaxTarballBytes    = 50 << 20
	MaxUnpackedBytes   = 100 << 20
)

// Sentinel errors returned by Service.
var (
	ErrNotFound   = errors.New("skill not found")
	ErrSlugTaken  = errors.New("a skill with that slug already exists")
	ErrValidation = errors.New("invalid skill configuration")
	ErrUpstream   = errors.New("external skill source error")
)

var (
	slugRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	nonSlugRunRe = regexp.MustCompile(`[^a-z0-9_-]+`)
)

// SkillFile is an additional file bundled alongside SKILL.md inside a skill
// directory (for example references/guide.md or scripts/run.sh).
type SkillFile struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Executable bool   `json:"executable,omitempty"`
}

// Skill is the full domain view of a global or agent-scoped skill row.
type Skill struct {
	ID            string      `json:"id"`
	AgentID       string      `json:"agentId,omitempty"`
	Slug          string      `json:"slug"`
	Name          string      `json:"name"`
	Description   string      `json:"description"`
	Content       string      `json:"content"`
	Files         []SkillFile `json:"files"`
	SourceType    string      `json:"sourceType"`
	SourceRepo    string      `json:"sourceRepo,omitempty"`
	SourceRef     string      `json:"sourceRef,omitempty"`
	SourcePath    string      `json:"sourcePath,omitempty"`
	SourceSkillID string      `json:"sourceSkillId,omitempty"`
	SourceURL     string      `json:"sourceUrl,omitempty"`
	Enabled       bool        `json:"enabled"`
	CreatedBy     string      `json:"createdBy,omitempty"`
	CreatedAt     int64       `json:"createdAt"`
	UpdatedAt     int64       `json:"updatedAt"`
}

// DeliveredSkill is a skill materialized into an agent's sandbox, originating
// either from the organization's global skills library or from an enabled tool.
type DeliveredSkill struct {
	Slug        string
	Name        string
	Description string
	Content     string
	Files       []SkillFile
	ToolSlug    string // non-empty when delivered by a CLI/MCP tool
	ToolName    string
	ToolScope   string
}

// SkillInput creates or updates a manual global skill.
type SkillInput struct {
	Slug        string
	Name        string
	Description string
	Content     string
	Files       []SkillFile
	Enabled     *bool
}

// InstallInput installs a skill from skills.sh, GitHub, or .well-known/skills.
type InstallInput struct {
	Source    string
	SkillID   string
	Path      string
	Slug      string
	Overwrite bool
	Enabled   *bool
}

// CatalogSkill represents one entry returned by the skills.sh catalog or search API.
type CatalogSkill struct {
	ID                string `json:"id"`
	Source            string `json:"source"`
	SkillID           string `json:"skillId"`
	Name              string `json:"name"`
	Installs          int64  `json:"installs"`
	IsOfficial        bool   `json:"isOfficial,omitempty"`
	InstallsYesterday int64  `json:"installsYesterday,omitempty"`
	Change            int64  `json:"change,omitempty"`
	URL               string `json:"url"`
}

// CatalogPage is a page of results from browsing or searching skills.sh.
type CatalogPage struct {
	Tab     string         `json:"tab"`
	Query   string         `json:"query,omitempty"`
	Page    int            `json:"page"`
	Total   int            `json:"total"`
	HasMore bool           `json:"hasMore"`
	Skills  []CatalogSkill `json:"skills"`
}

// RemoteSkill is a skill discovered inside a public GitHub repo or well-known source.
type RemoteSkill struct {
	Slug        string      `json:"slug"`
	SkillID     string      `json:"skillId"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Path        string      `json:"path"`
	Content     string      `json:"content"`
	Files       []SkillFile `json:"files"`
	SourceType  string      `json:"sourceType"`
	SourceRepo  string      `json:"sourceRepo"`
	SourceRef   string      `json:"sourceRef,omitempty"`
	SourceURL   string      `json:"sourceUrl,omitempty"`
}

// InspectResult lists every skill discovered in a remote source.
type InspectResult struct {
	Source     string        `json:"source"`
	SourceType string        `json:"sourceType"`
	Repo       string        `json:"repo"`
	Ref        string        `json:"ref,omitempty"`
	Commit     string        `json:"commit,omitempty"`
	SourceURL  string        `json:"sourceUrl,omitempty"`
	Skills     []RemoteSkill `json:"skills"`
}

// FromRow converts a database row into a Skill.
func FromRow(r db.Skill) (Skill, error) {
	files := []SkillFile{}
	if strings.TrimSpace(r.FilesJson) != "" {
		if err := json.Unmarshal([]byte(r.FilesJson), &files); err != nil {
			return Skill{}, fmt.Errorf("decode skill %s files: %w", r.Slug, err)
		}
	}
	return Skill{
		ID:            r.ID,
		Slug:          r.Slug,
		Name:          r.Name,
		Description:   r.Description,
		Content:       r.Content,
		Files:         files,
		SourceType:    r.SourceType,
		SourceRepo:    r.SourceRepo,
		SourceRef:     r.SourceRef,
		SourcePath:    r.SourcePath,
		SourceSkillID: r.SourceSkillID,
		SourceURL:     r.SourceUrl,
		Enabled:       r.Enabled != 0,
		CreatedBy:     r.CreatedBy,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}, nil
}

// FromAgentRow converts an agent_skills database row into a Skill.
func FromAgentRow(r db.AgentSkill) (Skill, error) {
	files := []SkillFile{}
	if strings.TrimSpace(r.FilesJson) != "" {
		if err := json.Unmarshal([]byte(r.FilesJson), &files); err != nil {
			return Skill{}, fmt.Errorf("decode agent skill %s files: %w", r.Slug, err)
		}
	}
	return Skill{
		ID:            r.ID,
		AgentID:       r.AgentID,
		Slug:          r.Slug,
		Name:          r.Name,
		Description:   r.Description,
		Content:       r.Content,
		Files:         files,
		SourceType:    r.SourceType,
		SourceRepo:    r.SourceRepo,
		SourceRef:     r.SourceRef,
		SourcePath:    r.SourcePath,
		SourceSkillID: r.SourceSkillID,
		SourceURL:     r.SourceUrl,
		Enabled:       r.Enabled != 0,
		CreatedBy:     r.CreatedBy,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}, nil
}

// NormalizeSlug turns an arbitrary skill name or folder name into a valid skill slug.
func NormalizeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = nonSlugRunRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if len(s) > 64 {
		s = strings.TrimRight(s[:64], "-_")
	}
	return s
}

// ValidateSlug checks that slug is safe as a directory name across all harnesses.
func ValidateSlug(slug string) error {
	if !slugRe.MatchString(slug) {
		return fmt.Errorf("%w: slug %q must match ^[a-z0-9][a-z0-9_-]{0,63}$", ErrValidation, slug)
	}
	return nil
}

// ValidateSkillFilePath checks that a companion file path is relative, clean,
// and cannot escape the skill directory or overwrite SKILL.md.
func ValidateSkillFilePath(p string) (string, error) {
	if strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return "", fmt.Errorf("%w: invalid file path %q", ErrValidation, p)
	}
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%w: file path %q must be relative", ErrValidation, p)
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("%w: file path %q escapes skill directory", ErrValidation, p)
	}
	if strings.EqualFold(clean, "SKILL.md") {
		return "", fmt.Errorf("%w: SKILL.md belongs in content, not companion files", ErrValidation)
	}
	return clean, nil
}

// ValidateFiles normalizes and validates companion skill files.
func ValidateFiles(content string, files []SkillFile) ([]SkillFile, error) {
	if len(content) > MaxContentBytes {
		return nil, fmt.Errorf("%w: SKILL.md exceeds %d bytes", ErrValidation, MaxContentBytes)
	}
	if !utf8.ValidString(content) {
		return nil, fmt.Errorf("%w: SKILL.md must be valid UTF-8", ErrValidation)
	}
	if len(files) > MaxFilesPerSkill {
		return nil, fmt.Errorf("%w: at most %d companion files are allowed", ErrValidation, MaxFilesPerSkill)
	}
	total := len(content)
	seen := make(map[string]bool, len(files))
	out := make([]SkillFile, 0, len(files))
	for _, f := range files {
		clean, err := ValidateSkillFilePath(f.Path)
		if err != nil {
			return nil, err
		}
		if seen[clean] {
			return nil, fmt.Errorf("%w: duplicate companion file %q", ErrValidation, clean)
		}
		if len(f.Content) > MaxFileBytes {
			return nil, fmt.Errorf("%w: file %q exceeds %d bytes", ErrValidation, clean, MaxFileBytes)
		}
		if !utf8.ValidString(f.Content) {
			return nil, fmt.Errorf("%w: file %q must be valid UTF-8", ErrValidation, clean)
		}
		total += len(f.Content)
		if total > MaxTotalSkillBytes {
			return nil, fmt.Errorf("%w: total skill size exceeds %d bytes", ErrValidation, MaxTotalSkillBytes)
		}
		seen[clean] = true
		out = append(out, SkillFile{
			Path:       clean,
			Content:    f.Content,
			Executable: f.Executable,
		})
	}
	slices.SortFunc(out, func(a, b SkillFile) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// ParseFrontmatter extracts `name` and `description` from a SKILL.md YAML
// frontmatter block if present. It supports single-line values, quoted values,
// and folded/literal multiline blocks (`>`, `>-`, `|`, `|-`).
func ParseFrontmatter(md string) (name, description string, hasFrontmatter bool) {
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---\n") {
		return "", "", false
	}
	rest := norm[4:]
	idx := strings.Index(rest, "\n---")
	if idx < 0 {
		return "", "", false
	}
	after := rest[idx+4:]
	if len(after) > 0 && after[0] != '\n' {
		return "", "", false
	}
	header := rest[:idx]
	lines := strings.Split(header, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if len(line) == 0 || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		if key != "name" && key != "description" {
			continue
		}
		rawVal := strings.TrimSpace(line[colon+1:])
		var val string
		if rawVal == ">" || rawVal == ">-" || rawVal == "|" || rawVal == "|-" {
			var block []string
			for i+1 < len(lines) {
				next := lines[i+1]
				switch {
				case len(next) > 0 && (next[0] == ' ' || next[0] == '\t'):
					block = append(block, strings.TrimSpace(next))
					i++
				case strings.TrimSpace(next) == "":
					block = append(block, "")
					i++
				default:
					goto doneBlock
				}
			}
		doneBlock:
			if strings.HasPrefix(rawVal, ">") {
				val = strings.TrimSpace(strings.Join(block, " "))
			} else {
				val = strings.TrimSpace(strings.Join(block, "\n"))
			}
		} else {
			val = unquoteYAML(rawVal)
		}
		switch key {
		case "name":
			name = val
		case "description":
			description = val
		}
	}
	return name, description, true
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			inner := s[1 : len(s)-1]
			if s[0] == '"' {
				inner = strings.ReplaceAll(inner, `\"`, `"`)
				inner = strings.ReplaceAll(inner, `\\`, `\`)
			} else {
				inner = strings.ReplaceAll(inner, `''`, `'`)
			}
			return inner
		}
	}
	return s
}

func yamlQuote(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// EnsureFrontmatter guarantees that SKILL.md begins with valid YAML frontmatter
// containing name and description so every harness discovers it reliably.
func EnsureFrontmatter(slug, name, description, content string) string {
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	if _, _, ok := ParseFrontmatter(norm); ok {
		return strings.TrimRight(norm, "\n") + "\n"
	}
	fmName := strings.TrimSpace(slug)
	if fmName == "" {
		fmName = NormalizeSlug(name)
	}
	fmDesc := strings.TrimSpace(description)
	if fmDesc == "" {
		fmDesc = strings.TrimSpace(name)
	}
	if fmDesc == "" {
		fmDesc = fmName
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: ")
	b.WriteString(fmName)
	b.WriteByte('\n')
	b.WriteString("description: ")
	b.WriteString(yamlQuote(fmDesc))
	b.WriteByte('\n')
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimLeft(norm, "\n"))
	return strings.TrimRight(b.String(), "\n") + "\n"
}
