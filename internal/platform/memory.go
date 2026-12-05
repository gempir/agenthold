package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/memory"
	"github.com/gempir/agenthold/internal/store/db"
)

var memoryTools = []map[string]any{
	{
		"name": "memory_save",
		"description": "Save a new memory or update an existing one (pass id to update). " +
			"Use this when you solve a tricky problem, discover a project gotcha, or learn something worth remembering in future threads. " +
			"Defaults to scope=\"project\" inside a project thread (shared across all agents and users working on that project/repository), " +
			"or scope=\"agent\" outside a project. Updates MEMORY.md automatically.",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"title", "content"},
			"properties": map[string]any{
				"id":      map[string]any{"type": "string", "description": "Existing memory id to update instead of creating a new entry."},
				"title":   map[string]any{"type": "string", "description": "Short problem or topic title (up to 200 characters)."},
				"content": map[string]any{"type": "string", "description": "Detailed markdown notes: symptom, root cause, fix, or guidance (up to 20000 characters)."},
				"scope":   map[string]any{"type": "string", "enum": []string{memory.ScopeProject, memory.ScopeAgent}, "description": "Where to store the memory: \"project\" (shared on the project) or \"agent\" (private to this agent)."},
				"project": map[string]any{"type": "string", "description": "Project id, name, or slug (defaults to the current thread's project)."},
				"tags":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional short tags (e.g. [\"build\", \"sqlite\"])."},
				"pinned":  map[string]any{"type": "boolean", "description": "Pin near the top of MEMORY.md so it is always visible."},
				"shared":  map[string]any{"type": "boolean", "description": "For project memories, share across all users and agents working on the same project/repos (default true)."},
			},
		},
	},
	{
		"name": "memory_search",
		"description": "Search memories by keywords and/or tag (or list recent memories when query is omitted). " +
			"Searches the current project's shared memories (or all shared project memories when outside a project) and your own agent memories.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query":   map[string]any{"type": "string", "description": "Keywords to match against title, content, and tags. Leave empty to list recent memories."},
				"scope":   map[string]any{"type": "string", "enum": []string{"all", memory.ScopeProject, memory.ScopeAgent}, "description": "Filter by scope (default \"all\")."},
				"project": map[string]any{"type": "string", "description": "Optional project id, name, or slug to scope project memories."},
				"tag":     map[string]any{"type": "string", "description": "Optional exact tag filter."},
				"limit":   map[string]any{"type": "integer", "description": "Maximum results (default 20, max 50)."},
			},
		},
	},
	{
		"name":        "memory_get",
		"description": "Read the full content and metadata of a memory by its id (from MEMORY.md or memory_search).",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id": map[string]any{"type": "string", "description": "The memory id (e.g. mem_...)."},
			},
		},
	},
	{
		"name":        "memory_delete",
		"description": "Delete an outdated or obsolete memory by its id and refresh MEMORY.md.",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"id"},
			"properties": map[string]any{
				"id": map[string]any{"type": "string", "description": "The memory id to delete."},
			},
		},
	},
}

func isMemoryTool(tool string) bool {
	switch tool {
	case "memory_save", "memory_search", "memory_get", "memory_delete":
		return true
	}
	return false
}

type memoryToolArgs struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Content string   `json:"content"`
	Scope   string   `json:"scope"`
	Project string   `json:"project"`
	Tags    []string `json:"tags"`
	Pinned  *bool    `json:"pinned"`
	Shared  *bool    `json:"shared"`
	Query   string   `json:"query"`
	Tag     string   `json:"tag"`
	Limit   int      `json:"limit"`
}

// ErrNoMemory is returned when a memory does not exist or is not accessible.
var ErrNoMemory = errors.New("no memory with that id")

func (p *Service) memoryCall(ctx context.Context, caller db.Agent, sessionID, tool string, raw json.RawMessage) (any, error) {
	if p.Memories == nil {
		return nil, fmt.Errorf("unknown tool %q", tool)
	}
	var in memoryToolArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, errors.New("invalid arguments")
		}
	}
	switch tool {
	case "memory_save":
		return p.memorySave(ctx, caller, sessionID, in)
	case "memory_search":
		return p.memorySearch(ctx, caller, sessionID, in)
	case "memory_get":
		return p.memoryGet(ctx, caller, sessionID, in.ID)
	case "memory_delete":
		return p.memoryDelete(ctx, caller, sessionID, in.ID)
	}
	return nil, fmt.Errorf("unknown tool %q", tool)
}

// threadProject resolves the project of sessionID without restricting by caller.OwnerID,
// so a shared agent running a thread in another user's project uses that project's memories.
func (p *Service) threadProject(ctx context.Context, caller db.Agent, sessionID string) (db.Project, bool) {
	if sessionID == "" {
		return db.Project{}, false
	}
	sess, err := p.Store.GetAgentSession(ctx, sessionID)
	if err != nil || sess.AgentID != caller.ID || sess.ProjectID == "" {
		return db.Project{}, false
	}
	pr, err := p.Store.GetProject(ctx, sess.ProjectID)
	if err != nil {
		return db.Project{}, false
	}
	return pr, true
}

func (p *Service) resolveMemoryProject(ctx context.Context, caller db.Agent, sessionID, ref string) (db.Project, error) {
	ref = strings.TrimSpace(ref)
	cur, hasCur := p.threadProject(ctx, caller, sessionID)
	if ref == "" {
		if hasCur {
			return cur, nil
		}
		return db.Project{}, errors.New("the current thread is not in a project; specify project (see list_projects) or use scope \"agent\"")
	}
	if hasCur && (cur.ID == ref || strings.EqualFold(cur.Name, ref) || cur.Slug == ref) {
		return cur, nil
	}
	rows, err := p.Store.ListProjects(ctx, caller.OwnerID)
	if err != nil {
		return db.Project{}, err
	}
	for _, pr := range rows {
		if pr.ID == ref || strings.EqualFold(pr.Name, ref) || pr.Slug == ref {
			return pr, nil
		}
	}
	return db.Project{}, ErrNoProject
}

func (p *Service) canReadMemory(ctx context.Context, caller db.Agent, sessionID string, m db.Memory) (bool, error) {
	switch m.Scope {
	case memory.ScopeAgent:
		return m.AgentID == caller.ID, nil
	case memory.ScopeProject:
		if m.Shared == 1 {
			return true, nil
		}
		if cur, ok := p.threadProject(ctx, caller, sessionID); ok && cur.ID == m.ProjectID {
			return true, nil
		}
		if m.ProjectID != "" {
			if pr, err := p.Store.GetProject(ctx, m.ProjectID); err == nil && pr.OwnerID == caller.OwnerID {
				return true, nil
			}
		}
		return false, nil
	}
	return false, nil
}

func (p *Service) canWriteMemory(ctx context.Context, caller db.Agent, sessionID string, m db.Memory) (bool, error) {
	switch m.Scope {
	case memory.ScopeAgent:
		return m.AgentID == caller.ID, nil
	case memory.ScopeProject:
		if cur, ok := p.threadProject(ctx, caller, sessionID); ok {
			if ok2, err := p.Memories.CanAccessProjectMemory(ctx, cur.ID, m); err != nil || ok2 {
				return ok2, err
			}
		}
		if m.ProjectID != "" {
			if pr, err := p.Store.GetProject(ctx, m.ProjectID); err == nil && pr.OwnerID == caller.OwnerID {
				return true, nil
			}
		}
		if m.Shared == 1 {
			rows, err := p.Store.ListProjects(ctx, caller.OwnerID)
			if err != nil {
				return false, err
			}
			for _, pr := range rows {
				if ok, err := p.Memories.CanAccessProjectMemory(ctx, pr.ID, m); err != nil {
					return false, err
				} else if ok {
					return true, nil
				}
			}
		}
		return false, nil
	}
	return false, nil
}

type memoryItem struct {
	ID              string   `json:"id"`
	Scope           string   `json:"scope"`
	Title           string   `json:"title"`
	Snippet         string   `json:"snippet,omitempty"`
	Content         string   `json:"content,omitempty"`
	Tags            []string `json:"tags"`
	Pinned          bool     `json:"pinned"`
	Shared          bool     `json:"shared,omitempty"`
	Author          string   `json:"author,omitempty"`
	SourceSessionID string   `json:"sourceSessionId,omitempty"`
	UpdatedAt       string   `json:"updatedAt"`
}

func toMemoryItem(m db.Memory, full bool) memoryItem {
	it := memoryItem{
		ID:              m.ID,
		Scope:           m.Scope,
		Title:           m.Title,
		Tags:            memory.SplitTags(m.Tags),
		Pinned:          m.Pinned == 1,
		Shared:          m.Shared == 1,
		Author:          m.CreatedByName,
		SourceSessionID: m.SourceSessionID,
		UpdatedAt:       rfc3339(m.UpdatedAt),
	}
	if full {
		it.Content = m.Content
	} else {
		it.Snippet = memory.Summary(m.Content, 180)
	}
	return it
}

func (p *Service) memorySave(ctx context.Context, caller db.Agent, sessionID string, in memoryToolArgs) (string, error) {
	if id := strings.TrimSpace(in.ID); id != "" {
		existing, err := p.Memories.Get(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNoMemory
		}
		if err != nil {
			return "", err
		}
		ok, err := p.canWriteMemory(ctx, caller, sessionID, existing)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", ErrNoMemory
		}
		upd := memory.UpdateParams{
			ID:     existing.ID,
			Pinned: in.Pinned,
			Shared: in.Shared,
		}
		if strings.TrimSpace(in.Title) != "" {
			upd.Title = &in.Title
		}
		if strings.TrimSpace(in.Content) != "" {
			upd.Content = &in.Content
		}
		if in.Tags != nil {
			upd.Tags = &in.Tags
		}
		updated, err := p.Memories.Update(ctx, upd)
		if err != nil {
			return "", err
		}
		p.agentAudit(ctx, caller, caller.ID, audit.MemorySave, updated.ID, map[string]any{"scope": updated.Scope, "title": updated.Title, "update": true})
		p.refreshMemoryFile(ctx, caller, sessionID)
		return toJSON(toMemoryItem(updated, true)), nil
	}

	scope := strings.TrimSpace(in.Scope)
	_, hasCur := p.threadProject(ctx, caller, sessionID)
	if scope == "" {
		if strings.TrimSpace(in.Project) != "" || hasCur {
			scope = memory.ScopeProject
		} else {
			scope = memory.ScopeAgent
		}
	}
	params := memory.CreateParams{
		Scope:           scope,
		Title:           in.Title,
		Content:         in.Content,
		Tags:            in.Tags,
		Pinned:          in.Pinned != nil && *in.Pinned,
		Shared:          in.Shared,
		SourceSessionID: sessionID,
		CreatedBy:       "agent:" + caller.ID,
		CreatedByName:   caller.Name,
	}
	switch scope {
	case memory.ScopeProject:
		pr, err := p.resolveMemoryProject(ctx, caller, sessionID, in.Project)
		if err != nil {
			return "", err
		}
		params.ProjectID = pr.ID
	case memory.ScopeAgent:
		params.AgentID = caller.ID
	default:
		return "", fmt.Errorf("scope must be %q or %q", memory.ScopeProject, memory.ScopeAgent)
	}
	created, err := p.Memories.Create(ctx, params)
	if err != nil {
		return "", err
	}
	p.agentAudit(ctx, caller, caller.ID, audit.MemorySave, created.ID, map[string]any{"scope": created.Scope, "title": created.Title})
	p.refreshMemoryFile(ctx, caller, sessionID)
	return toJSON(toMemoryItem(created, true)), nil
}

func (p *Service) memorySearch(ctx context.Context, caller db.Agent, sessionID string, in memoryToolArgs) (string, error) {
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "all"
	}
	if scope != "all" && scope != memory.ScopeProject && scope != memory.ScopeAgent {
		return "", fmt.Errorf("scope must be \"all\", %q or %q", memory.ScopeProject, memory.ScopeAgent)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = memory.DefaultSearchMax
	}
	if limit > memory.MaxSearchLimit {
		limit = memory.MaxSearchLimit
	}

	var combined []db.Memory
	seen := map[string]bool{}
	add := func(list []db.Memory) {
		for _, m := range list {
			if !seen[m.ID] {
				seen[m.ID] = true
				combined = append(combined, m)
			}
		}
	}

	if scope == "all" || scope == memory.ScopeProject {
		if strings.TrimSpace(in.Project) != "" {
			pr, err := p.resolveMemoryProject(ctx, caller, sessionID, in.Project)
			if err != nil {
				return "", err
			}
			list, err := p.Memories.ListProject(ctx, pr.ID)
			if err != nil {
				return "", err
			}
			add(list)
		} else if cur, ok := p.threadProject(ctx, caller, sessionID); ok {
			list, err := p.Memories.ListProject(ctx, cur.ID)
			if err != nil {
				return "", err
			}
			add(list)
		} else {
			list, err := p.Memories.ListAllSharedProjects(ctx)
			if err != nil {
				return "", err
			}
			add(list)
		}
	}
	if scope == "all" || scope == memory.ScopeAgent {
		list, err := p.Memories.ListAgent(ctx, caller.ID)
		if err != nil {
			return "", err
		}
		add(list)
	}

	matched := memory.Filter(combined, in.Query, in.Tag, limit)
	if len(matched) == 0 {
		return "No matching memories found.", nil
	}
	out := make([]memoryItem, 0, len(matched))
	for _, m := range matched {
		out = append(out, toMemoryItem(m, false))
	}
	return toJSON(out), nil
}

func (p *Service) memoryGet(ctx context.Context, caller db.Agent, sessionID, memoryID string) (string, error) {
	memoryID = strings.TrimSpace(memoryID)
	if memoryID == "" {
		return "", errors.New("id is required")
	}
	m, err := p.Memories.Get(ctx, memoryID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoMemory
	}
	if err != nil {
		return "", err
	}
	ok, err := p.canReadMemory(ctx, caller, sessionID, m)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrNoMemory
	}
	return toJSON(toMemoryItem(m, true)), nil
}

func (p *Service) memoryDelete(ctx context.Context, caller db.Agent, sessionID, memoryID string) (string, error) {
	memoryID = strings.TrimSpace(memoryID)
	if memoryID == "" {
		return "", errors.New("id is required")
	}
	m, err := p.Memories.Get(ctx, memoryID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoMemory
	}
	if err != nil {
		return "", err
	}
	ok, err := p.canWriteMemory(ctx, caller, sessionID, m)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrNoMemory
	}
	if err := p.Memories.Delete(ctx, m.ID); err != nil {
		return "", err
	}
	p.agentAudit(ctx, caller, caller.ID, audit.MemoryDelete, m.ID, map[string]any{"scope": m.Scope, "title": m.Title})
	p.refreshMemoryFile(ctx, caller, sessionID)
	return fmt.Sprintf("Deleted memory %s (%q).", m.ID, m.Title), nil
}

// refreshMemoryFile rewrites MEMORY.md in the current thread's workspace (or home)
// when the agent's machine is connected. Best effort.
func (p *Service) refreshMemoryFile(ctx context.Context, caller db.Agent, sessionID string) {
	machine := p.machine()
	if machine == nil || p.Memories == nil {
		return
	}
	ts, err := machine(ctx, caller.ID)
	if err != nil || ts == nil {
		return
	}
	var projectID, projectName, targetPath string
	if cur, ok := p.threadProject(ctx, caller, sessionID); ok {
		projectID, projectName = cur.ID, cur.Name
		if sess, err := p.Store.GetAgentSession(ctx, sessionID); err == nil && sess.Cwd != "" {
			targetPath = path.Join(sess.Cwd, memory.FileName)
		}
	}
	if targetPath == "" {
		targetPath = memory.FileName
	}
	md, err := p.Memories.RenderMarkdown(ctx, projectID, projectName, caller.ID, caller.Name)
	if err != nil {
		return
	}
	_ = ts.WriteFile(ctx, targetPath, 0o644, strings.NewReader(md))
}
