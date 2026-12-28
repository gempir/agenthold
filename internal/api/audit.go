package api

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/store/db"
)

// record writes an audit entry for an agent action by the current user.
func (a *API) record(ctx context.Context, ag db.Agent, action, target string, details map[string]any) {
	a.Audit.Record(ctx, audit.Entry{
		AgentID: ag.ID, UserID: me(ctx).ID,
		Action: action, Target: target, Details: details,
	})
}

// ListAgentAudit implements gen.StrictServerInterface.
func (a *API) ListAgentAudit(ctx context.Context, req gen.ListAgentAuditRequestObject) (gen.ListAgentAuditResponseObject, error) {
	if _, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentReadAudit); err != nil {
		return nil, err
	}
	before := int64(math.MaxInt64)
	if req.Params.Before != nil {
		before = *req.Params.Before
	}
	limit := 100
	if req.Params.Limit != nil {
		limit = min(max(*req.Params.Limit, 1), 500)
	}
	rows, err := a.Store.ListAgentAudit(ctx, db.ListAgentAuditParams{AgentID: req.AgentId, ID: before, Limit: int64(limit)})
	if err != nil {
		return nil, err
	}
	users := map[string]gen.User{}
	out := gen.ListAgentAudit200JSONResponse{}
	for _, r := range rows {
		u, ok := users[r.UserID]
		if !ok {
			if du, err := a.Store.GetUser(ctx, r.UserID); err == nil {
				u = apiUser(du)
			} else {
				u = gen.User{Id: r.UserID, Name: "(deleted user)"}
			}
			users[r.UserID] = u
		}
		var details map[string]any
		_ = json.Unmarshal([]byte(r.Details), &details)
		out = append(out, gen.AuditEntry{Id: r.ID, At: time.UnixMilli(r.At).UTC(), User: u, Action: r.Action, Target: r.Target, Details: details})
	}
	return out, nil
}
