package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/skills"
	"github.com/gempir/agenthold/internal/store/db"
)

func isSkillOp(tool string) bool {
	return strings.HasPrefix(tool, "_skills_")
}

type skillOpArgs struct {
	Scope     string             `json:"scope,omitempty"` // "agent" (default) | "global"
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
		return nil, errors.New("skills are not configured on this server")
	}
	var in skillOpArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	acc, err := (authz.Checker{Q: p.Store.Queries}).UserAccess(ctx, owner)
	if err != nil {
		return nil, err
	}
	isAdmin := acc.Has(authz.PermInstallationManage)
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	isGlobal := scope == "global" || scope == "org"

	switch tool {
	case "_skills_list":
		agentSkills, err := p.Skills.ListForAgent(ctx, caller.ID)
		if err != nil {
			return nil, err
		}
		var globalSkills []skills.Skill
		if isAdmin {
			globalSkills, err = p.Skills.List(ctx)
		} else {
			globalSkills, err = p.Skills.ListEnabled(ctx)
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
			"isAdmin":     isAdmin,
			"agentSkills": agentSkills,
			"skills":      globalSkills,
			"toolSkills":  toolSkills,
		}, nil

	case "_skills_get":
		slug := strings.ToLower(strings.TrimSpace(in.Slug))
		if slug == "" {
			return nil, errors.New("slug is required")
		}
		if !isGlobal {
			if sk, err := p.Skills.GetForAgentBySlug(ctx, caller.ID, slug); err == nil {
				return sk, nil
			} else if !errors.Is(err, skills.ErrNotFound) || scope == "agent" {
				return nil, err
			}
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
		installIn := skills.InstallInput{
			Source:    in.Source,
			SkillID:   in.SkillID,
			Path:      in.Path,
			Slug:      in.Slug,
			Overwrite: in.Overwrite,
			Enabled:   in.Enabled,
		}
		var sk skills.Skill
		var created bool
		var err error
		if isGlobal {
			if !isAdmin {
				return nil, errors.New("only admins can install global organization skills; omit --global to install onto this agent")
			}
			sk, created, err = p.Skills.InstallFromSource(ctx, owner.ID, installIn)
		} else {
			sk, created, err = p.Skills.InstallForAgentFromSource(ctx, owner.ID, caller.ID, installIn)
		}
		if err != nil {
			return nil, err
		}
		action := "updated"
		if created {
			action = "created"
		}
		return map[string]any{"action": action, "scope": scopeLabel(isGlobal), "skill": sk}, nil

	case "_skills_apply":
		if in.Skill == nil {
			return nil, errors.New("skill definition is required")
		}
		applyIn := skills.SkillInput{
			Slug:        in.Skill.Slug,
			Name:        in.Skill.Name,
			Description: in.Skill.Description,
			Content:     in.Skill.Content,
			Files:       in.Skill.Files,
			Enabled:     in.Skill.Enabled,
		}
		var sk skills.Skill
		var created bool
		var err error
		if isGlobal {
			if !isAdmin {
				return nil, errors.New("only admins can create or update global organization skills; omit --global to save onto this agent")
			}
			sk, created, err = p.Skills.UpsertBySlug(ctx, owner.ID, applyIn)
		} else {
			sk, created, err = p.Skills.UpsertForAgentBySlug(ctx, owner.ID, caller.ID, applyIn)
		}
		if err != nil {
			return nil, err
		}
		action := "updated"
		if created {
			action = "created"
		}
		return map[string]any{"action": action, "scope": scopeLabel(isGlobal), "skill": sk}, nil

	case "_skills_toggle":
		if in.Enabled == nil {
			return nil, errors.New("enabled is required")
		}
		if isGlobal {
			if !isAdmin {
				return nil, errors.New("only admins can enable or disable global organization skills")
			}
			return p.Skills.SetEnabled(ctx, owner.ID, in.Slug, *in.Enabled)
		}
		return p.Skills.SetEnabledForAgent(ctx, owner.ID, caller.ID, in.Slug, *in.Enabled)

	case "_skills_refresh":
		if isGlobal {
			if !isAdmin {
				return nil, errors.New("only admins can refresh global organization skills")
			}
			cur, err := p.Skills.GetBySlug(ctx, in.Slug)
			if err != nil {
				return nil, err
			}
			return p.Skills.Refresh(ctx, owner.ID, cur.ID)
		}
		cur, err := p.Skills.GetForAgentBySlug(ctx, caller.ID, in.Slug)
		if err != nil {
			return nil, err
		}
		return p.Skills.RefreshForAgent(ctx, owner.ID, caller.ID, cur.ID)

	case "_skills_delete":
		if isGlobal {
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
			return map[string]any{"deleted": true, "scope": "global", "slug": cur.Slug}, nil
		}
		cur, err := p.Skills.GetForAgentBySlug(ctx, caller.ID, in.Slug)
		if err != nil {
			return nil, err
		}
		if err := p.Skills.DeleteForAgent(ctx, owner.ID, caller.ID, cur.ID); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "scope": "agent", "slug": cur.Slug}, nil

	default:
		return nil, fmt.Errorf("unknown skills operation %q", tool)
	}
}

func scopeLabel(isGlobal bool) string {
	if isGlobal {
		return "global"
	}
	return "agent"
}
