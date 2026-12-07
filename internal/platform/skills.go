package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/config"
	"github.com/gempir/agenthold/internal/skills"
	"github.com/gempir/agenthold/internal/store/db"
)

func isSkillOp(tool string) bool {
	return strings.HasPrefix(tool, "_skills_")
}

type skillOpArgs struct {
	Slug      string             `json:"slug,omitempty"`
	Query     string             `json:"query,omitempty"`
	Tab       string             `json:"tab,omitempty"`
	Page      int                `json:"page,omitempty"`
	Limit     int                `json:"limit,omitempty"`
	Source    string             `json:"source,omitempty"`
	SkillID   string             `json:"skillId,omitempty"`
	Path      string             `json:"path,omitempty"`
	Overwrite bool               `json:"overwrite,omitempty"`
	Enabled   *bool              `json:"enabled,omitempty"`
	Skill     *skillApplyPayload `json:"skill,omitempty"`
}

type skillApplyPayload struct {
	Slug        string             `json:"slug,omitempty"`
	Name        string             `json:"name,omitempty"`
	Description string             `json:"description,omitempty"`
	Content     string             `json:"content"`
	Files       []skills.SkillFile `json:"files,omitempty"`
	Enabled     *bool              `json:"enabled,omitempty"`
}

func (p *Service) skillCall(ctx context.Context, caller db.Agent, owner db.User, tool string, raw json.RawMessage) (any, error) {
	if p.Skills == nil {
		return nil, errors.New("global skills are not configured on this server")
	}
	var in skillOpArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	isAdmin := authz.UserRole(owner) == config.RoleAdmin

	switch tool {
	case "_skills_list":
		var list []skills.Skill
		var err error
		if isAdmin {
			list, err = p.Skills.List(ctx)
		} else {
			list, err = p.Skills.ListEnabled(ctx)
		}
		if err != nil {
			return nil, err
		}
		var toolSkills []map[string]any
		if p.CLIs != nil {
			if ts, err := p.CLIs.ToolSkills(ctx, caller); err == nil {
				for _, t := range ts {
					toolSkills = append(toolSkills, map[string]any{
						"toolSlug":    t.ToolSlug,
						"toolName":    t.ToolName,
						"toolScope":   t.ToolScope,
						"slug":        t.Slug,
						"name":        t.Name,
						"description": t.Description,
						"fileCount":   len(t.Files),
					})
				}
			}
		}
		return map[string]any{
			"isAdmin":    isAdmin,
			"skills":     list,
			"toolSkills": toolSkills,
		}, nil

	case "_skills_get":
		slug := strings.ToLower(strings.TrimSpace(in.Slug))
		if slug == "" {
			return nil, errors.New("slug is required")
		}
		sk, err := p.Skills.GetBySlug(ctx, slug)
		if err != nil {
			return nil, err
		}
		if !sk.Enabled && !isAdmin {
			return nil, skills.ErrNotFound
		}
		return sk, nil

	case "_skills_catalog":
		return p.Skills.BrowseCatalog(ctx, in.Query, in.Tab, in.Page, in.Limit)

	case "_skills_inspect":
		if strings.TrimSpace(in.Source) == "" {
			return nil, errors.New("source is required")
		}
		return p.Skills.InspectSource(ctx, in.Source)

	case "_skills_install":
		if !isAdmin {
			return nil, errors.New("only admins can install global organization skills")
		}
		sk, created, err := p.Skills.InstallFromSource(ctx, owner.ID, skills.InstallInput{
			Source:    in.Source,
			SkillID:   in.SkillID,
			Path:      in.Path,
			Slug:      in.Slug,
			Overwrite: in.Overwrite,
			Enabled:   in.Enabled,
		})
		if err != nil {
			return nil, err
		}
		action := "updated"
		if created {
			action = "created"
		}
		return map[string]any{"action": action, "skill": sk}, nil

	case "_skills_apply":
		if !isAdmin {
			return nil, errors.New("only admins can create or update global organization skills")
		}
		if in.Skill == nil {
			return nil, errors.New("skill definition is required")
		}
		sk, created, err := p.Skills.UpsertBySlug(ctx, owner.ID, skills.SkillInput{
			Slug:        in.Skill.Slug,
			Name:        in.Skill.Name,
			Description: in.Skill.Description,
			Content:     in.Skill.Content,
			Files:       in.Skill.Files,
			Enabled:     in.Skill.Enabled,
		})
		if err != nil {
			return nil, err
		}
		action := "updated"
		if created {
			action = "created"
		}
		return map[string]any{"action": action, "skill": sk}, nil

	case "_skills_toggle":
		if !isAdmin {
			return nil, errors.New("only admins can enable or disable global organization skills")
		}
		if in.Enabled == nil {
			return nil, errors.New("enabled is required")
		}
		sk, err := p.Skills.SetEnabled(ctx, owner.ID, in.Slug, *in.Enabled)
		if err != nil {
			return nil, err
		}
		return sk, nil

	case "_skills_refresh":
		if !isAdmin {
			return nil, errors.New("only admins can refresh global organization skills")
		}
		cur, err := p.Skills.GetBySlug(ctx, in.Slug)
		if err != nil {
			return nil, err
		}
		return p.Skills.Refresh(ctx, owner.ID, cur.ID)

	case "_skills_delete":
		if !isAdmin {
			return nil, errors.New("only admins can delete global organization skills")
		}
		cur, err := p.Skills.GetBySlug(ctx, in.Slug)
		if err != nil {
			return nil, err
		}
		if err := p.Skills.Delete(ctx, owner.ID, cur.ID); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "slug": cur.Slug}, nil

	default:
		return nil, fmt.Errorf("unknown skills operation %q", tool)
	}
}
