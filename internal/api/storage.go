package api

import (
	"context"
	"errors"
	"math"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/project"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/storage"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

func i64(v uint64) int64 { return int64(min(v, math.MaxInt64)) }

func apiDiskUsage(u storage.DiskUsage) *gen.AgentDiskUsage {
	return &gen.AgentDiskUsage{
		HomeUsedBytes: i64(u.HomeUsed), HomeTotalBytes: i64(u.HomeTotal),
		RootUsedBytes: i64(u.RootUsed), RootTotalBytes: i64(u.RootTotal),
		SampledAt: u.At.UTC(), Low: u.Low(),
	}
}

// diskUsage is the last reading of the agent's disks, if any.
func (a *API) diskUsage(agentID string) *gen.AgentDiskUsage {
	if u, ok := a.Disks.Usage(agentID); ok {
		return apiDiskUsage(u)
	}
	return nil
}

// inspected is a workspace of a machine with what uses it.
type inspected struct {
	ws     project.Workspace
	owners []db.AgentSession
	inUse  string
	err    error
}

// workspaces finds and inspects the workspaces of the agent's machine.
func (a *API) workspaces(ctx context.Context, ts *tunnel.Session, agentID string) ([]inspected, error) {
	wss, err := project.FindWorkspaces(ctx, ts)
	if err != nil {
		return nil, err
	}
	sessions, err := a.Store.ListAgentSessions(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]inspected, len(wss))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, ws := range wss {
		owners := storage.Owners(ws, sessions)
		out[i] = inspected{ws: ws, owners: owners, inUse: storage.InUse(owners, a.Sessions, a.Now(), 0)}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			out[i].err = project.Inspect(ctx, ts, &out[i].ws)
		}()
	}
	wg.Wait()
	return out, nil
}

// GetAgentStorage implements gen.StrictServerInterface.
func (a *API) GetAgentStorage(ctx context.Context, req gen.GetAgentStorageRequestObject) (gen.GetAgentStorageResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	out := gen.AgentStorage{Workspaces: []gen.StorageWorkspace{}, Caches: []gen.StorageCache{}, Disks: a.diskUsage(req.AgentId)}
	if infos, err := a.nodeInfos(ctx); err == nil {
		sb := acc.Row.Sandbox
		if n, ok := nodeByID(infos, sb.NodeID).SandboxDisk[sb.DriverID]; ok && sb.DriverID != "" {
			b := i64(n)
			out.NodeBytes = &b
		}
	}
	if sandbox.Phase(acc.Row.Sandbox.State) != sandbox.PhaseRunning {
		return gen.GetAgentStorage200JSONResponse(out), nil
	}
	ts, err := a.session(ctx, req.AgentId)
	if errors.Is(err, tunnel.ErrNotConnected) {
		return gen.GetAgentStorage200JSONResponse(out), nil
	} else if err != nil {
		return nil, err
	}
	out.Running = true
	if st, err := ts.Stats(ctx); err == nil && (st.HomeTotalBytes > 0 || st.RootTotalBytes > 0) {
		a.Disks.Record(req.AgentId, st)
		out.Disks = apiDiskUsage(storage.DiskUsage{
			HomeUsed: st.HomeUsedBytes, HomeTotal: st.HomeTotalBytes, RootUsed: st.RootUsedBytes, RootTotal: st.RootTotalBytes, At: a.Now(),
		})
	}
	wss, err := a.workspaces(ctx, ts, req.AgentId)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(wss)+len(storage.Caches))
	for _, w := range wss {
		paths = append(paths, w.ws.Path)
	}
	for _, c := range storage.Caches {
		paths = append(paths, c.Path)
	}
	sizes, err := storage.Sizes(ctx, ts, paths)
	if err != nil {
		out.Error = opt("sizes: " + err.Error())
	}
	projects := map[string]db.Project{}
	for _, w := range wss {
		g := gen.StorageWorkspace{
			Path: w.ws.Path, Kind: gen.StorageWorkspaceKind(w.ws.Kind), Branch: w.ws.Branch,
			Threads: []gen.StorageThread{}, Problems: w.ws.Problems(),
		}
		if w.err != nil {
			g.Problems = append(g.Problems, "could not look into it: "+w.err.Error())
		}
		if g.Problems == nil {
			g.Problems = []string{}
		}
		if n, ok := sizes[w.ws.Path]; ok {
			g.SizeBytes = &n
		}
		if w.inUse != "" {
			g.InUse = &w.inUse
		}
		g.Removable = w.inUse == "" && len(g.Problems) == 0
		for _, o := range w.owners {
			g.Threads = append(g.Threads, gen.StorageThread{Id: o.ID, Title: o.Title, Settled: o.SettledAt.Valid})
			if o.ProjectID != "" && g.ProjectId == nil {
				p, ok := projects[o.ProjectID]
				if !ok {
					if p, err = a.Store.GetProject(ctx, o.ProjectID); err == nil {
						projects[o.ProjectID] = p
						ok = true
					}
				}
				if ok {
					g.ProjectId, g.ProjectName = &p.ID, &p.Name
				}
			}
		}
		out.Workspaces = append(out.Workspaces, g)
	}
	// The largest first: that is where the space goes.
	sort.SliceStable(out.Workspaces, func(i, j int) bool {
		return deref(out.Workspaces[i].SizeBytes) > deref(out.Workspaces[j].SizeBytes)
	})
	for _, c := range storage.Caches {
		if n, ok := sizes[c.Path]; ok && n > 0 {
			out.Caches = append(out.Caches, gen.StorageCache{Id: c.ID, Name: c.Name, Path: c.Path, SizeBytes: n})
		}
	}
	sort.SliceStable(out.Caches, func(i, j int) bool { return out.Caches[i].SizeBytes > out.Caches[j].SizeBytes })
	return gen.GetAgentStorage200JSONResponse(out), nil
}

// RemoveAgentWorkspace implements gen.StrictServerInterface.
func (a *API) RemoveAgentWorkspace(ctx context.Context, req gen.RemoveAgentWorkspaceRequestObject) (gen.RemoveAgentWorkspaceResponseObject, error) {
	if req.Body == nil {
		return nil, badRequest("body is required")
	}
	p, err := cleanRelPath("path", req.Body.Path)
	if err != nil {
		return nil, err
	}
	ts, ag, err := a.connectedAgent(ctx, req.AgentId, authz.AgentFilesWrite)
	if err != nil {
		return nil, err
	}
	wss, err := a.workspaces(ctx, ts, ag.ID)
	if err != nil {
		return nil, err
	}
	for _, w := range wss {
		if w.ws.Path != p {
			continue
		}
		if w.inUse != "" {
			return nil, errStatus(http.StatusConflict, "the workspace stays: "+w.inUse)
		}
		force := deref(req.Body.Force)
		if w.err != nil && !force {
			return nil, w.err
		}
		if err := storage.Remove(ctx, ts, w.ws, w.owners, force, a.Sessions); err != nil {
			return nil, err
		}
		a.record(ctx, ag, audit.StorageWorkspaceRemove, w.ws.Path, map[string]any{"kind": w.ws.Kind, "branch": w.ws.Branch, "force": force})
		return gen.RemoveAgentWorkspace204Response{}, nil
	}
	return nil, errStatus(http.StatusNotFound, "no such workspace")
}

// CleanupAgentWorkspaces implements gen.StrictServerInterface.
func (a *API) CleanupAgentWorkspaces(ctx context.Context, req gen.CleanupAgentWorkspacesRequestObject) (gen.CleanupAgentWorkspacesResponseObject, error) {
	ts, ag, err := a.connectedAgent(ctx, req.AgentId, authz.AgentFilesWrite)
	if err != nil {
		return nil, err
	}
	wss, err := a.workspaces(ctx, ts, ag.ID)
	if err != nil {
		return nil, err
	}
	out := gen.CleanupAgentWorkspaces200JSONResponse{Removed: []string{}}
	for _, w := range wss {
		if w.err != nil || w.inUse != "" || len(w.ws.Problems()) > 0 {
			continue
		}
		if err := storage.Remove(ctx, ts, w.ws, w.owners, false, a.Sessions); err != nil {
			continue
		}
		a.record(ctx, ag, audit.StorageWorkspaceRemove, w.ws.Path, map[string]any{"kind": w.ws.Kind, "branch": w.ws.Branch})
		out.Removed = append(out.Removed, w.ws.Path)
	}
	return out, nil
}

// ClearAgentCaches implements gen.StrictServerInterface.
func (a *API) ClearAgentCaches(ctx context.Context, req gen.ClearAgentCachesRequestObject) (gen.ClearAgentCachesResponseObject, error) {
	if req.Body == nil || len(req.Body.Ids) == 0 {
		return nil, badRequest("ids is required")
	}
	var caches []storage.Cache
	for _, id := range req.Body.Ids {
		c, ok := storage.CacheByID(id)
		if !ok {
			return nil, badRequest("unknown cache " + id)
		}
		caches = append(caches, c)
	}
	ts, ag, err := a.connectedAgent(ctx, req.AgentId, authz.AgentFilesWrite)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	for _, c := range caches {
		if err := storage.Clear(ctx, ts, c); err != nil {
			return nil, err
		}
	}
	a.record(ctx, ag, audit.StorageCacheClear, ag.ID, map[string]any{"caches": req.Body.Ids})
	return gen.ClearAgentCaches204Response{}, nil
}
