package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

func apiReviewComment(r db.SessionReviewComment) gen.SessionReviewComment {
	out := gen.SessionReviewComment{
		Id:        r.ID,
		SessionId: r.SessionID,
		UserId:    r.UserID,
		UserName:  r.UserName,
		FilePath:  r.FilePath,
		StartLine: int(r.StartLine),
		EndLine:   int(r.EndLine),
		Side:      gen.ReviewCommentSide(r.Side),
		Body:      r.Body,
		CreatedAt: ts(r.CreatedAt),
	}
	if r.ResolvedAt.Valid {
		ra := ts(r.ResolvedAt.Int64)
		out.ResolvedAt = &ra
	}
	return out
}

func (a *API) broadcastReviewComments(ctx context.Context, sessionID string) {
	rows, err := a.Store.ListSessionReviewComments(ctx, sessionID)
	if err != nil {
		return
	}
	list := make([]gen.SessionReviewComment, 0, len(rows))
	for _, r := range rows {
		list = append(list, apiReviewComment(r))
	}
	a.Sessions.BroadcastNotice(sessionID, "review_comments_updated", map[string]any{
		"sessionId": sessionID,
		"comments":  list,
	})
}

// ListSessionReviewComments implements gen.StrictServerInterface.
func (a *API) ListSessionReviewComments(ctx context.Context, req gen.ListSessionReviewCommentsRequestObject) (gen.ListSessionReviewCommentsResponseObject, error) {
	acc, err := a.authz.Session(ctx, me(ctx).ID, req.SessionId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	rows, err := a.Store.ListSessionReviewComments(ctx, acc.Session.ID)
	if err != nil {
		return nil, err
	}
	out := gen.ListSessionReviewComments200JSONResponse{}
	for _, r := range rows {
		out = append(out, apiReviewComment(r))
	}
	return out, nil
}

// CreateSessionReviewComment implements gen.StrictServerInterface.
func (a *API) CreateSessionReviewComment(ctx context.Context, req gen.CreateSessionReviewCommentRequestObject) (gen.CreateSessionReviewCommentResponseObject, error) {
	acc, err := a.authz.Session(ctx, me(ctx).ID, req.SessionId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, badRequest("body is required")
	}
	filePath := strings.TrimSpace(req.Body.FilePath)
	if filePath == "" || len(filePath) > 512 {
		return nil, badRequest("filePath must be 1 to 512 characters")
	}
	if req.Body.StartLine < 1 || req.Body.EndLine < req.Body.StartLine {
		return nil, badRequest("invalid line range")
	}
	body := strings.TrimSpace(req.Body.Body)
	if body == "" || len(body) > 8192 {
		return nil, badRequest("body must be 1 to 8192 characters")
	}
	side := string(gen.ReviewCommentSideNew)
	if req.Body.Side != nil && *req.Body.Side != "" {
		if *req.Body.Side != gen.ReviewCommentSideNew && *req.Body.Side != gen.ReviewCommentSideOld {
			return nil, badRequest("side must be new or old")
		}
		side = string(*req.Body.Side)
	}
	u := me(ctx)
	row := db.SessionReviewComment{
		ID:        id.New("rc"),
		SessionID: acc.Session.ID,
		UserID:    u.ID,
		UserName:  u.Name,
		FilePath:  filePath,
		StartLine: int64(req.Body.StartLine),
		EndLine:   int64(req.Body.EndLine),
		Side:      side,
		Body:      body,
		CreatedAt: a.Now().Unix(),
	}
	if err := a.Store.CreateSessionReviewComment(ctx, db.CreateSessionReviewCommentParams{
		ID:        row.ID,
		SessionID: row.SessionID,
		UserID:    row.UserID,
		UserName:  row.UserName,
		FilePath:  row.FilePath,
		StartLine: row.StartLine,
		EndLine:   row.EndLine,
		Side:      row.Side,
		Body:      row.Body,
		CreatedAt: row.CreatedAt,
	}); err != nil {
		return nil, err
	}
	a.broadcastReviewComments(ctx, acc.Session.ID)
	return gen.CreateSessionReviewComment201JSONResponse(apiReviewComment(row)), nil
}

// ResolveSessionReviewComment implements gen.StrictServerInterface.
func (a *API) ResolveSessionReviewComment(ctx context.Context, req gen.ResolveSessionReviewCommentRequestObject) (gen.ResolveSessionReviewCommentResponseObject, error) {
	u := me(ctx)
	acc, err := a.authz.Session(ctx, u.ID, req.SessionId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	row, err := a.Store.GetSessionReviewComment(ctx, db.GetSessionReviewCommentParams{
		ID:        req.CommentId,
		SessionID: acc.Session.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	// Author, collaborator, shared user, or owner may resolve a review comment.
	if row.UserID != u.ID && !authz.CanSession(acc.Role, authz.AgentPrompt) {
		return nil, authz.ErrForbidden
	}
	if !row.ResolvedAt.Valid {
		now := a.Now().Unix()
		if _, err := a.Store.ResolveSessionReviewComment(ctx, db.ResolveSessionReviewCommentParams{
			ResolvedAt: sql.NullInt64{Int64: now, Valid: true},
			ID:         row.ID,
			SessionID:  acc.Session.ID,
		}); err != nil {
			return nil, err
		}
		row.ResolvedAt = sql.NullInt64{Int64: now, Valid: true}
		a.broadcastReviewComments(ctx, acc.Session.ID)
	}
	return gen.ResolveSessionReviewComment200JSONResponse(apiReviewComment(row)), nil
}

// DeleteSessionReviewComment implements gen.StrictServerInterface.
func (a *API) DeleteSessionReviewComment(ctx context.Context, req gen.DeleteSessionReviewCommentRequestObject) (gen.DeleteSessionReviewCommentResponseObject, error) {
	u := me(ctx)
	acc, err := a.authz.Session(ctx, u.ID, req.SessionId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	row, err := a.Store.GetSessionReviewComment(ctx, db.GetSessionReviewCommentParams{
		ID:        req.CommentId,
		SessionID: acc.Session.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if row.UserID != u.ID && !authz.CanSession(acc.Role, authz.AgentPrompt) {
		return nil, authz.ErrForbidden
	}
	if _, err := a.Store.DeleteSessionReviewComment(ctx, db.DeleteSessionReviewCommentParams{
		ID:        row.ID,
		SessionID: acc.Session.ID,
	}); err != nil {
		return nil, err
	}
	a.broadcastReviewComments(ctx, acc.Session.ID)
	return gen.DeleteSessionReviewComment204Response{}, nil
}

// --- @teammate Handoff Notices ---

// teammates are the users an agent's thread can be handed off to: its owner
// and, for a team agent, the members of its team.
func (a *API) teammates(ctx context.Context, ag db.Agent) []db.User {
	var out []db.User
	if owner, err := a.Store.GetUser(ctx, ag.OwnerID); err == nil {
		out = append(out, owner)
	}
	if ag.TeamID == "" {
		return out
	}
	members, err := a.Store.ListTeamUsers(ctx, ag.TeamID)
	if err != nil {
		return out
	}
	for _, u := range members {
		if u.ID != ag.OwnerID && u.Disabled == 0 {
			out = append(out, u)
		}
	}
	return out
}

func matchTeammate(users []db.User, query string) (db.User, bool) {
	q := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(query), "@"))
	if q == "" {
		return db.User{}, false
	}
	lower := strings.ToLower(q)
	for _, u := range users {
		if strings.EqualFold(u.Email, lower) || strings.EqualFold(u.Name, lower) {
			return u, true
		}
	}
	// Also match unique first name or email local-part for convenient @bob mentions.
	var matches []db.User
	for _, u := range users {
		local, _, _ := strings.Cut(strings.ToLower(u.Email), "@")
		first := strings.ToLower(strings.Fields(u.Name)[0])
		if lower == local || (first != "" && lower == first) {
			matches = append(matches, u)
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return db.User{}, false
}

// HandoffSession implements gen.StrictServerInterface.
func (a *API) HandoffSession(ctx context.Context, req gen.HandoffSessionRequestObject) (gen.HandoffSessionResponseObject, error) {
	u := me(ctx)
	acc, err := a.authz.Session(ctx, u.ID, req.SessionId, authz.AgentPrompt)
	if err != nil {
		return nil, err
	}
	if req.Body == nil || strings.TrimSpace(req.Body.Target) == "" {
		return nil, badRequest("target is required")
	}
	note := strings.TrimSpace(deref(req.Body.Note))
	if len(note) > 1000 {
		return nil, badRequest("note must be at most 1000 characters")
	}
	teammates := a.teammates(ctx, acc.AgentRow.Agent)
	target, ok := matchTeammate(teammates, req.Body.Target)
	if !ok {
		return nil, errStatus(http.StatusNotFound, "no teammate with access to this thread matches "+strings.TrimSpace(req.Body.Target))
	}
	msg := fmt.Sprintf("%s handed off to @%s", u.Name, target.Name)
	if note != "" {
		msg += ": " + note
	}
	if err := a.Sessions.RecordNotice(ctx, acc.Session.ID, u.ID, map[string]any{
		"kind":    "handoff",
		"message": msg,
		"from":    map[string]string{"id": u.ID, "name": u.Name},
		"to":      map[string]string{"id": target.ID, "name": target.Name, "email": target.Email},
		"note":    note,
	}); err != nil {
		return nil, err
	}
	a.record(ctx, acc.AgentRow.Agent, audit.SessionHandoff, acc.Session.ID, map[string]any{
		"toUserId": target.ID, "toEmail": target.Email, "note": note,
	})
	return gen.HandoffSession200JSONResponse{
		To:      apiUser(target),
		Message: msg,
	}, nil
}

var mentionRe = regexp.MustCompile(`(?:^|[\s(])@([A-Za-z0-9._%+\-]+(?:@[A-Za-z0-9.\-]+\.[A-Za-z]{2,})?)`)

// recordMentionHandoffs scans a prompt for @teammate mentions matching a
// teammate with access to the thread and appends a clean handoff notice.
func (a *API) recordMentionHandoffs(ctx context.Context, sess db.AgentSession, actor db.User, text string) {
	if !strings.Contains(text, "@") {
		return
	}
	matches := mentionRe.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return
	}
	ag, err := a.Store.GetAgent(ctx, sess.AgentID)
	if err != nil {
		return
	}
	teammates := a.teammates(ctx, ag)
	notified := map[string]bool{actor.ID: true}
	for _, m := range matches {
		token := strings.TrimRight(m[1], ".,;:!?")
		target, ok := matchTeammate(teammates, token)
		if !ok || notified[target.ID] {
			continue
		}
		notified[target.ID] = true
		msg := fmt.Sprintf("%s handed off to @%s", actor.Name, target.Name)
		_ = a.Sessions.RecordNotice(ctx, sess.ID, actor.ID, map[string]any{
			"kind":    "handoff",
			"message": msg,
			"from":    map[string]string{"id": actor.ID, "name": actor.Name},
			"to":      map[string]string{"id": target.ID, "name": target.Name, "email": target.Email},
		})
	}
}
