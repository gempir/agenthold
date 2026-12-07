package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/skills"
)

func mapSkillErr(err error) error {
	switch {
	case errors.Is(err, skills.ErrNotFound):
		return errNotFound
	case errors.Is(err, skills.ErrSlugTaken):
		return errStatus(http.StatusConflict, err.Error())
	case errors.Is(err, skills.ErrValidation):
		return badRequest(err.Error())
	case errors.Is(err, skills.ErrUpstream):
		return errStatus(http.StatusBadGateway, err.Error())
	default:
		return err
	}
}

func apiSkillFiles(files []skills.SkillFile) []gen.SkillFile {
	out := make([]gen.SkillFile, 0, len(files))
	for _, f := range files {
		gf := gen.SkillFile{Path: f.Path, Content: f.Content}
		if f.Executable {
			v := true
			gf.Executable = &v
		}
		out = append(out, gf)
	}
	return out
}

func fromGenSkillFiles(files *[]gen.SkillFile) []skills.SkillFile {
	if files == nil || len(*files) == 0 {
		return nil
	}
	out := make([]skills.SkillFile, 0, len(*files))
	for _, f := range *files {
		out = append(out, skills.SkillFile{
			Path:       f.Path,
			Content:    f.Content,
			Executable: f.Executable != nil && *f.Executable,
		})
	}
	return out
}

func apiSkill(sk skills.Skill) gen.Skill {
	out := gen.Skill{
		Id:          sk.ID,
		Slug:        sk.Slug,
		Name:        sk.Name,
		Description: sk.Description,
		Content:     sk.Content,
		Files:       apiSkillFiles(sk.Files),
		SourceType:  gen.SkillSourceType(sk.SourceType),
		Enabled:     sk.Enabled,
		CreatedAt:   time.Unix(sk.CreatedAt, 0).UTC(),
		UpdatedAt:   time.Unix(sk.UpdatedAt, 0).UTC(),
	}
	if sk.SourceRepo != "" {
		s := sk.SourceRepo
		out.SourceRepo = &s
	}
	if sk.SourceRef != "" {
		s := sk.SourceRef
		out.SourceRef = &s
	}
	if sk.SourcePath != "" {
		s := sk.SourcePath
		out.SourcePath = &s
	}
	if sk.SourceSkillID != "" {
		s := sk.SourceSkillID
		out.SourceSkillId = &s
	}
	if sk.SourceURL != "" {
		s := sk.SourceURL
		out.SourceUrl = &s
	}
	if sk.CreatedBy != "" {
		s := sk.CreatedBy
		out.CreatedBy = &s
	}
	return out
}

func apiRemoteSkill(sk skills.RemoteSkill) gen.RemoteSkill {
	out := gen.RemoteSkill{
		Slug:        sk.Slug,
		SkillId:     sk.SkillID,
		Name:        sk.Name,
		Description: sk.Description,
		Path:        sk.Path,
		Content:     sk.Content,
		Files:       apiSkillFiles(sk.Files),
		SourceType:  sk.SourceType,
		SourceRepo:  sk.SourceRepo,
	}
	if sk.SourceRef != "" {
		s := sk.SourceRef
		out.SourceRef = &s
	}
	if sk.SourceURL != "" {
		s := sk.SourceURL
		out.SourceUrl = &s
	}
	return out
}

// ListSkills lists global skills (and tool-provided skills).
func (a *API) ListSkills(ctx context.Context, _ gen.ListSkillsRequestObject) (gen.ListSkillsResponseObject, error) {
	if a.Skills == nil {
		return gen.ListSkills200JSONResponse{Skills: []gen.Skill{}, ToolSkills: []gen.ToolProvidedSkill{}}, nil
	}
	u := auth.UserFrom(ctx)
	var list []skills.Skill
	var err error
	if auth.Role(*u) == config.RoleAdmin {
		list, err = a.Skills.List(ctx)
	} else {
		list, err = a.Skills.ListEnabled(ctx)
	}
	if err != nil {
		return nil, mapSkillErr(err)
	}
	outSkills := make([]gen.Skill, 0, len(list))
	for _, sk := range list {
		outSkills = append(outSkills, apiSkill(sk))
	}
	outToolSkills := []gen.ToolProvidedSkill{}
	if a.CLIs != nil {
		if ts, err := a.CLIs.OrgToolSkills(ctx); err == nil {
			for _, item := range ts {
				tps := gen.ToolProvidedSkill{
					ToolId:      item.ToolID,
					ToolSlug:    item.ToolSlug,
					ToolName:    item.ToolName,
					ToolScope:   gen.ToolProvidedSkillToolScope(item.ToolScope),
					Slug:        item.Slug,
					Name:        item.Name,
					Description: item.Description,
					FileCount:   len(item.Files),
				}
				if item.Source != "" {
					s := item.Source
					tps.Source = &s
				}
				if item.SourceURL != "" {
					s := item.SourceURL
					tps.SourceUrl = &s
				}
				outToolSkills = append(outToolSkills, tps)
			}
		}
	}
	return gen.ListSkills200JSONResponse{
		Skills:     outSkills,
		ToolSkills: outToolSkills,
	}, nil
}

// GetSkill returns one global skill with its SKILL.md content and companion files.
func (a *API) GetSkill(ctx context.Context, req gen.GetSkillRequestObject) (gen.GetSkillResponseObject, error) {
	if a.Skills == nil {
		return nil, errNotFound
	}
	sk, err := a.Skills.Get(ctx, req.SkillId)
	if err != nil {
		return nil, mapSkillErr(err)
	}
	u := auth.UserFrom(ctx)
	if !sk.Enabled && auth.Role(*u) != config.RoleAdmin {
		return nil, errNotFound
	}
	return gen.GetSkill200JSONResponse(apiSkill(sk)), nil
}

// CreateSkill creates a new manual global skill (admin only).
func (a *API) CreateSkill(ctx context.Context, req gen.CreateSkillRequestObject) (gen.CreateSkillResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.Skills == nil || req.Body == nil {
		return nil, badRequest("skill body is required")
	}
	in := skills.SkillInput{
		Content: req.Body.Content,
		Files:   fromGenSkillFiles(req.Body.Files),
		Enabled: req.Body.Enabled,
	}
	if req.Body.Slug != nil {
		in.Slug = *req.Body.Slug
	}
	if req.Body.Name != nil {
		in.Name = *req.Body.Name
	}
	if req.Body.Description != nil {
		in.Description = *req.Body.Description
	}
	sk, err := a.Skills.Create(ctx, auth.UserFrom(ctx).ID, in)
	if err != nil {
		return nil, mapSkillErr(err)
	}
	return gen.CreateSkill201JSONResponse(apiSkill(sk)), nil
}

// UpdateSkill updates a global skill (admin only).
func (a *API) UpdateSkill(ctx context.Context, req gen.UpdateSkillRequestObject) (gen.UpdateSkillResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.Skills == nil || req.Body == nil {
		return nil, badRequest("skill body is required")
	}
	in := skills.SkillInput{
		Content: req.Body.Content,
		Files:   fromGenSkillFiles(req.Body.Files),
		Enabled: req.Body.Enabled,
	}
	if req.Body.Slug != nil {
		in.Slug = *req.Body.Slug
	}
	if req.Body.Name != nil {
		in.Name = *req.Body.Name
	}
	if req.Body.Description != nil {
		in.Description = *req.Body.Description
	}
	sk, err := a.Skills.Update(ctx, auth.UserFrom(ctx).ID, req.SkillId, in)
	if err != nil {
		return nil, mapSkillErr(err)
	}
	return gen.UpdateSkill200JSONResponse(apiSkill(sk)), nil
}

// DeleteSkill deletes a global skill (admin only).
func (a *API) DeleteSkill(ctx context.Context, req gen.DeleteSkillRequestObject) (gen.DeleteSkillResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.Skills == nil {
		return nil, errNotFound
	}
	if err := a.Skills.Delete(ctx, auth.UserFrom(ctx).ID, req.SkillId); err != nil {
		return nil, mapSkillErr(err)
	}
	return gen.DeleteSkill204Response{}, nil
}

// RefreshSkill re-fetches a global skill from its upstream source (admin only).
func (a *API) RefreshSkill(ctx context.Context, req gen.RefreshSkillRequestObject) (gen.RefreshSkillResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.Skills == nil {
		return nil, errNotFound
	}
	sk, err := a.Skills.Refresh(ctx, auth.UserFrom(ctx).ID, req.SkillId)
	if err != nil {
		return nil, mapSkillErr(err)
	}
	return gen.RefreshSkill200JSONResponse(apiSkill(sk)), nil
}

// BrowseSkillCatalog browses or searches the public skills.sh catalog.
func (a *API) BrowseSkillCatalog(ctx context.Context, req gen.BrowseSkillCatalogRequestObject) (gen.BrowseSkillCatalogResponseObject, error) {
	if a.Skills == nil {
		return gen.BrowseSkillCatalog200JSONResponse{Tab: "all-time", Page: 0, Total: 0, HasMore: false, Skills: []gen.SkillCatalogEntry{}}, nil
	}
	q, tab := "", "all-time"
	page, limit := 0, 30
	if req.Params.Q != nil {
		q = *req.Params.Q
	}
	if req.Params.Tab != nil {
		tab = string(*req.Params.Tab)
	}
	if req.Params.Page != nil {
		page = *req.Params.Page
	}
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	res, err := a.Skills.BrowseCatalog(ctx, q, tab, page, limit)
	if err != nil {
		return nil, mapSkillErr(err)
	}
	entries := make([]gen.SkillCatalogEntry, 0, len(res.Skills))
	for _, it := range res.Skills {
		e := gen.SkillCatalogEntry{
			Id:       it.ID,
			Source:   it.Source,
			SkillId:  it.SkillID,
			Name:     it.Name,
			Installs: it.Installs,
			Url:      it.URL,
		}
		if it.IsOfficial {
			v := true
			e.IsOfficial = &v
		}
		if it.InstallsYesterday != 0 {
			v := it.InstallsYesterday
			e.InstallsYesterday = &v
		}
		if it.Change != 0 {
			v := it.Change
			e.Change = &v
		}
		entries = append(entries, e)
	}
	out := gen.SkillCatalogPage{
		Tab:     res.Tab,
		Page:    res.Page,
		Total:   res.Total,
		HasMore: res.HasMore,
		Skills:  entries,
	}
	if res.Query != "" {
		s := res.Query
		out.Query = &s
	}
	return gen.BrowseSkillCatalog200JSONResponse(out), nil
}

// InspectSkillSource discovers SKILL.md bundles in a public GitHub repo or well-known host.
func (a *API) InspectSkillSource(ctx context.Context, req gen.InspectSkillSourceRequestObject) (gen.InspectSkillSourceResponseObject, error) {
	if a.Skills == nil || req.Body == nil {
		return nil, badRequest("source is required")
	}
	res, err := a.Skills.InspectSource(ctx, req.Body.Source)
	if err != nil {
		return nil, mapSkillErr(err)
	}
	items := make([]gen.RemoteSkill, 0, len(res.Skills))
	for _, sk := range res.Skills {
		items = append(items, apiRemoteSkill(sk))
	}
	out := gen.SkillInspectResult{
		Source:     res.Source,
		SourceType: res.SourceType,
		Repo:       res.Repo,
		Skills:     items,
	}
	if res.Ref != "" {
		s := res.Ref
		out.Ref = &s
	}
	if res.Commit != "" {
		s := res.Commit
		out.Commit = &s
	}
	if res.SourceURL != "" {
		s := res.SourceURL
		out.SourceUrl = &s
	}
	return gen.InspectSkillSource200JSONResponse(out), nil
}

// InstallSkill installs a skill from skills.sh or a public GitHub repository globally (admin only).
func (a *API) InstallSkill(ctx context.Context, req gen.InstallSkillRequestObject) (gen.InstallSkillResponseObject, error) {
	if err := a.requireAdmin(ctx); err != nil {
		return nil, err
	}
	if a.Skills == nil || req.Body == nil {
		return nil, badRequest("source is required")
	}
	in := skills.InstallInput{
		Source:    req.Body.Source,
		Overwrite: req.Body.Overwrite != nil && *req.Body.Overwrite,
		Enabled:   req.Body.Enabled,
	}
	if req.Body.SkillId != nil {
		in.SkillID = *req.Body.SkillId
	}
	if req.Body.Path != nil {
		in.Path = *req.Body.Path
	}
	if req.Body.Slug != nil {
		in.Slug = *req.Body.Slug
	}
	sk, _, err := a.Skills.InstallFromSource(ctx, auth.UserFrom(ctx).ID, in)
	if err != nil {
		return nil, mapSkillErr(err)
	}
	return gen.InstallSkill201JSONResponse(apiSkill(sk)), nil
}
