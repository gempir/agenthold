package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/clis"
	"github.com/gempir/agenthold/internal/store/db"
)

func isCLIToolOp(tool string) bool {
	return strings.HasPrefix(tool, "_cli_tools_")
}

type cliToolInputPayload struct {
	Slug         string          `json:"slug"`
	Name         string          `json:"name"`
	Description  string          `json:"description,omitempty"`
	Config       clis.ToolConfig `json:"config"`
	AllowedRoles []string        `json:"allowedRoles,omitempty"`
	Enabled      *bool           `json:"enabled,omitempty"`
}

type cliToolOpArgs struct {
	Scope        string               `json:"scope,omitempty"` // "personal" | "org"
	Slug         string               `json:"slug,omitempty"`
	ID           string               `json:"id,omitempty"`
	NewSlug      string               `json:"newSlug,omitempty"`
	AllowedRoles []string             `json:"allowedRoles,omitempty"`
	Enabled      *bool                `json:"enabled,omitempty"`
	All          bool                 `json:"all,omitempty"`
	PresetID     string               `json:"presetId,omitempty"`
	BuildID      string               `json:"buildId,omitempty"`
	Tool         *cliToolInputPayload `json:"tool,omitempty"`
}

type cliToolView struct {
	ID               string          `json:"id"`
	Scope            string          `json:"scope"`
	OwnerID          string          `json:"ownerId,omitempty"`
	OwnerEmail       string          `json:"ownerEmail,omitempty"`
	OwnerName        string          `json:"ownerName,omitempty"`
	Slug             string          `json:"slug"`
	Name             string          `json:"name"`
	Description      string          `json:"description,omitempty"`
	Config           clis.ToolConfig `json:"config"`
	AllowedRoles     []string        `json:"allowedRoles,omitempty"`
	Enabled          bool            `json:"enabled"`
	UserEnabled      bool            `json:"userEnabled"`
	HasMCP           bool            `json:"hasMcp"`
	Connected        bool            `json:"connected"`
	AuthSource       string          `json:"authSource,omitempty"`
	Label            string          `json:"label,omitempty"`
	InSandbox        bool            `json:"inSandbox"`
	HasOrgCredential bool            `json:"hasOrgCredential,omitempty"`
	ConnectedUsers   int64           `json:"connectedUsers,omitempty"`
}

func summaryToView(s clis.ToolSummary) cliToolView {
	return cliToolView{
		ID:               s.Row.ID,
		Scope:            s.Scope(),
		OwnerID:          s.Row.OwnerID,
		OwnerEmail:       s.OwnerEmail,
		OwnerName:        s.OwnerName,
		Slug:             s.Row.Slug,
		Name:             s.Row.Name,
		Description:      s.Row.Description,
		Config:           s.Config,
		AllowedRoles:     s.AllowedRoles,
		Enabled:          s.Row.Enabled == 1,
		UserEnabled:      s.Row.Enabled == 1,
		HasMCP:           s.Config.HasMCP(),
		InSandbox:        clis.IsInSandbox(s.Config),
		HasOrgCredential: s.HasOrgCredential,
		ConnectedUsers:   s.ConnectedUsers,
	}
}

func userStatusToView(st clis.UserToolStatus) cliToolView {
	v := summaryToView(st.Tool)
	v.UserEnabled = st.UserEnabled
	v.Connected = st.Connected
	v.AuthSource = st.Source
	v.Label = st.Label
	v.InSandbox = st.InSandbox
	return v
}

func (p *Service) cliToolCall(ctx context.Context, caller db.Agent, owner db.User, tool string, raw json.RawMessage) (any, error) {
	if p.CLIs == nil {
		return nil, errors.New("CLI & MCP tools are not configured on this server")
	}
	var in cliToolOpArgs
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

	switch tool {
	case "_cli_tools_schema":
		return clis.ToolSchemaHelp(), nil

	case "_cli_tools_presets":
		presets := clis.Presets()
		if id := strings.TrimSpace(in.PresetID); id != "" {
			for _, pr := range presets {
				if pr.ID == id || pr.Slug == id {
					return pr, nil
				}
			}
			return nil, fmt.Errorf("preset %q not found", id)
		}
		return presets, nil

	case "_cli_tools_list":
		if in.All && isAdmin {
			all, err := p.CLIs.ListTools(ctx)
			if err != nil {
				return nil, err
			}
			org := []cliToolView{}
			personal := []cliToolView{}
			for _, s := range all {
				v := summaryToView(s)
				if s.Row.OwnerID == "" {
					org = append(org, v)
				} else {
					personal = append(personal, v)
				}
			}
			return map[string]any{"isAdmin": isAdmin, "org": org, "personal": personal}, nil
		}
		list, err := p.CLIs.ListForUser(ctx, owner.ID, acc.Roles)
		if err != nil {
			return nil, err
		}
		org := []cliToolView{}
		personal := []cliToolView{}
		for _, st := range list {
			v := userStatusToView(st)
			if st.Tool.Row.OwnerID == "" {
				org = append(org, v)
			} else {
				personal = append(personal, v)
			}
		}
		return map[string]any{"isAdmin": isAdmin, "org": org, "personal": personal}, nil

	case "_cli_tools_get":
		slug := strings.ToLower(strings.TrimSpace(in.Slug))
		if slug == "" {
			return nil, errors.New("slug is required")
		}
		scope := strings.ToLower(strings.TrimSpace(in.Scope))
		if scope == clis.ScopeOrg {
			s, err := p.CLIs.GetToolByOwnerSlug(ctx, "", slug)
			if err != nil {
				return nil, err
			}
			if !isAdmin && (s.Row.Enabled == 0 || !clis.RoleAllowed(acc.Roles, s.AllowedRoles)) {
				return nil, clis.ErrNotFound
			}
			return summaryToView(s), nil
		}
		if s, err := p.CLIs.GetToolByOwnerSlug(ctx, owner.ID, slug); err == nil {
			return summaryToView(s), nil
		} else if !errors.Is(err, clis.ErrNotFound) || scope == clis.ScopePersonal {
			return nil, err
		}
		// Fall back to org tool when scope was unspecified.
		s, err := p.CLIs.GetToolByOwnerSlug(ctx, "", slug)
		if err != nil {
			return nil, err
		}
		if !isAdmin && (s.Row.Enabled == 0 || !clis.RoleAllowed(acc.Roles, s.AllowedRoles)) {
			return nil, clis.ErrNotFound
		}
		return summaryToView(s), nil

	case "_cli_tools_apply":
		if in.Tool == nil {
			return nil, errors.New("tool definition is required")
		}
		scope := strings.ToLower(strings.TrimSpace(in.Scope))
		if scope == "" {
			scope = clis.ScopePersonal
		}
		ownerID := owner.ID
		if scope == clis.ScopeOrg {
			if !isAdmin {
				return nil, errors.New("only admins can create or update organization-wide tools; omit --org to save as a personal tool that an admin can promote")
			}
			ownerID = ""
		} else if scope != clis.ScopePersonal {
			return nil, fmt.Errorf("invalid scope %q (use personal or org)", scope)
		}

		var prevPkgs []string
		var prevScript string
		if ownerID == "" {
			prevPkgs, prevScript, _, _ = p.CLIs.LayerRecipe(ctx)
		}
		// Never accept raw secrets (OAuthClientSecret) from inside a sandbox.
		toolIn := clis.ToolInput{
			Slug:         in.Tool.Slug,
			Name:         in.Tool.Name,
			Description:  in.Tool.Description,
			Config:       in.Tool.Config,
			AllowedRoles: in.Tool.AllowedRoles,
			Enabled:      in.Tool.Enabled,
		}
		saved, created, err := p.CLIs.UpsertToolBySlug(ctx, owner.ID, ownerID, toolIn)
		if err != nil {
			return nil, err
		}
		layerTriggered := false
		if ownerID == "" && p.Images != nil {
			nextPkgs, nextScript, hasInstall, _ := p.CLIs.LayerRecipe(ctx)
			if hasInstall && (created || nextScript != prevScript || strings.Join(nextPkgs, ",") != strings.Join(prevPkgs, ",")) {
				if _, err := p.Images.SyncManagedLayer(ctx, owner.ID, clis.ManagedImageID, clis.ManagedImageName, nextPkgs, nextScript); err == nil {
					layerTriggered = true
				}
			}
		}
		action := "updated"
		if created {
			action = "created"
		}
		nextStep := ""
		if saved.Config.Auth.Mode != clis.AuthModeNone {
			nextStep = fmt.Sprintf("Ask your owner to connect their %s credential in Settings -> Tools.", saved.Row.Name)
		}
		return map[string]any{
			"action":             action,
			"scope":              saved.Scope(),
			"tool":               summaryToView(saved),
			"layerSyncTriggered": layerTriggered,
			"nextStep":           nextStep,
		}, nil

	case "_cli_tools_delete":
		slug := strings.ToLower(strings.TrimSpace(in.Slug))
		if slug == "" {
			return nil, errors.New("slug is required")
		}
		scope := strings.ToLower(strings.TrimSpace(in.Scope))
		if scope == "" {
			scope = clis.ScopePersonal
		}
		ownerID := owner.ID
		if scope == clis.ScopeOrg {
			if !isAdmin {
				return nil, errors.New("only admins can delete organization-wide tools")
			}
			ownerID = ""
		}
		sum, err := p.CLIs.GetToolByOwnerSlug(ctx, ownerID, slug)
		if err != nil {
			return nil, err
		}
		if err := p.CLIs.DeleteTool(ctx, owner.ID, sum.Row.ID); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "slug": sum.Row.Slug, "scope": sum.Scope()}, nil

	case "_cli_tools_toggle":
		slug := strings.ToLower(strings.TrimSpace(in.Slug))
		if slug == "" || in.Enabled == nil {
			return nil, errors.New("slug and enabled are required")
		}
		scope := strings.ToLower(strings.TrimSpace(in.Scope))
		ownerID := owner.ID
		if scope == clis.ScopeOrg {
			ownerID = ""
		}
		sum, err := p.CLIs.GetToolByOwnerSlug(ctx, ownerID, slug)
		if err != nil && scope == "" && errors.Is(err, clis.ErrNotFound) {
			sum, err = p.CLIs.GetToolByOwnerSlug(ctx, "", slug)
		}
		if err != nil {
			return nil, err
		}
		st, err := p.CLIs.SetUserPreference(ctx, owner.ID, acc.Roles, sum.Row.ID, *in.Enabled)
		if err != nil {
			return nil, err
		}
		return userStatusToView(st), nil

	case "_cli_tools_promote":
		if !isAdmin {
			return nil, errors.New("only admins can promote personal tools to organization-wide")
		}
		toolID := strings.TrimSpace(in.ID)
		if toolID == "" {
			return nil, errors.New("tool id is required (use `agenthold tools list --all` to find it)")
		}
		promoted, err := p.CLIs.PromoteTool(ctx, owner.ID, toolID, in.NewSlug, in.AllowedRoles)
		if err != nil {
			return nil, err
		}
		layerTriggered := false
		if p.Images != nil {
			if pkgs, script, hasInstall, err := p.CLIs.LayerRecipe(ctx); err == nil && hasInstall {
				if _, err := p.Images.SyncManagedLayer(ctx, owner.ID, clis.ManagedImageID, clis.ManagedImageName, pkgs, script); err == nil {
					layerTriggered = true
				}
			}
		}
		return map[string]any{
			"promoted":           true,
			"tool":               summaryToView(promoted),
			"layerSyncTriggered": layerTriggered,
		}, nil

	case "_cli_tools_layer_status":
		if !isAdmin {
			return nil, errors.New("only admins can inspect the shared org CLI layer")
		}
		_, _, hasInstall, _ := p.CLIs.LayerRecipe(ctx)
		resp := map[string]any{
			"hasInstall":     hasInstall,
			"latestRevision": int64(0),
			"readyArches":    []string{},
			"building":       false,
			"builds":         []map[string]any{},
		}
		if p.Images == nil {
			return resp, nil
		}
		if sum, err := p.Images.ManagedLayerSummary(ctx, clis.ManagedImageID); err == nil && sum != nil {
			resp["latestRevision"] = sum.Row.LatestRev
			if sum.ReadyArches != nil {
				resp["readyArches"] = sum.ReadyArches
			}
			resp["building"] = sum.Building
			if sum.LatestBuild != nil {
				resp["latestBuildStatus"] = sum.LatestBuild.Status
			}
		}
		if builds, err := p.Images.ListBuilds(ctx, clis.ManagedImageID); err == nil {
			items := make([]map[string]any, 0, len(builds))
			for _, b := range builds {
				items = append(items, map[string]any{
					"id":         b.ID,
					"revision":   b.Revision,
					"arch":       b.Arch,
					"status":     b.Status,
					"error":      b.Error,
					"startedAt":  b.StartedAt,
					"finishedAt": b.FinishedAt,
				})
			}
			resp["builds"] = items
		}
		return resp, nil

	case "_cli_tools_layer_build":
		if !isAdmin {
			return nil, errors.New("only admins can rebuild the shared org CLI layer")
		}
		if p.Images == nil {
			return nil, errors.New("image builds are not configured on this server")
		}
		pkgs, script, hasInstall, err := p.CLIs.LayerRecipe(ctx)
		if err != nil {
			return nil, err
		}
		if !hasInstall {
			return nil, errors.New("no enabled org tools define an install script or apt packages")
		}
		builds, err := p.Images.SyncManagedLayer(ctx, owner.ID, clis.ManagedImageID, clis.ManagedImageName, pkgs, script)
		if err != nil {
			return nil, err
		}
		items := make([]map[string]any, 0, len(builds))
		for _, b := range builds {
			items = append(items, map[string]any{
				"id":       b.ID,
				"revision": b.Revision,
				"arch":     b.Arch,
				"status":   b.Status,
			})
		}
		return map[string]any{"builds": items}, nil

	case "_cli_tools_layer_log":
		if !isAdmin {
			return nil, errors.New("only admins can read shared org CLI layer build logs")
		}
		if p.Images == nil {
			return nil, errors.New("image builds are not configured on this server")
		}
		buildID := strings.TrimSpace(in.BuildID)
		if buildID == "" {
			builds, err := p.Images.ListBuilds(ctx, clis.ManagedImageID)
			if err != nil {
				return nil, err
			}
			if len(builds) == 0 {
				return nil, errors.New("no CLI layer builds found")
			}
			buildID = builds[0].ID
		}
		b, err := p.Images.GetBuild(ctx, clis.ManagedImageID, buildID)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"id":       b.ID,
			"revision": b.Revision,
			"arch":     b.Arch,
			"status":   b.Status,
			"error":    b.Error,
			"log":      b.LogText,
		}, nil

	default:
		_ = caller
		return nil, fmt.Errorf("unknown tool %q", tool)
	}
}
