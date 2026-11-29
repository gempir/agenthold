package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/apps"
	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/node"
	"github.com/gempir/agenthold/internal/sandbox"
)

func apiMove(mv sandbox.Move, infos []node.Info) gen.AgentMove {
	out := gen.AgentMove{
		Id: mv.ID, AgentId: mv.AgentID,
		FromNodeId: mv.FromNode, FromNodeName: nodeByID(infos, mv.FromNode).Name,
		ToNodeId: mv.ToNode, ToNodeName: nodeByID(infos, mv.ToNode).Name,
		State: gen.AgentMoveState(mv.State), DoneBytes: mv.DoneBytes, TotalBytes: mv.TotalBytes,
		WasRunning: mv.WasRunning, StartedAt: mv.StartedAt.UTC(),
	}
	if mv.Error != "" {
		out.Error = &mv.Error
	}
	if mv.Warning != "" {
		out.Warning = &mv.Warning
	}
	if !mv.FinishedAt.IsZero() {
		t := mv.FinishedAt.UTC()
		out.FinishedAt = &t
	}
	if !mv.CopyStartedAt.IsZero() && mv.DoneBytes > 0 {
		end := time.Now()
		if !mv.FinishedAt.IsZero() {
			end = mv.FinishedAt
		}
		if secs := end.Sub(mv.CopyStartedAt).Seconds(); secs > 0 {
			rate := float32(float64(mv.DoneBytes) / secs)
			out.BytesPerSecond = &rate
		}
	}
	return out
}

// GetAgentMove implements gen.StrictServerInterface.
func (a *API) GetAgentMove(ctx context.Context, req gen.GetAgentMoveRequestObject) (gen.GetAgentMoveResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	mv, ok := a.Sandboxes.GetMove(req.AgentId)
	if !ok {
		return nil, errNotFound
	}
	infos, err := a.nodeInfos(ctx)
	if err != nil {
		return nil, err
	}
	return gen.GetAgentMove200JSONResponse(apiMove(mv, infos)), nil
}

// MoveAgent implements gen.StrictServerInterface.
func (a *API) MoveAgent(ctx context.Context, req gen.MoveAgentRequestObject) (gen.MoveAgentResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if req.Body == nil || strings.TrimSpace(req.Body.NodeId) == "" {
		return nil, badRequest("nodeId is required")
	}
	row, err := a.Store.GetAgentWithSandbox(ctx, req.AgentId)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	} else if err != nil {
		return nil, err
	}
	ag := row.Agent
	if ag.Kind == apps.KindApp {
		return nil, errStatus(http.StatusConflict, "apps cannot be moved; only agents can")
	}
	if a.Sessions.AgentBusy(ag.ID) {
		return nil, sandbox.ErrBusyMove
	}
	var arches []string
	if a.Images != nil {
		if arches, err = a.Images.ReadyArchesFor(ctx, ag.ImageID, ag.ImageRevision); err != nil {
			return nil, err
		}
		if ag.ImageID != "" && ag.ImageRevision != 0 && len(arches) == 0 {
			return nil, errStatus(http.StatusConflict, "the machine's image has no ready build to move it with")
		}
	}
	place, err := a.Sandboxes.PlaceNew(ctx, sandbox.PlaceRequest{
		NodeID: strings.TrimSpace(req.Body.NodeId), MemoryMB: ag.MemoryMb, AllowedArches: arches,
	})
	if err != nil {
		return nil, err
	}
	mv, err := a.Sandboxes.Move(ctx, ag.ID, place)
	if err != nil {
		return nil, err
	}
	infos, err := a.nodeInfos(ctx)
	if err != nil {
		return nil, err
	}
	out := apiMove(mv, infos)
	a.record(ctx, ag, audit.AgentMove, ag.Name, map[string]any{"from": out.FromNodeName, "to": out.ToNodeName})
	return gen.MoveAgent202JSONResponse(out), nil
}

// CancelAgentMove implements gen.StrictServerInterface.
func (a *API) CancelAgentMove(ctx context.Context, req gen.CancelAgentMoveRequestObject) (gen.CancelAgentMoveResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if err := a.Sandboxes.CancelMove(req.AgentId); err != nil {
		return nil, err
	}
	return gen.CancelAgentMove204Response{}, nil
}
