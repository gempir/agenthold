package api

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/memory"
	"github.com/gempir/agenthold/internal/store/db"
)

func apiMemory(m db.Memory) gen.Memory {
	return gen.Memory{
		Id:              m.ID,
		Scope:           gen.MemoryScope(m.Scope),
		ProjectId:       opt(m.ProjectID),
		AgentId:         opt(m.AgentID),
		Title:           m.Title,
		Content:         m.Content,
		Tags:            memory.SplitTags(m.Tags),
		Pinned:          m.Pinned == 1,
		Shared:          m.Shared == 1,
		SourceSessionId: opt(m.SourceSessionID),
		CreatedBy:       m.CreatedBy,
		CreatedByName:   m.CreatedByName,
		CreatedAt:       ts(m.CreatedAt),
		UpdatedAt:       ts(m.UpdatedAt),
	}
}

func apiMemories(list []db.Memory) []gen.Memory {
	out := make([]gen.Memory, 0, len(list))
	for _, m := range list {
		out = append(out, apiMemory(m))
	}
	return out
}

func (a *API) memSvc() *memory.Service {
	if a.Memories != nil {
		return a.Memories
	}
	return &memory.Service{Store: a.Store, Now: a.Now}
}

func derefTags(tags *[]string) []string {
	if tags == nil {
		return nil
	}
	return *tags
}

// ListProjectMemories implements gen.StrictServerInterface.
func (a *API) ListProjectMemories(ctx context.Context, req gen.ListProjectMemoriesRequestObject) (gen.ListProjectMemoriesResponseObject, error) {
	p, err := a.ownProject(ctx, req.ProjectId)
	if err != nil {
		return nil, err
	}
	rows, err := a.memSvc().ListProject(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	if q := strings.TrimSpace(deref(req.Params.Q)); q != "" {
		rows = memory.Filter(rows, q, "", 0)
	}
	return gen.ListProjectMemories200JSONResponse(apiMemories(rows)), nil
}

// CreateProjectMemory implements gen.StrictServerInterface.
func (a *API) CreateProjectMemory(ctx context.Context, req gen.CreateProjectMemoryRequestObject) (gen.CreateProjectMemoryResponseObject, error) {
	p, err := a.ownProject(ctx, req.ProjectId)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("body is required")
	}
	u := me(ctx)
	created, err := a.memSvc().Create(ctx, memory.CreateParams{
		Scope:         memory.ScopeProject,
		ProjectID:     p.ID,
		Title:         req.Body.Title,
		Content:       req.Body.Content,
		Tags:          derefTags(req.Body.Tags),
		Pinned:        deref(req.Body.Pinned),
		Shared:        req.Body.Shared,
		CreatedBy:     u.ID,
		CreatedByName: u.Name,
	})
	if err != nil {
		return nil, err
	}
	a.Audit.Record(ctx, audit.Entry{
		UserID: u.ID, Action: audit.MemorySave, Target: created.ID,
		Details: map[string]any{"scope": memory.ScopeProject, "projectId": p.ID, "title": created.Title},
	})
	return gen.CreateProjectMemory201JSONResponse(apiMemory(created)), nil
}

// UpdateProjectMemory implements gen.StrictServerInterface.
func (a *API) UpdateProjectMemory(ctx context.Context, req gen.UpdateProjectMemoryRequestObject) (gen.UpdateProjectMemoryResponseObject, error) {
	p, err := a.ownProject(ctx, req.ProjectId)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("body is required")
	}
	m, err := a.memSvc().Get(ctx, req.MemoryId)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	ok, err := a.memSvc().CanAccessProjectMemory(ctx, p.ID, m)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNotFound
	}
	updated, err := a.memSvc().Update(ctx, memory.UpdateParams{
		ID:      m.ID,
		Title:   req.Body.Title,
		Content: req.Body.Content,
		Tags:    req.Body.Tags,
		Pinned:  req.Body.Pinned,
		Shared:  req.Body.Shared,
	})
	if err != nil {
		return nil, err
	}
	a.Audit.Record(ctx, audit.Entry{
		UserID: me(ctx).ID, Action: audit.MemorySave, Target: updated.ID,
		Details: map[string]any{"scope": memory.ScopeProject, "projectId": p.ID, "title": updated.Title, "update": true},
	})
	return gen.UpdateProjectMemory200JSONResponse(apiMemory(updated)), nil
}

// DeleteProjectMemory implements gen.StrictServerInterface.
func (a *API) DeleteProjectMemory(ctx context.Context, req gen.DeleteProjectMemoryRequestObject) (gen.DeleteProjectMemoryResponseObject, error) {
	p, err := a.ownProject(ctx, req.ProjectId)
	if err != nil {
		return nil, err
	}
	m, err := a.memSvc().Get(ctx, req.MemoryId)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	ok, err := a.memSvc().CanAccessProjectMemory(ctx, p.ID, m)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errNotFound
	}
	if err := a.memSvc().Delete(ctx, m.ID); err != nil {
		return nil, err
	}
	a.Audit.Record(ctx, audit.Entry{
		UserID: me(ctx).ID, Action: audit.MemoryDelete, Target: m.ID,
		Details: map[string]any{"scope": memory.ScopeProject, "projectId": p.ID, "title": m.Title},
	})
	return gen.DeleteProjectMemory204Response{}, nil
}

// ListAgentMemories implements gen.StrictServerInterface.
func (a *API) ListAgentMemories(ctx context.Context, req gen.ListAgentMemoriesRequestObject) (gen.ListAgentMemoriesResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	rows, err := a.memSvc().ListAgent(ctx, acc.Row.Agent.ID)
	if err != nil {
		return nil, err
	}
	if q := strings.TrimSpace(deref(req.Params.Q)); q != "" {
		rows = memory.Filter(rows, q, "", 0)
	}
	return gen.ListAgentMemories200JSONResponse(apiMemories(rows)), nil
}

// CreateAgentMemory implements gen.StrictServerInterface.
func (a *API) CreateAgentMemory(ctx context.Context, req gen.CreateAgentMemoryRequestObject) (gen.CreateAgentMemoryResponseObject, error) {
	u := me(ctx)
	acc, err := a.authz.Agent(ctx, u.ID, req.AgentId, authz.AgentConfigure)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("body is required")
	}
	created, err := a.memSvc().Create(ctx, memory.CreateParams{
		Scope:         memory.ScopeAgent,
		AgentID:       acc.Row.Agent.ID,
		Title:         req.Body.Title,
		Content:       req.Body.Content,
		Tags:          derefTags(req.Body.Tags),
		Pinned:        deref(req.Body.Pinned),
		CreatedBy:     u.ID,
		CreatedByName: u.Name,
	})
	if err != nil {
		return nil, err
	}
	a.record(ctx, acc.Row.Agent, audit.MemorySave, created.ID, map[string]any{"scope": memory.ScopeAgent, "title": created.Title})
	return gen.CreateAgentMemory201JSONResponse(apiMemory(created)), nil
}

// UpdateAgentMemory implements gen.StrictServerInterface.
func (a *API) UpdateAgentMemory(ctx context.Context, req gen.UpdateAgentMemoryRequestObject) (gen.UpdateAgentMemoryResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentConfigure)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("body is required")
	}
	m, err := a.memSvc().Get(ctx, req.MemoryId)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (m.Scope != memory.ScopeAgent || m.AgentID != acc.Row.Agent.ID)) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	updated, err := a.memSvc().Update(ctx, memory.UpdateParams{
		ID:      m.ID,
		Title:   req.Body.Title,
		Content: req.Body.Content,
		Tags:    req.Body.Tags,
		Pinned:  req.Body.Pinned,
	})
	if err != nil {
		return nil, err
	}
	a.record(ctx, acc.Row.Agent, audit.MemorySave, updated.ID, map[string]any{"scope": memory.ScopeAgent, "title": updated.Title, "update": true})
	return gen.UpdateAgentMemory200JSONResponse(apiMemory(updated)), nil
}

// DeleteAgentMemory implements gen.StrictServerInterface.
func (a *API) DeleteAgentMemory(ctx context.Context, req gen.DeleteAgentMemoryRequestObject) (gen.DeleteAgentMemoryResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentConfigure)
	if err != nil {
		return nil, err
	}
	m, err := a.memSvc().Get(ctx, req.MemoryId)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (m.Scope != memory.ScopeAgent || m.AgentID != acc.Row.Agent.ID)) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := a.memSvc().Delete(ctx, m.ID); err != nil {
		return nil, err
	}
	a.record(ctx, acc.Row.Agent, audit.MemoryDelete, m.ID, map[string]any{"scope": memory.ScopeAgent, "title": m.Title})
	return gen.DeleteAgentMemory204Response{}, nil
}

// ImportAgentMemories implements gen.StrictServerInterface.
func (a *API) ImportAgentMemories(ctx context.Context, req gen.ImportAgentMemoriesRequestObject) (gen.ImportAgentMemoriesResponseObject, error) {
	u := me(ctx)
	dst, err := a.authz.Agent(ctx, u.ID, req.AgentId, authz.AgentConfigure)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("body is required")
	}
	src, err := a.authz.Agent(ctx, u.ID, strings.TrimSpace(req.Body.SourceAgentId), authz.AgentRead)
	if err != nil {
		return nil, err
	}
	mode := ""
	if req.Body.Mode != nil {
		mode = string(*req.Body.Mode)
	}
	res, err := a.memSvc().ImportAgent(ctx, memory.ImportAgentParams{
		TargetAgentID: dst.Row.Agent.ID,
		SourceAgentID: src.Row.Agent.ID,
		MemoryIDs:     derefTags(req.Body.MemoryIds),
		Mode:          mode,
		ActorID:       u.ID,
		ActorName:     u.Name,
	})
	if err != nil {
		return nil, err
	}
	a.recordMemoryImport(ctx, dst.Row.Agent, src.Row.Agent, res)
	return gen.ImportAgentMemories200JSONResponse{
		Imported: res.Imported,
		Updated:  res.Updated,
		Skipped:  res.Skipped,
		Memories: apiMemories(res.Memories),
	}, nil
}

func (a *API) recordMemoryImport(ctx context.Context, target, source db.Agent, res memory.ImportResult) {
	a.record(ctx, target, audit.MemoryImport, source.ID, map[string]any{
		"sourceAgent": source.Name, "imported": res.Imported, "updated": res.Updated, "skipped": res.Skipped,
	})
}

type newAgentMemoryImport struct {
	source db.Agent
	result memory.ImportResult
}

// importNewAgentMemories checks source access and stores the copies in the
// same transaction as agent creation.
func (a *API) importNewAgentMemories(ctx context.Context, q *db.Queries, targetID, sourceID string) (newAgentMemoryImport, error) {
	u := me(ctx)
	src, err := (authz.Checker{Q: q}).Agent(ctx, u.ID, sourceID, authz.AgentRead)
	if err != nil {
		return newAgentMemoryImport{}, err
	}
	res, err := a.memSvc().ImportAgentTx(ctx, q, memory.ImportAgentParams{
		TargetAgentID: targetID,
		SourceAgentID: src.Row.Agent.ID,
		Mode:          memory.ImportModeDuplicate,
		ActorID:       u.ID,
		ActorName:     u.Name,
	})
	return newAgentMemoryImport{source: src.Row.Agent, result: res}, err
}
