// Package memory manages persistent project and agent memories.
//
// Project memories are shared by default across all users and agents working on
// the same project or any project referencing the same normalized git
// repository URL. Agent memories belong to a single agent and can be imported
// from one agent to another.
//
// Memories are indexed into MEMORY.md alongside AGENTS.md (referenced via
// @MEMORY.md) so every harness sees relevant entries at thread start without
// needing to remember to search first.
package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/guide"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
)

// Scopes.
const (
	ScopeProject = "project"
	ScopeAgent   = "agent"
)

// FileName is the generated memory index file written alongside AGENTS.md.
const FileName = "MEMORY.md"

// Limits.
const (
	MaxTitleLen       = 200
	MaxContentLen     = 20000
	MaxTags           = 12
	MaxTagLen         = 40
	IndexProjectLimit = 30
	IndexAgentLimit   = 20
	DefaultSearchMax  = 20
	MaxSearchLimit    = 50
)

// Import modes when copying memories from one agent to another.
const (
	ImportModeSkip      = "skip"
	ImportModeOverwrite = "overwrite"
	ImportModeDuplicate = "duplicate"
)

// ErrInvalid is returned for invalid memory inputs.
var ErrInvalid = errors.New("invalid memory")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Service manages project and agent memories.
type Service struct {
	Store *store.Store
	Log   *slog.Logger
	Now   func() time.Time
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// RepoKey normalizes a git repository URL into a canonical host/path key so
// different users cloning the same repo over HTTPS or SSH share project
// memories automatically. Returns "" when rawURL cannot be normalized.
func RepoKey(rawURL string) string {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return ""
	}
	var host, p string
	// Handle SCP-like syntax: git@github.com:org/repo.git
	if !strings.Contains(raw, "://") {
		if at := strings.IndexByte(raw, '@'); at >= 0 {
			raw = raw[at+1:]
		}
		colon := strings.IndexByte(raw, ':')
		slash := strings.IndexByte(raw, '/')
		if colon > 0 && (slash < 0 || colon < slash) {
			host = raw[:colon]
			p = raw[colon+1:]
		} else {
			u, err := url.Parse("https://" + raw)
			if err != nil {
				return ""
			}
			host, p = u.Host, u.Path
		}
	} else {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		host, p = u.Host, u.Path
	}
	host = strings.ToLower(strings.TrimSpace(host))
	// Strip standard ports so ssh://git@host:22/a/b matches https://host/a/b.
	for _, port := range []string{":22", ":80", ":443"} {
		host = strings.TrimSuffix(host, port)
	}
	p = strings.Trim(strings.TrimSpace(p), "/")
	p = strings.TrimSuffix(p, ".git")
	p = strings.TrimSuffix(p, "/")
	p = strings.ToLower(p)
	if host == "" || p == "" {
		return ""
	}
	return host + "/" + p
}

// NormalizeTags cleans, deduplicates and serializes tags into a comma-separated string.
func NormalizeTags(tags []string) (string, error) {
	seen := map[string]bool{}
	var out []string
	for _, raw := range tags {
		for _, part := range strings.Split(raw, ",") {
			t := strings.ToLower(strings.TrimSpace(part))
			t = strings.Join(strings.Fields(t), "-")
			if t == "" {
				continue
			}
			if len([]rune(t)) > MaxTagLen {
				return "", invalid("tag %q is too long (max %d characters)", t, MaxTagLen)
			}
			if seen[t] {
				continue
			}
			seen[t] = true
			out = append(out, t)
			if len(out) > MaxTags {
				return "", invalid("at most %d tags are allowed", MaxTags)
			}
		}
	}
	return strings.Join(out, ","), nil
}

// SplitTags returns the tags of a stored comma-separated string.
func SplitTags(s string) []string {
	if strings.TrimSpace(s) == "" {
		return []string{}
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// Summary produces a single-line preview of content, truncated to maxRunes.
func Summary(content string, maxRunes int) string {
	var line string
	for _, l := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "```") {
			continue
		}
		l = strings.TrimLeft(l, "#*-•> ")
		l = strings.TrimSpace(l)
		if l != "" {
			line = l
			break
		}
	}
	line = strings.Join(strings.Fields(line), " ")
	r := []rune(line)
	if maxRunes > 0 && len(r) > maxRunes {
		return string(r[:maxRunes-1]) + "…"
	}
	return line
}

func validateFields(title, content string, tags []string) (string, string, string, error) {
	title = strings.TrimSpace(title)
	content = strings.TrimSpace(content)
	if title == "" || len([]rune(title)) > MaxTitleLen {
		return "", "", "", invalid("title must be 1 to %d characters", MaxTitleLen)
	}
	if content == "" || len([]rune(content)) > MaxContentLen {
		return "", "", "", invalid("content must be 1 to %d characters", MaxContentLen)
	}
	normTags, err := NormalizeTags(tags)
	if err != nil {
		return "", "", "", err
	}
	return title, content, normTags, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// CreateParams describes a new memory.
type CreateParams struct {
	Scope           string
	ProjectID       string
	AgentID         string
	Title           string
	Content         string
	Tags            []string
	Pinned          bool
	Shared          *bool // defaults to true for project memories, false for agent memories
	SourceSessionID string
	CreatedBy       string
	CreatedByName   string
}

// ProjectRepoKeys returns the unique normalized git repository keys of projectID.
func (s *Service) ProjectRepoKeys(ctx context.Context, projectID string) ([]string, error) {
	if projectID == "" {
		return nil, nil
	}
	sources, err := s.Store.ListProjectSources(ctx, projectID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var keys []string
	for _, src := range sources {
		if k := RepoKey(src.Url); k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// Create validates and persists a memory (and its repository keys for project scope).
func (s *Service) Create(ctx context.Context, in CreateParams) (db.Memory, error) {
	title, content, normTags, err := validateFields(in.Title, in.Content, in.Tags)
	if err != nil {
		return db.Memory{}, err
	}
	shared := false
	switch in.Scope {
	case ScopeProject:
		if strings.TrimSpace(in.ProjectID) == "" {
			return db.Memory{}, invalid("project_id is required for project memories")
		}
		shared = true
		if in.Shared != nil {
			shared = *in.Shared
		}
		in.AgentID = ""
	case ScopeAgent:
		if strings.TrimSpace(in.AgentID) == "" {
			return db.Memory{}, invalid("agent_id is required for agent memories")
		}
		shared = false
		in.ProjectID = ""
	default:
		return db.Memory{}, invalid("scope must be %q or %q", ScopeProject, ScopeAgent)
	}

	var repoKeys []string
	if in.Scope == ScopeProject {
		repoKeys, err = s.ProjectRepoKeys(ctx, in.ProjectID)
		if err != nil {
			return db.Memory{}, err
		}
	}

	now := s.now().Unix()
	m := db.Memory{
		ID:              id.New("mem"),
		Scope:           in.Scope,
		ProjectID:       in.ProjectID,
		AgentID:         in.AgentID,
		Title:           title,
		Content:         content,
		Tags:            normTags,
		Pinned:          boolInt(in.Pinned),
		Shared:          boolInt(shared),
		SourceSessionID: strings.TrimSpace(in.SourceSessionID),
		CreatedBy:       strings.TrimSpace(in.CreatedBy),
		CreatedByName:   strings.TrimSpace(in.CreatedByName),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	err = s.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.CreateMemory(ctx, db.CreateMemoryParams{
			ID:              m.ID,
			Scope:           m.Scope,
			ProjectID:       m.ProjectID,
			AgentID:         m.AgentID,
			Title:           m.Title,
			Content:         m.Content,
			Tags:            m.Tags,
			Pinned:          m.Pinned,
			Shared:          m.Shared,
			SourceSessionID: m.SourceSessionID,
			CreatedBy:       m.CreatedBy,
			CreatedByName:   m.CreatedByName,
			CreatedAt:       m.CreatedAt,
			UpdatedAt:       m.UpdatedAt,
		}); err != nil {
			return err
		}
		for _, k := range repoKeys {
			if err := q.AddMemoryRepo(ctx, db.AddMemoryRepoParams{MemoryID: m.ID, RepoKey: k}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return db.Memory{}, err
	}
	return m, nil
}

// Get loads one memory by id.
func (s *Service) Get(ctx context.Context, memoryID string) (db.Memory, error) {
	return s.Store.GetMemory(ctx, memoryID)
}

// UpdateParams describes fields to patch on an existing memory.
type UpdateParams struct {
	ID      string
	Title   *string
	Content *string
	Tags    *[]string
	Pinned  *bool
	Shared  *bool
}

// Update patches an existing memory and returns the updated record.
func (s *Service) Update(ctx context.Context, in UpdateParams) (db.Memory, error) {
	m, err := s.Store.GetMemory(ctx, in.ID)
	if err != nil {
		return db.Memory{}, err
	}
	title := m.Title
	if in.Title != nil {
		title = *in.Title
	}
	content := m.Content
	if in.Content != nil {
		content = *in.Content
	}
	tags := SplitTags(m.Tags)
	if in.Tags != nil {
		tags = *in.Tags
	}
	title, content, normTags, err := validateFields(title, content, tags)
	if err != nil {
		return db.Memory{}, err
	}
	pinned := m.Pinned == 1
	if in.Pinned != nil {
		pinned = *in.Pinned
	}
	shared := m.Shared == 1
	if in.Shared != nil && m.Scope == ScopeProject {
		shared = *in.Shared
	}
	now := s.now().Unix()
	if err := s.Store.UpdateMemory(ctx, db.UpdateMemoryParams{
		Title:     title,
		Content:   content,
		Tags:      normTags,
		Pinned:    boolInt(pinned),
		Shared:    boolInt(shared),
		UpdatedAt: now,
		ID:        m.ID,
	}); err != nil {
		return db.Memory{}, err
	}
	m.Title, m.Content, m.Tags = title, content, normTags
	m.Pinned, m.Shared, m.UpdatedAt = boolInt(pinned), boolInt(shared), now
	return m, nil
}

// Delete deletes a memory by id.
func (s *Service) Delete(ctx context.Context, memoryID string) error {
	return s.Store.DeleteMemory(ctx, memoryID)
}

func sortMemories(list []db.Memory) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Pinned != list[j].Pinned {
			return list[i].Pinned > list[j].Pinned
		}
		if list[i].UpdatedAt != list[j].UpdatedAt {
			return list[i].UpdatedAt > list[j].UpdatedAt
		}
		return list[i].ID < list[j].ID
	})
}

// ListProject returns all memories belonging to projectID plus all shared
// project memories linked to any of projectID's git repositories (across all users).
func (s *Service) ListProject(ctx context.Context, projectID string) ([]db.Memory, error) {
	if projectID == "" {
		return []db.Memory{}, nil
	}
	direct, err := s.Store.ListMemoriesByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]db.Memory, len(direct))
	for _, m := range direct {
		seen[m.ID] = m
	}
	keys, err := s.ProjectRepoKeys(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		shared, err := s.Store.ListSharedProjectMemoriesByRepoKey(ctx, k)
		if err != nil {
			return nil, err
		}
		for _, m := range shared {
			seen[m.ID] = m
		}
	}
	out := make([]db.Memory, 0, len(seen))
	for _, m := range seen {
		out = append(out, m)
	}
	sortMemories(out)
	return out, nil
}

// ListAgent returns all agent-scoped memories of agentID.
func (s *Service) ListAgent(ctx context.Context, agentID string) ([]db.Memory, error) {
	if agentID == "" {
		return []db.Memory{}, nil
	}
	return s.Store.ListMemoriesByAgent(ctx, agentID)
}

// ListAllSharedProjects returns every shared project memory on the server.
func (s *Service) ListAllSharedProjects(ctx context.Context) ([]db.Memory, error) {
	return s.Store.ListAllSharedProjectMemories(ctx)
}

// CanAccessProjectMemory reports whether memory m is part of projectID
// (directly owned by projectID, or a shared project memory sharing a repo key).
func (s *Service) CanAccessProjectMemory(ctx context.Context, projectID string, m db.Memory) (bool, error) {
	if m.Scope != ScopeProject || projectID == "" {
		return false, nil
	}
	if m.ProjectID == projectID {
		return true, nil
	}
	if m.Shared != 1 {
		return false, nil
	}
	projKeys, err := s.ProjectRepoKeys(ctx, projectID)
	if err != nil || len(projKeys) == 0 {
		return false, err
	}
	memKeys, err := s.Store.ListMemoryRepos(ctx, m.ID)
	if err != nil {
		return false, err
	}
	set := make(map[string]bool, len(projKeys))
	for _, k := range projKeys {
		set[k] = true
	}
	for _, k := range memKeys {
		if set[k] {
			return true, nil
		}
	}
	return false, nil
}

// Filter filters memories by case-insensitive whitespace-tokenized query and optional tag.
func Filter(list []db.Memory, query, tag string, limit int) []db.Memory {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	tag = strings.ToLower(strings.TrimSpace(tag))
	out := make([]db.Memory, 0, len(list))
	for _, m := range list {
		if tag != "" {
			matched := false
			for _, t := range SplitTags(m.Tags) {
				if t == tag {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if len(tokens) > 0 {
			hay := strings.ToLower(m.Title + "\n" + m.Content + "\n" + m.Tags)
			ok := true
			for _, tok := range tokens {
				if !strings.Contains(hay, tok) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, m)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// ImportAgentParams describes importing memories from one agent to another.
type ImportAgentParams struct {
	TargetAgentID string
	SourceAgentID string
	MemoryIDs     []string // empty imports all memories of SourceAgentID
	Mode          string   // skip (default), overwrite, duplicate
	ActorID       string
	ActorName     string
}

// ImportResult reports what an agent-to-agent import did.
type ImportResult struct {
	Imported int
	Updated  int
	Skipped  int
	Memories []db.Memory
}

// ImportAgent copies memories from SourceAgentID to TargetAgentID.
func (s *Service) ImportAgent(ctx context.Context, in ImportAgentParams) (ImportResult, error) {
	if in.TargetAgentID == "" || in.SourceAgentID == "" {
		return ImportResult{}, invalid("source and target agent are required")
	}
	if in.TargetAgentID == in.SourceAgentID {
		return ImportResult{}, invalid("source and target agent must be different")
	}
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = ImportModeSkip
	}
	switch mode {
	case ImportModeSkip, ImportModeOverwrite, ImportModeDuplicate:
	default:
		return ImportResult{}, invalid("mode must be %q, %q or %q", ImportModeSkip, ImportModeOverwrite, ImportModeDuplicate)
	}

	source, err := s.Store.ListMemoriesByAgent(ctx, in.SourceAgentID)
	if err != nil {
		return ImportResult{}, err
	}
	selected := source
	if len(in.MemoryIDs) > 0 {
		want := make(map[string]bool, len(in.MemoryIDs))
		for _, mid := range in.MemoryIDs {
			want[strings.TrimSpace(mid)] = true
		}
		selected = make([]db.Memory, 0, len(in.MemoryIDs))
		for _, m := range source {
			if want[m.ID] {
				selected = append(selected, m)
			}
		}
	}
	existing, err := s.Store.ListMemoriesByAgent(ctx, in.TargetAgentID)
	if err != nil {
		return ImportResult{}, err
	}
	byTitle := make(map[string]db.Memory, len(existing))
	for _, m := range existing {
		byTitle[strings.ToLower(strings.TrimSpace(m.Title))] = m
	}

	now := s.now().Unix()
	res := ImportResult{Memories: []db.Memory{}}
	err = s.Store.Tx(ctx, func(q *db.Queries) error {
		for _, src := range selected {
			key := strings.ToLower(strings.TrimSpace(src.Title))
			if cur, exists := byTitle[key]; exists {
				switch mode {
				case ImportModeSkip:
					res.Skipped++
					continue
				case ImportModeOverwrite:
					if err := q.UpdateMemory(ctx, db.UpdateMemoryParams{
						Title:     src.Title,
						Content:   src.Content,
						Tags:      src.Tags,
						Pinned:    src.Pinned,
						Shared:    0,
						UpdatedAt: now,
						ID:        cur.ID,
					}); err != nil {
						return err
					}
					cur.Title, cur.Content, cur.Tags, cur.Pinned, cur.UpdatedAt = src.Title, src.Content, src.Tags, src.Pinned, now
					byTitle[key] = cur
					res.Updated++
					res.Memories = append(res.Memories, cur)
					continue
				}
			}
			author := src.CreatedBy
			authorName := src.CreatedByName
			if in.ActorID != "" {
				author = in.ActorID
			}
			if in.ActorName != "" {
				authorName = in.ActorName
			}
			copied := db.Memory{
				ID:              id.New("mem"),
				Scope:           ScopeAgent,
				ProjectID:       "",
				AgentID:         in.TargetAgentID,
				Title:           src.Title,
				Content:         src.Content,
				Tags:            src.Tags,
				Pinned:          src.Pinned,
				Shared:          0,
				SourceSessionID: src.SourceSessionID,
				CreatedBy:       author,
				CreatedByName:   authorName,
				CreatedAt:       now,
				UpdatedAt:       now,
			}
			if err := q.CreateMemory(ctx, db.CreateMemoryParams{
				ID:              copied.ID,
				Scope:           copied.Scope,
				ProjectID:       copied.ProjectID,
				AgentID:         copied.AgentID,
				Title:           copied.Title,
				Content:         copied.Content,
				Tags:            copied.Tags,
				Pinned:          copied.Pinned,
				Shared:          copied.Shared,
				SourceSessionID: copied.SourceSessionID,
				CreatedBy:       copied.CreatedBy,
				CreatedByName:   copied.CreatedByName,
				CreatedAt:       copied.CreatedAt,
				UpdatedAt:       copied.UpdatedAt,
			}); err != nil {
				return err
			}
			byTitle[key] = copied
			res.Imported++
			res.Memories = append(res.Memories, copied)
		}
		return nil
	})
	if err != nil {
		return ImportResult{}, err
	}
	return res, nil
}

// CloneAgent copies all agent memories from sourceAgentID to targetAgentID.
func (s *Service) CloneAgent(ctx context.Context, targetAgentID, sourceAgentID string) error {
	_, err := s.ImportAgent(ctx, ImportAgentParams{
		TargetAgentID: targetAgentID,
		SourceAgentID: sourceAgentID,
		Mode:          ImportModeDuplicate,
	})
	return err
}

// SyncProjectRepos links all current repository keys of projectID onto its memories.
func (s *Service) SyncProjectRepos(ctx context.Context, projectID string) error {
	keys, err := s.ProjectRepoKeys(ctx, projectID)
	if err != nil || len(keys) == 0 {
		return err
	}
	mems, err := s.Store.ListMemoriesByProject(ctx, projectID)
	if err != nil {
		return err
	}
	return s.Store.Tx(ctx, func(q *db.Queries) error {
		for _, m := range mems {
			for _, k := range keys {
				if err := q.AddMemoryRepo(ctx, db.AddMemoryRepoParams{MemoryID: m.ID, RepoKey: k}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// OnProjectDeletedTx keeps shared repo-linked memories alive when a user deletes
// their project record, and removes private or repo-less memories of that project.
func OnProjectDeletedTx(ctx context.Context, q *db.Queries, projectID string) error {
	if err := q.DetachProjectMemoriesWithRepos(ctx, projectID); err != nil {
		return err
	}
	return q.DeleteRemainingProjectMemories(ctx, projectID)
}

// OnAgentDeleted deletes all agent-scoped memories of agentID.
func (s *Service) OnAgentDeleted(ctx context.Context, agentID string) error {
	return s.Store.DeleteAgentMemories(ctx, agentID)
}

// GuideSection returns the short AGENTS.md section importing @MEMORY.md.
func GuideSection() string {
	return "## Memory\n\n" +
		"Shared project memories and your agent memories are indexed in `MEMORY.md`. " +
		"Use `memory_get` to read full details, `memory_search` for older entries, " +
		"`memory_save` when you solve a tricky problem or discover a gotcha worth remembering, " +
		"and `memory_delete` when an entry is obsolete.\n\n" +
		"@" + FileName
}

// RenderMarkdown renders the MEMORY.md index for a workspace (project + agent, or agent only).
func (s *Service) RenderMarkdown(ctx context.Context, projectID, projectName, agentID, agentName string) (string, error) {
	var projMems, agentMems []db.Memory
	var err error
	if projectID != "" {
		projMems, err = s.ListProject(ctx, projectID)
		if err != nil {
			return "", err
		}
	}
	if agentID != "" {
		agentMems, err = s.ListAgent(ctx, agentID)
		if err != nil {
			return "", err
		}
	}

	var b strings.Builder
	b.WriteString("# Memory\n\n")
	b.WriteString(guide.Marker + "\n\n")
	b.WriteString("Use `memory_get` with an entry's id to read full details, `memory_search` to search all memories, `memory_save` to record a solved problem or gotcha, and `memory_delete` to retire outdated entries.\n")

	if projectID != "" {
		heading := "Project memories"
		if projectName != "" {
			heading += " (" + projectName + ")"
		}
		b.WriteString("\n## " + heading + "\n\n")
		b.WriteString("Shared across all agents working on this project.\n\n")
		writeIndex(&b, projMems, IndexProjectLimit, "No project memories saved yet.")
	}

	if agentID != "" {
		heading := "Agent memories"
		if agentName != "" {
			heading += " (" + agentName + ")"
		}
		b.WriteString("\n## " + heading + "\n\n")
		b.WriteString("Private to this agent.\n\n")
		writeIndex(&b, agentMems, IndexAgentLimit, "No agent memories saved yet.")
	}

	return b.String(), nil
}

func writeIndex(b *strings.Builder, list []db.Memory, limit int, emptyMsg string) {
	if len(list) == 0 {
		b.WriteString("_" + emptyMsg + "_\n")
		return
	}
	shown := list
	more := 0
	if len(shown) > limit {
		more = len(shown) - limit
		shown = shown[:limit]
	}
	for _, m := range shown {
		b.WriteString("- ")
		if m.Pinned == 1 {
			b.WriteString("[pinned] ")
		}
		fmt.Fprintf(b, "`%s` **%s**", m.ID, m.Title)
		if tags := SplitTags(m.Tags); len(tags) > 0 {
			fmt.Fprintf(b, " _(tags: %s)_", strings.Join(tags, ", "))
		}
		if sum := Summary(m.Content, 160); sum != "" {
			b.WriteString(" — " + sum)
		}
		b.WriteString("\n")
	}
	if more > 0 {
		fmt.Fprintf(b, "\n_… and %d older %s (use `memory_search` to find them)._\n", more, plural(more, "memory", "memories"))
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
