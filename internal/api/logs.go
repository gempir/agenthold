package api

import (
	"context"

	"github.com/gempir/agenthold/internal/activity"
	"github.com/gempir/agenthold/internal/api/gen"
)

// GetAdminLogs implements gen.StrictServerInterface.
func (a *API) GetAdminLogs(ctx context.Context, req gen.GetAdminLogsRequestObject) (gen.GetAdminLogsResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	q := activity.ServerQuery{}
	p := req.Params
	if p.After != nil {
		q.After = *p.After
	}
	if p.Level != nil {
		q.MinLevel = string(*p.Level)
	}
	if p.Type != nil {
		q.Types = *p.Type
	}
	if p.Agent != nil {
		q.Agent = *p.Agent
	}
	if p.Q != nil {
		q.Text = *p.Q
	}
	if p.Limit != nil {
		q.Limit = *p.Limit
	}
	entries, types := a.ServerLog.Query(q)
	out := gen.AdminLogs{Entries: []gen.ServerLogEntry{}, Types: types}
	for _, e := range entries {
		le := gen.ServerLogEntry{Seq: e.Seq, At: e.At.UTC(), Level: gen.ServerLogEntryLevel(e.Level), Type: e.Type, Message: e.Message}
		if e.Agent != "" {
			agent := e.Agent
			le.Agent = &agent
		}
		out.Entries = append(out.Entries, le)
	}
	return gen.GetAdminLogs200JSONResponse(out), nil
}
