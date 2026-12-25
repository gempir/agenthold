package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/go-chi/chi/v5"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/harnessupdate"
	"github.com/gempir/agenthold/internal/logins"
	"github.com/gempir/agenthold/internal/node"
	"github.com/gempir/agenthold/internal/sandbox"
	"github.com/gempir/agenthold/internal/session"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

// ListHarnesses implements gen.StrictServerInterface.
func (a *API) ListHarnesses(ctx context.Context, _ gen.ListHarnessesRequestObject) (gen.ListHarnessesResponseObject, error) {
	out := gen.ListHarnesses200JSONResponse{}
	builtinSrc := gen.HarnessTypeSource("builtin")
	for _, h := range harness.List(a.ShowTestHarness) {
		proto := gen.HarnessTypeProtocol(h.EffectiveProtocol())
		out = append(out, gen.HarnessType{
			Id:            h.ID,
			Name:          h.Name,
			Default:       h.ID == harness.Default,
			AccountLogins: h.Login != nil,
			Source:        &builtinSrc,
			Protocol:      &proto,
			Description:   opt(h.Description),
			Version:       opt(h.Version),
			IconUrl:       opt(h.IconURL),
		})
	}
	if u := me(ctx); u != nil {
		rows, err := a.Store.ListCustomHarnessesByOwner(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		acpProto := gen.HarnessTypeProtocol(harness.ProtocolACP)
		for _, r := range rows {
			src := gen.HarnessTypeSource(r.Kind)
			out = append(out, gen.HarnessType{
				Id:            r.ID,
				Name:          r.Name,
				Default:       false,
				AccountLogins: false,
				Source:        &src,
				Protocol:      &acpProto,
				Description:   opt(r.Description),
				Version:       opt(r.RegistryVersion),
				IconUrl:       opt(r.IconUrl),
			})
		}
	}
	return out, nil
}

// GetHarness implements gen.StrictServerInterface.
func (a *API) GetHarness(ctx context.Context, req gen.GetHarnessRequestObject) (gen.GetHarnessResponseObject, error) {
	connect := req.Params.Connect != nil && *req.Params.Connect
	action := authz.AgentRead
	if connect {
		action = authz.AgentPrompt
	}
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, action)
	if err != nil {
		return nil, err
	}
	info, err := a.Sessions.Harness(ctx, req.AgentId, connect)
	if err != nil {
		return nil, errStatus(http.StatusConflict, err.Error())
	}
	return gen.GetHarness200JSONResponse(a.harnessState(ctx, acc.Row.Agent, info)), nil
}

// harnessState describes info as the API's HarnessState.
func (a *API) harnessState(ctx context.Context, ag db.Agent, info session.HarnessInfo) gen.HarnessState {
	out := gen.HarnessState{
		Harness: ag.Harness, Connected: info.Connected, UpdatePending: info.UpdatePending, AgentName: info.AgentName,
		AgentVersion: info.AgentVer, LoadSession: info.LoadSession, AuthMethods: []gen.AuthMethodInfo{},
	}
	ad, _, _ := a.resolveAdapter(ctx, ag.Harness)
	team := logins.IsTeamAgent(ag)
	for _, m := range info.AuthMethods {
		if ad == nil {
			break
		}
		if am, ok := harness.DescribeAuth(ad, m); ok {
			if team && (am.Type == "terminal" || am.ID == "oauth-personal") {
				continue
			}
			out.AuthMethods = append(out.AuthMethods, gen.AuthMethodInfo{Id: am.ID, Name: am.Name, Description: am.Description, Type: am.Type})
		}
	}
	return out
}

// UpdateAgentHarness implements gen.StrictServerInterface.
func (a *API) UpdateAgentHarness(ctx context.Context, req gen.UpdateAgentHarnessRequestObject) (gen.UpdateAgentHarnessResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentConfigure)
	if err != nil {
		return nil, err
	}
	up, err := a.Sessions.UpdateHarness(ctx, req.AgentId, acc.Row.Agent.Harness)
	if err != nil {
		return nil, errStatus(http.StatusConflict, err.Error())
	}
	info, err := a.Sessions.Harness(ctx, req.AgentId, false)
	if err != nil {
		return nil, errStatus(http.StatusConflict, err.Error())
	}
	res := gen.UpdateAgentHarness200JSONResponse{Restarted: up.Restarted}
	res.Harness = a.harnessState(ctx, acc.Row.Agent, info)
	return res, nil
}

// installedHarnessIDs lists the harnesses installed on the agent, its primary one first.
func (a *API) installedHarnessIDs(ctx context.Context, ag db.Agent) ([]string, error) {
	ids, err := a.Store.ListAgentHarnesses(ctx, ag.ID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(ids, ag.Harness) {
		ids = append([]string{ag.Harness}, ids...)
	}
	return ids, nil
}

// CheckAgentHarnesses implements gen.StrictServerInterface: it looks for new
// releases and reports, per installed harness, what runs and what it could be
// updated to. It changes nothing in the sandbox and does not wake the agent.
func (a *API) CheckAgentHarnesses(ctx context.Context, req gen.CheckAgentHarnessesRequestObject) (gen.CheckAgentHarnessesResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentConfigure)
	if err != nil {
		return nil, err
	}
	ag := acc.Row.Agent
	out := gen.CheckAgentHarnesses200JSONResponse{Harnesses: []gen.HarnessUpdateCheck{}}
	states := map[string]harnessupdate.State{}
	if a.HarnessVersions != nil {
		if err := a.HarnessVersions.Check(ctx, ""); err != nil {
			msg := err.Error()
			out.CheckError = &msg
		}
		if list, err := a.HarnessVersions.List(ctx); err == nil {
			for _, st := range list {
				states[st.HarnessID] = st
			}
		}
	}
	ids, err := a.installedHarnessIDs(ctx, ag)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		name := id
		if ad, ok, _ := a.resolveAdapter(ctx, id); ok && ad != nil {
			name = ad.Name
		}
		r := gen.HarnessUpdateCheck{Harness: id, Name: name}
		if st, ok := states[id]; ok && st.Updatable {
			r.Managed = true
			r.Version, r.Running = a.Sessions.RunningHarnessVersion(ag.ID, id)
			if !r.Running {
				r.Version = st.ImageVersion // what a sleeping sandbox starts from, as far as the server knows
			}
			// The version an update installs: the newest release seen, never older than the selected one.
			r.Latest = st.Version
			if st.LatestVersion != "" && harnessupdate.Compare(st.LatestVersion, r.Latest) > 0 {
				r.Latest = st.LatestVersion
			}
			r.UpdateAvailable = r.Version != "" && harnessupdate.Compare(r.Latest, r.Version) > 0
		}
		out.Harnesses = append(out.Harnesses, r)
	}
	return out, nil
}

// UpdateAgentHarnesses implements gen.StrictServerInterface: it looks for new
// releases of the built-in harnesses and brings each harness installed on the
// agent to the selected version.
func (a *API) UpdateAgentHarnesses(ctx context.Context, req gen.UpdateAgentHarnessesRequestObject) (gen.UpdateAgentHarnessesResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentConfigure)
	if err != nil {
		return nil, err
	}
	ag := acc.Row.Agent
	out := gen.UpdateAgentHarnesses200JSONResponse{Harnesses: []gen.HarnessUpdateResult{}}
	if a.HarnessVersions != nil {
		if err := a.HarnessVersions.Check(ctx, ""); err != nil {
			msg := err.Error()
			out.CheckError = &msg // the selected versions still apply
		}
	}
	ids, err := a.installedHarnessIDs(ctx, ag)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		name := id
		if ad, ok, _ := a.resolveAdapter(ctx, id); ok && ad != nil {
			name = ad.Name
		}
		r := gen.HarnessUpdateResult{Harness: id, Name: name}
		up, err := a.Sessions.UpdateHarness(ctx, ag.ID, id)
		r.Managed, r.Restarted = up.Managed, up.Restarted
		r.Before, r.After = up.Before, up.After
		if err != nil {
			msg := err.Error()
			r.Error = &msg
		}
		out.Harnesses = append(out.Harnesses, r)
	}
	return out, nil
}

// loginCommand returns the command that runs a terminal login method.
func (a *API) loginCommand(ctx context.Context, agent db.Agent, methodID string) ([]string, map[string]string, error) {
	if logins.IsTeamAgent(agent) {
		return nil, nil, errStatus(http.StatusForbidden, "team agents cannot sign in inside the sandbox; use team or organization API credentials instead")
	}
	info, err := a.Sessions.Harness(ctx, agent.ID, true)
	if err != nil {
		return nil, nil, err
	}
	ad, ok, err := a.resolveAdapter(ctx, agent.Harness)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, errors.New("unknown harness")
	}
	argv, env, ok := harness.LoginCommand(ad, harness.Config{Model: agent.Model}, info.AuthMethods, methodID)
	if !ok {
		return nil, nil, errStatus(http.StatusNotFound, "unknown login method")
	}
	return argv, env, nil
}

func (a *API) apiSession(ctx context.Context, s db.AgentSession) (gen.Session, error) {
	qcount, _ := a.Store.CountSessionQueuedMessages(ctx, s.ID)
	return a.apiSessionWith(ctx, s, "", int(qcount))
}

func (a *API) apiSessionWith(ctx context.Context, s db.AgentSession, agentHarness string, queuedCount int) (gen.Session, error) {
	u, err := a.Store.GetUser(ctx, s.CreatedBy)
	if err != nil {
		return gen.Session{}, err
	}
	pm := gen.PermissionMode(session.NormalizePermissionMode(s.PermissionMode))
	pk := gen.SessionParentKind(s.ParentKind)
	qc := queuedCount
	out := gen.Session{
		Id: s.ID, AgentId: s.AgentID, Title: s.Title, Running: a.Sessions.Running(s.ID),
		CreatedBy: apiUser(u), CreatedAt: ts(s.CreatedAt), UpdatedAt: ts(s.UpdatedAt),
		PermissionMode: &pm, ParentKind: &pk, QueuedCount: &qc,
	}
	if s.LastTurnFailed {
		f := true
		out.LastTurnFailed = &f
	}
	if tasks := a.Sessions.BackgroundTasks(s.ID); len(tasks) > 0 {
		bt := make([]gen.BackgroundTask, len(tasks))
		for i, t := range tasks {
			bt[i] = gen.BackgroundTask{StartedAt: t.StartedAt.UTC()}
			if t.Description != "" {
				d := t.Description
				bt[i].Description = &d
			}
		}
		out.BackgroundTasks = &bt
	}
	if r := a.Sessions.RetryState(s.ID); r != nil {
		st := gen.SessionRetryStatus(r.Status)
		sr := gen.SessionRetry{
			Attempt:     r.Attempt,
			MaxAttempts: r.MaxAttempts,
			Status:      st,
		}
		if r.Reason != "" {
			sr.Reason = &r.Reason
		}
		if !r.RetryAt.IsZero() {
			at := r.RetryAt.UTC()
			sr.RetryAt = &at
		}
		out.Retry = &sr
	}
	if p := a.Sessions.PauseState(s.ID); p != nil {
		out.Paused = &gen.SessionPause{
			Reason:   p.Reason,
			PausedAt: p.PausedAt.UTC(),
		}
	}
	if s.PinnedAt.Valid {
		p := ts(s.PinnedAt.Int64)
		out.PinnedAt = &p
	}
	if s.SnoozedUntil.Valid {
		if s.SnoozedUntil.Int64 == 0 {
			sn := true
			out.Snoozed = &sn
		} else if s.SnoozedUntil.Int64 > a.Now().Unix() {
			sn := true
			u := ts(s.SnoozedUntil.Int64)
			out.Snoozed = &sn
			out.SnoozedUntil = &u
		}
	}
	if s.WakeAt.Valid {
		w := ts(s.WakeAt.Int64)
		out.WakesAt = &w
	}
	if s.SettledAt.Valid {
		at, by := ts(s.SettledAt.Int64), settledBy(s.SettledBy)
		out.SettledAt, out.SettledBy = &at, &by
	}
	if c := session.OwnChoice(s); !c.Empty() {
		m := apiChoice(c)
		out.Model = &m
	}
	if s.Cwd != "" {
		cwd := s.Cwd
		out.Cwd = &cwd
	}
	if s.GitProject != "" || s.GitBranch != "" {
		out.Git = &gen.SessionGit{Project: s.GitProject, Branch: s.GitBranch}
		if s.GitRepoPath != "" {
			p := s.GitRepoPath
			out.Git.RepoPath = &p
		}
	}
	if s.ProjectID != "" {
		if p, err := a.Store.GetProject(ctx, s.ProjectID); err == nil {
			out.Project = &gen.SessionProject{Id: p.ID, Name: p.Name, Direct: s.ProjectBranch == "", Branch: opt(s.ProjectBranch)}
		}
	}
	effectiveHarness := s.Harness
	if effectiveHarness == "" {
		if agentHarness != "" {
			effectiveHarness = agentHarness
		} else if ag, err := a.Store.GetAgent(ctx, s.AgentID); err == nil {
			effectiveHarness = ag.Harness
		}
	}
	if effectiveHarness != "" {
		h := effectiveHarness
		out.Harness = &h
	}
	if s.OriginAgentID != "" {
		name := "(deleted agent)"
		if ag, err := a.Store.GetAgent(ctx, s.OriginAgentID); err == nil {
			name = ag.Name
		}
		var parentTitle *string
		if s.OriginSessionID != "" {
			if ps, err := a.Store.GetAgentSession(ctx, s.OriginSessionID); err == nil && ps.Title != "" {
				parentTitle = &ps.Title
			}
		}
		out.Origin = &struct {
			AgentId      string  `json:"agentId"`
			AgentName    string  `json:"agentName"`
			SessionId    string  `json:"sessionId"`
			SessionTitle *string `json:"sessionTitle,omitempty"`
		}{AgentId: s.OriginAgentID, AgentName: name, SessionId: s.OriginSessionID, SessionTitle: parentTitle}
	}
	if caller := me(ctx); caller != nil {
		if ag, err := a.Store.GetAgent(ctx, s.AgentID); err == nil {
			if sr, _, err := a.authz.SessionRoleOf(ctx, caller.ID, s, ag); err == nil && sr.Valid() {
				r := gen.SessionAccessRole(sr)
				out.ShareRole = &r
			}
		}
	}
	return out, nil
}

// sessionAccess loads a session after checking thread-level (or agent-level)
// access. Maps authz.AgentRead -> SessionRead and authz.AgentPrompt -> SessionPrompt.
func (a *API) sessionAccess(ctx context.Context, sessionID string, action authz.Action) (db.AgentSession, error) {
	sa := authz.SessionRead
	if action != authz.AgentRead {
		sa = authz.SessionPrompt
	}
	acc, err := a.authz.Session(ctx, me(ctx).ID, sessionID, sa)
	return acc.Session, err
}

// ListSessions implements gen.StrictServerInterface.
func (a *API) ListSessions(ctx context.Context, req gen.ListSessionsRequestObject) (gen.ListSessionsResponseObject, error) {
	u := me(ctx)
	acc, err := a.authz.Agent(ctx, u.ID, req.AgentId, authz.AgentRead)
	if err != nil {
		if !errors.Is(err, authz.ErrNotFound) {
			return nil, err
		}
		// Thread-only viewers/collaborators see ONLY the sessions explicitly shared with them.
		sharedRows, serr := a.Store.ListUserSharedSessionsForAgent(ctx, db.ListUserSharedSessionsForAgentParams{
			AgentID: req.AgentId,
			UserID:  u.ID,
		})
		if serr != nil {
			return nil, serr
		}
		if len(sharedRows) == 0 {
			return nil, authz.ErrNotFound
		}
		ag, aerr := a.Store.GetAgent(ctx, req.AgentId)
		if aerr != nil {
			return nil, authz.ErrNotFound
		}
		out := gen.ListSessions200JSONResponse{}
		for _, r := range sharedRows {
			qcount, _ := a.Store.CountSessionQueuedMessages(ctx, r.AgentSession.ID)
			s, err := a.apiSessionWith(ctx, r.AgentSession, ag.Harness, int(qcount))
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
		// Native transcripts inherit read access from the thread that ran them.
		for i := 0; i < len(out); i++ {
			children, err := a.Store.ListChildSessions(ctx, out[i].Id)
			if err != nil {
				return nil, err
			}
			for _, child := range children {
				if child.ParentKind != db.ClaudeSubagent || child.AgentID != req.AgentId {
					continue
				}
				s, err := a.apiSessionWith(ctx, child, ag.Harness, 0)
				if err != nil {
					return nil, err
				}
				out = append(out, s)
			}
		}
		return out, nil
	}
	rows, err := a.Store.ListAgentSessions(ctx, req.AgentId)
	if err != nil {
		return nil, err
	}
	qcounts := map[string]int{}
	if counts, err := a.Store.CountAgentQueuedMessages(ctx, req.AgentId); err == nil {
		for _, c := range counts {
			qcounts[c.SessionID] = int(c.Count)
		}
	}
	out := gen.ListSessions200JSONResponse{}
	for _, r := range rows {
		s, err := a.apiSessionWith(ctx, r, acc.Row.Agent.Harness, qcounts[r.ID])
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// CreateSession implements gen.StrictServerInterface.
func (a *API) CreateSession(ctx context.Context, req gen.CreateSessionRequestObject) (gen.CreateSessionResponseObject, error) {
	acc, err := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentPrompt)
	if err != nil {
		return nil, err
	}
	if acc.Row.Agent.IsTemplate == 1 {
		return nil, sandbox.ErrTemplate
	}
	title := ""
	var opts session.CreateOpts
	var model string
	modelOpts := map[string]string{}
	effectiveHarness := acc.Row.Agent.Harness
	if b := req.Body; b != nil {
		if b.Title != nil {
			title = strings.TrimSpace(*b.Title)
		}
		if opts, err = a.sessionGitStart(ctx, acc.Row.Agent, *b); err != nil {
			return nil, err
		}
		if b.Harness != nil && strings.TrimSpace(*b.Harness) != "" {
			h := strings.TrimSpace(*b.Harness)
			ad, ok, err := a.resolveAdapter(ctx, h)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, badRequest("unknown harness " + h)
			}
			if err := a.requireInstalled(ctx, acc.Row.Agent, ad.ID); err != nil {
				return nil, err
			}
			effectiveHarness = ad.ID
			if ad.ID != acc.Row.Agent.Harness {
				opts.Harness = ad.ID
			}
		}
		if b.PermissionMode != nil && *b.PermissionMode != "" {
			pm := string(*b.PermissionMode)
			if !session.ValidPermissionMode(pm) {
				return nil, badRequest("invalid permissionMode " + pm)
			}
			opts.PermissionMode = pm
		}
		model = strings.TrimSpace(deref(b.Model))
		if b.ModelOptions != nil {
			for k, v := range *b.ModelOptions {
				modelOpts[k] = v
			}
		}
	}
	if model != "" || len(modelOpts) > 0 {
		choice := session.Choice{Model: model, Options: modelOpts}
		targetAgent := acc.Row.Agent
		targetAgent.Harness = effectiveHarness
		_, cerr := a.authz.Agent(ctx, me(ctx).ID, req.AgentId, authz.AgentConfigure)
		if err := a.validateChoice(ctx, targetAgent, choice, session.Choice{}, cerr == nil); err != nil {
			return nil, err
		}
	}
	s, err := a.Sessions.CreateWith(ctx, req.AgentId, me(ctx).ID, title, opts)
	if err != nil {
		return nil, err
	}
	if model != "" || len(modelOpts) > 0 {
		if err := a.Sessions.SetSessionChoice(ctx, s.ID, session.Choice{Model: model, Options: modelOpts}); err != nil {
			return nil, err
		}
		s, err = a.Store.GetAgentSession(ctx, s.ID)
		if err != nil {
			return nil, err
		}
	}
	if opts.Harness != "" && a.Egress != nil {
		a.Egress.Invalidate()
	}
	a.record(ctx, acc.Row.Agent, audit.SessionCreate, s.ID, nil)
	g, err := a.apiSession(ctx, s)
	if err != nil {
		return nil, err
	}
	return gen.CreateSession201JSONResponse(g), nil
}

// sessionGitStart prepares where a new session works: its working directory
// and, in a git repository, the branch (checked out, or in a new worktree).
func (a *API) sessionGitStart(ctx context.Context, ag db.Agent, b gen.CreateSessionJSONRequestBody) (session.CreateOpts, error) {
	var opts session.CreateOpts
	cwd, err := cleanRelPath("cwd", deref(b.Cwd))
	if err != nil {
		return opts, err
	}
	branch := strings.TrimSpace(deref(b.GitBranch))
	createBranch, createWorktree := deref(b.CreateBranch), deref(b.CreateWorktree)
	switch {
	case createWorktree && (branch == "" || cwd == ""):
		return opts, badRequest("createWorktree needs cwd (the repository) and gitBranch")
	case branch != "" && cwd == "":
		return opts, badRequest("gitBranch needs cwd (the repository)")
	case createBranch && branch == "":
		return opts, badRequest("createBranch needs gitBranch")
	case cwd == "":
		return opts, nil
	}
	if branch == "" {
		opts.Cwd = cwd
		// What the directory holds is detected now if the machine runs, or
		// after the first turn.
		if ok, err := a.Node.Connected(ctx, ag.ID); err == nil && ok {
			if reply, err := node.Client(a.Node, ag.ID).Git(ctx, tunnel.GitRequest{Action: tunnel.GitStatus, Path: cwd}); err == nil && reply.Repo != nil {
				opts.GitProject, opts.GitBranch, opts.GitRepoPath = reply.Repo.Project, reply.Repo.Branch, reply.Repo.Path
			}
		}
		return opts, nil
	}
	ts, err := a.session(ctx, ag.ID)
	if err != nil {
		return opts, err
	}
	action, req := audit.GitCheckout, tunnel.GitRequest{Action: tunnel.GitCheckout, Path: cwd, Branch: branch, Create: createBranch}
	if createWorktree {
		action, req = audit.GitWorktreeAdd, tunnel.GitRequest{Action: tunnel.GitWorktreeAdd, Path: cwd, Branch: branch, Create: createBranch}
	}
	reply, err := ts.Git(ctx, req)
	if err != nil {
		return opts, err
	}
	repo := reply.Repo
	if repo == nil {
		return opts, errStatus(http.StatusBadGateway, "the sandbox did not describe the repository")
	}
	a.record(ctx, ag, action, repo.Path, map[string]any{"path": repo.Path, "branch": repo.Branch, "create": createBranch, "repo": cwd})
	opts.Cwd = cwd
	if createWorktree {
		opts.Cwd = repo.Path
	} else {
		a.noteBranch(ctx, ag.ID, *repo)
	}
	opts.GitProject, opts.GitBranch, opts.GitRepoPath = repo.Project, repo.Branch, repo.Path
	return opts, nil
}

// StartSubthread implements gen.StrictServerInterface.
func (a *API) StartSubthread(ctx context.Context, req gen.StartSubthreadRequestObject) (gen.StartSubthreadResponseObject, error) {
	parent, err := a.sessionAccess(ctx, req.SessionId, authz.AgentPrompt)
	if err != nil {
		return nil, err
	}
	agent, err := a.Store.GetAgent(ctx, parent.AgentID)
	if err != nil {
		return nil, err
	}
	var title, harnessID, model, text string
	modelOpts := map[string]string{}
	if b := req.Body; b != nil {
		title = strings.TrimSpace(deref(b.Title))
		if utf8.RuneCountInString(title) > session.MaxTitleRunes {
			return nil, badRequest("title must be at most 200 characters")
		}
		harnessID = strings.TrimSpace(deref(b.Harness))
		model = strings.TrimSpace(deref(b.Model))
		if b.ModelOptions != nil {
			for k, v := range *b.ModelOptions {
				modelOpts[k] = v
			}
		}
		text = strings.TrimSpace(deref(b.Text))
	}
	effectiveHarness := agent.Harness
	pinnedHarness := ""
	if harnessID != "" {
		ad, ok, err := a.resolveAdapter(ctx, harnessID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, badRequest("unknown harness " + harnessID)
		}
		if err := a.requireInstalled(ctx, agent, ad.ID); err != nil {
			return nil, err
		}
		effectiveHarness = ad.ID
		if ad.ID != agent.Harness {
			pinnedHarness = ad.ID
		}
	}
	opts := session.CreateOpts{
		Cwd:         parent.Cwd,
		GitProject:  parent.GitProject,
		GitBranch:   parent.GitBranch,
		GitRepoPath: parent.GitRepoPath,
		Harness:     pinnedHarness,
		ParentKind:  session.ParentKindSubthread,
	}
	if parent.ProjectID != "" {
		if opts.GitBranch == "" {
			opts.GitBranch = parent.ProjectBranch
		}
		if opts.GitProject == "" {
			if proj, perr := a.Store.GetProject(ctx, parent.ProjectID); perr == nil {
				opts.GitProject = proj.Name
			}
		}
	}
	child, err := a.Sessions.CreateWith(ctx, parent.AgentID, me(ctx).ID, title, opts)
	if err != nil {
		return nil, err
	}
	if err := a.Store.SetSessionOrigin(ctx, db.SetSessionOriginParams{
		OriginAgentID:   parent.AgentID,
		OriginSessionID: parent.ID,
		ID:              child.ID,
	}); err != nil {
		return nil, err
	}
	if model != "" || len(modelOpts) > 0 {
		choice := session.Choice{Model: model, Options: modelOpts}
		targetAgent := agent
		targetAgent.Harness = effectiveHarness
		_, cerr := a.authz.Agent(ctx, me(ctx).ID, parent.AgentID, authz.AgentConfigure)
		if err := a.validateChoice(ctx, targetAgent, choice, session.Choice{}, cerr == nil); err != nil {
			_ = a.Sessions.Delete(ctx, child.ID)
			return nil, err
		}
		if err := a.Sessions.SetSessionChoice(ctx, child.ID, choice); err != nil {
			return nil, err
		}
	}
	displayTitle := child.Title
	if text != "" && session.IsPlaceholderTitle(displayTitle) {
		displayTitle = session.TitleFrom(text)
	}
	ev := map[string]any{
		"sessionId": child.ID,
		"agentId":   parent.AgentID,
		"title":     displayTitle,
		"harness":   effectiveHarness,
		"status":    "idle",
	}
	if text != "" {
		ev["status"] = "running"
	}
	if model != "" {
		ev["model"] = model
	}
	if child.Cwd != "" {
		ev["cwd"] = child.Cwd
	}
	if child.GitBranch != "" {
		ev["branch"] = child.GitBranch
	}
	_ = a.Sessions.RecordSubthread(ctx, parent.ID, ev)
	if pinnedHarness != "" && a.Egress != nil {
		a.Egress.Invalidate()
	}
	a.record(ctx, agent, audit.SessionCreate, child.ID, map[string]any{"subthread": true, "parentSession": parent.ID, "harness": effectiveHarness})
	if text != "" {
		u := me(ctx)
		if err := a.Sessions.PromptWith(ctx, child.ID, u.ID, u.Name, text, nil, session.PromptOpts{}); err != nil {
			return nil, err
		}
	}
	child, err = a.Store.GetAgentSession(ctx, child.ID)
	if err != nil {
		return nil, err
	}
	g, err := a.apiSession(ctx, child)
	if err != nil {
		return nil, err
	}
	return gen.StartSubthread201JSONResponse(g), nil
}

// GetSession implements gen.StrictServerInterface.
func (a *API) GetSession(ctx context.Context, req gen.GetSessionRequestObject) (gen.GetSessionResponseObject, error) {
	s, err := a.sessionAccess(ctx, req.SessionId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	g, err := a.apiSession(ctx, s)
	if err != nil {
		return nil, err
	}
	return gen.GetSession200JSONResponse(g), nil
}

// RenameSession implements gen.StrictServerInterface.
func (a *API) RenameSession(ctx context.Context, req gen.RenameSessionRequestObject) (gen.RenameSessionResponseObject, error) {
	s, err := a.sessionAccess(ctx, req.SessionId, authz.AgentPrompt)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(req.Body.Title)
	if title == "" || utf8.RuneCountInString(title) > session.MaxTitleRunes {
		return nil, badRequest("title must be 1 to 200 characters")
	}
	if err := a.Store.RenameAgentSessionTitle(ctx, s.ID, title); err != nil {
		return nil, err
	}
	s.Title = title
	g, err := a.apiSession(ctx, s)
	if err != nil {
		return nil, err
	}
	return gen.RenameSession200JSONResponse(g), nil
}

// DeleteSession implements gen.StrictServerInterface.
func (a *API) DeleteSession(ctx context.Context, req gen.DeleteSessionRequestObject) (gen.DeleteSessionResponseObject, error) {
	acc, err := a.authz.Session(ctx, me(ctx).ID, req.SessionId, authz.SessionPrompt)
	if err != nil {
		return nil, err
	}
	// Only the agent owner or an agent-shared user may delete a thread.
	if acc.Role != authz.SessionOwner && acc.Role != authz.SessionShared {
		return nil, authz.ErrForbidden
	}
	s := acc.Session
	if err := a.Sessions.Delete(ctx, s.ID); err != nil {
		if errors.Is(err, session.ErrBusy) {
			return nil, errStatus(http.StatusConflict, err.Error())
		}
		return nil, err
	}
	a.record(ctx, mustAgent(ctx, a, s.AgentID), audit.SessionDelete, s.ID, map[string]any{"title": s.Title})
	if s.ProjectBranch != "" || s.OriginSessionID != "" {
		// Its workspace goes too, if nothing else works in it and its work is safe.
		a.Janitor.Poke(s.AgentID)
	}
	return gen.DeleteSession204Response{}, nil
}

// PromptSession implements gen.StrictServerInterface.
func (a *API) PromptSession(ctx context.Context, req gen.PromptSessionRequestObject) (gen.PromptSessionResponseObject, error) {
	s, err := a.sessionAccess(ctx, req.SessionId, authz.AgentPrompt)
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(req.Body.Text)
	hasImages := req.Body.Images != nil && len(*req.Body.Images) > 0
	if (text == "" && !hasImages) || len(text) > 256*1024 {
		return nil, badRequest("text must be 1 byte to 256 KiB")
	}
	if hasImages && len(*req.Body.Images) > 4 {
		return nil, badRequest("at most 4 images per message")
	}
	var images []session.PromptImage
	if req.Body.Images != nil {
		for _, im := range *req.Body.Images {
			pi, err := promptImage(string(im.MimeType), im.Data)
			if err != nil {
				return nil, err
			}
			images = append(images, pi)
		}
	}
	u := me(ctx)
	if err := a.Sessions.PromptWith(ctx, s.ID, u.ID, u.Name, text, nil, session.PromptOpts{Images: images}); err != nil {
		if errors.Is(err, session.ErrBusy) {
			return nil, errStatus(http.StatusConflict, err.Error())
		}
		return nil, err
	}
	a.recordMentionHandoffs(ctx, s, *u, text)
	a.record(ctx, mustAgent(ctx, a, s.AgentID), audit.Prompt, s.ID, map[string]any{"text": truncateRunes(text, 500), "session": s.Title, "images": len(images)})
	return gen.PromptSession202Response{}, nil
}

// CancelSession implements gen.StrictServerInterface.
func (a *API) CancelSession(ctx context.Context, req gen.CancelSessionRequestObject) (gen.CancelSessionResponseObject, error) {
	s, err := a.sessionAccess(ctx, req.SessionId, authz.AgentPrompt)
	if err != nil {
		return nil, err
	}
	if err := a.Sessions.Cancel(ctx, s.ID); err != nil {
		if errors.Is(err, session.ErrNoTurn) {
			return nil, errStatus(http.StatusConflict, err.Error())
		}
		return nil, err
	}
	a.record(ctx, mustAgent(ctx, a, s.AgentID), audit.Cancel, s.ID, nil)
	return gen.CancelSession202Response{}, nil
}

// AnswerPermission implements gen.StrictServerInterface.
func (a *API) AnswerPermission(ctx context.Context, req gen.AnswerPermissionRequestObject) (gen.AnswerPermissionResponseObject, error) {
	s, err := a.sessionAccess(ctx, req.SessionId, authz.AgentPrompt)
	if err != nil {
		return nil, err
	}
	if err := a.Sessions.AnswerPermission(ctx, s.ID, req.RequestId, req.Body.OptionId, me(ctx).ID); err != nil {
		if errors.Is(err, session.ErrUnknownPermission) {
			return nil, errStatus(http.StatusNotFound, err.Error())
		}
		return nil, err
	}
	a.record(ctx, mustAgent(ctx, a, s.AgentID), audit.Permission, s.ID, map[string]any{"requestId": req.RequestId, "optionId": req.Body.OptionId})
	return gen.AnswerPermission204Response{}, nil
}

func apiEvent(e session.Event) gen.SessionEvent {
	var data map[string]any
	_ = json.Unmarshal(e.Data, &data)
	g := gen.SessionEvent{Seq: e.Seq, At: e.At, Type: gen.SessionEventType(e.Type), Data: data}
	if e.UserID != "" {
		g.UserId = &e.UserID
	}
	if len(e.Truncated) > 0 {
		g.Truncated = &e.Truncated
	}
	return g
}

// wireEvent marshals identically to gen.SessionEvent without unmarshaling and
// re-marshaling the JSON data payload.
type wireEvent struct {
	Seq    int64           `json:"seq"`
	At     time.Time       `json:"at"`
	Type   string          `json:"type"`
	UserID string          `json:"userId,omitempty"`
	Data   json.RawMessage `json:"data"`

	Truncated []string `json:"truncated,omitempty"`
}

func toWireEvent(e session.Event) wireEvent {
	data := e.Data
	if len(data) == 0 {
		data = json.RawMessage("{}")
	}
	return wireEvent{Seq: e.Seq, At: e.At, Type: e.Type, UserID: e.UserID, Data: data, Truncated: e.Truncated}
}

func toWireEvents(evs []session.Event) []wireEvent {
	out := make([]wireEvent, len(evs))
	for i, e := range evs {
		out[i] = toWireEvent(e)
	}
	return out
}

// ListSessionEvents implements gen.StrictServerInterface.
func (a *API) ListSessionEvents(ctx context.Context, req gen.ListSessionEventsRequestObject) (gen.ListSessionEventsResponseObject, error) {
	s, err := a.sessionAccess(ctx, req.SessionId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	after := int64(0)
	if req.Params.After != nil {
		after = *req.Params.After
	}
	limit := 1000
	if req.Params.Limit != nil {
		limit = min(max(*req.Params.Limit, 1), 5000)
	}
	rows, err := a.Store.ListSessionEvents(ctx, db.ListSessionEventsParams{SessionID: s.ID, Seq: after, Limit: int64(limit)})
	if err != nil {
		return nil, err
	}
	out := gen.ListSessionEvents200JSONResponse{}
	for _, r := range rows {
		out = append(out, apiEvent(session.Event{Seq: r.Seq, At: time.UnixMilli(r.At).UTC(), Type: r.Type, UserID: r.UserID, Data: json.RawMessage(r.Data)}))
	}
	return out, nil
}

// GetSessionHistory implements gen.StrictServerInterface.
func (a *API) GetSessionHistory(ctx context.Context, req gen.GetSessionHistoryRequestObject) (gen.GetSessionHistoryResponseObject, error) {
	s, err := a.sessionAccess(ctx, req.SessionId, authz.AgentRead)
	if err != nil {
		return nil, err
	}
	before := int64(0)
	if req.Params.Before != nil {
		before = *req.Params.Before
	}
	limit := 0
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	page, err := a.Sessions.HistoryPage(ctx, s.ID, before, limit)
	if err != nil {
		return nil, err
	}
	if req.Params.Slim != nil && *req.Params.Slim {
		page.Events = session.SlimEvents(page.Events)
		page.MetaEvents = session.SlimEvents(page.MetaEvents)
	}
	events := make([]gen.SessionEvent, len(page.Events))
	for i, e := range page.Events {
		events[i] = apiEvent(e)
	}
	res := gen.SessionHistoryPage{
		Events:    events,
		OldestSeq: page.OldestSeq,
		LastSeq:   page.LastSeq,
		HasMore:   page.HasMore,
		Running:   a.Sessions.Running(s.ID),
	}
	if len(page.MetaEvents) > 0 {
		meta := make([]gen.SessionEvent, len(page.MetaEvents))
		for i, e := range page.MetaEvents {
			meta[i] = apiEvent(e)
		}
		res.MetaEvents = &meta
	}
	return gen.GetSessionHistory200JSONResponse(res), nil
}

// GetSessionEvent implements gen.StrictServerInterface.
func (a *API) GetSessionEvent(ctx context.Context, req gen.GetSessionEventRequestObject) (gen.GetSessionEventResponseObject, error) {
	ev, err := a.sessionEvent(ctx, req.SessionId, req.EventSeq)
	if err != nil {
		return nil, err
	}
	return gen.GetSessionEvent200JSONResponse(apiEvent(ev)), nil
}

// GetSessionEventImage implements gen.StrictServerInterface.
func (a *API) GetSessionEventImage(ctx context.Context, req gen.GetSessionEventImageRequestObject) (gen.GetSessionEventImageResponseObject, error) {
	ev, err := a.sessionEvent(ctx, req.SessionId, req.EventSeq)
	if err != nil {
		return nil, err
	}
	at := req.Params.At
	if at != nil && *at != ev.At.UnixMilli() {
		return nil, errNotFound
	}
	img, typ, err := ev.PromptImageBytes(req.Index)
	if err != nil {
		return nil, errNotFound
	}
	return eventImageResponse{img: img, typ: typ, immutable: at != nil}, nil
}

// sessionEvent loads one event for a caller who may read its session.
func (a *API) sessionEvent(ctx context.Context, sessionID string, seq int64) (session.Event, error) {
	s, err := a.sessionAccess(ctx, sessionID, authz.AgentRead)
	if err != nil {
		return session.Event{}, err
	}
	ev, err := a.Sessions.Event(ctx, s.ID, seq)
	if errors.Is(err, session.ErrEventNotFound) {
		return session.Event{}, errNotFound
	}
	return ev, err
}

type eventImageResponse struct {
	img       []byte
	typ       string
	immutable bool
}

func (r eventImageResponse) VisitGetSessionEventImageResponse(w http.ResponseWriter) error {
	h := w.Header()
	h.Set("Content-Type", r.typ)
	h.Set("Content-Length", strconv.Itoa(len(r.img)))
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Vary", "Cookie, Authorization")
	// A rewind reuses sequence numbers, so only a URL that also names the
	// event's time always means the same image.
	if r.immutable {
		h.Set("Cache-Control", "private, max-age=86400, immutable")
	} else {
		h.Set("Cache-Control", "private, no-cache")
	}
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(r.img)
	return err
}

// stream sends a session's events over a WebSocket, from a cursor on, and
// accepts lightweight client presence_update frames ("idle" | "typing" | "viewing_diff").
func (a *API) stream(w http.ResponseWriter, r *http.Request) {
	u := auth.UserFrom(r.Context())
	if u == nil {
		writeError(w, r, errUnauthorized)
		return
	}
	ctx := auth.WithUser(r.Context(), u)
	acc, err := a.authz.Session(ctx, u.ID, chi.URLParam(r, "sessionId"), authz.SessionRead)
	if err != nil {
		writeError(w, r, err)
		return
	}
	s := acc.Session
	agent := acc.AgentRow.Agent
	q := r.URL.Query()
	after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
	tail, _ := strconv.Atoi(q.Get("tail"))
	batch := q.Get("batch") == "1" || q.Get("batch") == "true"
	// Backlog frames only: live events are always whole.
	slim := func(evs []session.Event) []session.Event { return evs }
	opts := &websocket.AcceptOptions{}
	if q.Get("slim") == "1" || q.Get("slim") == "true" {
		slim = session.SlimEvents
		// Without context takeover: keeping a compressor per open socket costs
		// about 0.8 MB each and makes the page itself hardly any smaller.
		opts.CompressionMode = websocket.CompressionNoContextTakeover
	}

	ws, err := websocket.Accept(w, r, opts)
	if err != nil {
		return
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(16 << 10)
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()

	viewer := &session.Viewer{ID: u.ID, Name: u.Name, AvatarURL: u.AvatarUrl, Role: string(acc.Role), Activity: "idle"}
	var (
		backlog  []session.Event
		tailPage session.HistoryPage
		useTail  = after == 0 && tail > 0
		sub      *session.Subscription
	)
	if useTail {
		tailPage, sub, err = a.Sessions.SubscribeTail(streamCtx, s.ID, tail, viewer)
	} else {
		backlog, sub, err = a.Sessions.Subscribe(streamCtx, s.ID, after, viewer)
	}
	if err != nil {
		return
	}
	defer sub.Close()

	// Read incoming client control frames (presence_update) and detect disconnects.
	go func() {
		defer cancelStream()
		for {
			_, raw, err := ws.Read(streamCtx)
			if err != nil {
				return
			}
			var msg struct {
				Type     string `json:"type"`
				Activity string `json:"activity"`
			}
			if json.Unmarshal(raw, &msg) == nil && msg.Type == "presence_update" {
				sub.SetActivity(msg.Activity)
			}
		}
	}()

	running := a.Sessions.Running(s.ID)
	if wsjson.Write(streamCtx, ws, map[string]any{"type": "status", "running": running}) != nil {
		return
	}
	switch {
	case useTail:
		frame := map[string]any{
			"type":      "backlog",
			"events":    toWireEvents(slim(tailPage.Events)),
			"oldestSeq": tailPage.OldestSeq,
			"lastSeq":   tailPage.LastSeq,
			"hasMore":   tailPage.HasMore,
		}
		if len(tailPage.MetaEvents) > 0 {
			frame["metaEvents"] = toWireEvents(slim(tailPage.MetaEvents))
		}
		if wsjson.Write(streamCtx, ws, frame) != nil {
			return
		}
	case batch:
		compacted := slim(session.CompactEvents(backlog))
		lastSeq := after
		if len(backlog) > 0 {
			lastSeq = backlog[len(backlog)-1].Seq
		}
		const chunkSize = 500
		if len(compacted) == 0 {
			if wsjson.Write(streamCtx, ws, map[string]any{
				"type":    "backlog",
				"events":  []wireEvent{},
				"lastSeq": lastSeq,
			}) != nil {
				return
			}
		} else {
			for start := 0; start < len(compacted); start += chunkSize {
				end := min(start+chunkSize, len(compacted))
				chunkLast := compacted[end-1].Seq
				if end == len(compacted) {
					chunkLast = lastSeq
				}
				if wsjson.Write(streamCtx, ws, map[string]any{
					"type":    "backlog",
					"events":  toWireEvents(compacted[start:end]),
					"lastSeq": chunkLast,
				}) != nil {
					return
				}
			}
		}
	default:
		for _, e := range backlog {
			if wsjson.Write(streamCtx, ws, toWireEvent(e)) != nil {
				return
			}
		}
	}
	tick := time.NewTicker(roleRecheck)
	defer tick.Stop()
	for {
		select {
		case e := <-sub.C:
			if wsjson.Write(streamCtx, ws, toWireEvent(e)) != nil {
				return
			}
			if e.Type == session.EventPrompt || e.Type == session.EventTurnEnd || ((e.Type == session.EventRetry || e.Type == session.EventPause) && !running) {
				running = e.Type != session.EventTurnEnd
				_ = wsjson.Write(streamCtx, ws, map[string]any{"type": "status", "running": running})
			}
		case <-tick.C:
			// Access can be withdrawn (unshared, or the account disabled) while watching.
			if !a.stillAllowed(streamCtx, u.ID) {
				_ = ws.Close(websocket.StatusPolicyViolation, accessEnded)
				return
			}
			if sRole, _, err := a.authz.SessionRoleOf(streamCtx, u.ID, s, agent); err == nil && !authz.CanSession(sRole, authz.SessionRead) {
				_ = ws.Close(websocket.StatusPolicyViolation, "access removed")
				return
			}
			if now := a.Sessions.Running(s.ID); now != running {
				running = now
				_ = wsjson.Write(streamCtx, ws, map[string]any{"type": "status", "running": running})
			}
		case vs := <-sub.Presence:
			if wsjson.Write(streamCtx, ws, map[string]any{"type": "presence", "viewers": vs}) != nil {
				return
			}
		case q := <-sub.Queue:
			if wsjson.Write(streamCtx, ws, map[string]any{
				"type":      "queue_updated",
				"sessionId": q.SessionID,
				"messages":  apiQueuedMessages(q.Messages),
				"count":     q.Count,
			}) != nil {
				return
			}
		case n := <-sub.Notice:
			if n.Type == "status" {
				if r, ok := n.Payload["running"].(bool); ok {
					running = r
				}
			}
			frame := map[string]any{"type": n.Type}
			for k, v := range n.Payload {
				frame[k] = v
			}
			if wsjson.Write(streamCtx, ws, frame) != nil {
				return
			}
		case <-sub.Lost():
			// Too slow: the client reconnects with its last seq.
			_ = ws.Close(websocket.StatusTryAgainLater, "resubscribe")
			return
		case <-streamCtx.Done():
			return
		}
	}
}

func mustAgent(ctx context.Context, a *API, agentID string) db.Agent {
	ag, _ := a.Store.GetAgent(ctx, agentID)
	return ag
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// maxPromptImageBytes caps one attached image after decoding.
const maxPromptImageBytes = 5 << 20

// promptImage validates one attached image: base64 that decodes to at most
// maxPromptImageBytes and whose bytes really are the image type it claims.
func promptImage(mimeType, data string) (session.PromptImage, error) {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return session.PromptImage{}, badRequest("image data must be base64")
	}
	if len(raw) == 0 || len(raw) > maxPromptImageBytes {
		return session.PromptImage{}, badRequest("each image must be 1 byte to 5 MiB")
	}
	if http.DetectContentType(raw) != mimeType {
		return session.PromptImage{}, badRequest("image content does not match its type " + mimeType)
	}
	return session.PromptImage{MimeType: mimeType, Data: data}, nil
}
