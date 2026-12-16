package skills

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

// ListForAgent returns all skills (enabled and disabled) installed on agentID.
func (s *Service) ListForAgent(ctx context.Context, agentID string) ([]Skill, error) {
	rows, err := s.Store.ListAgentSkills(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]Skill, 0, len(rows))
	for _, r := range rows {
		sk, err := FromAgentRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, nil
}

// ListEnabledForAgent returns enabled skills installed on agentID.
func (s *Service) ListEnabledForAgent(ctx context.Context, agentID string) ([]Skill, error) {
	rows, err := s.Store.ListEnabledAgentSkills(ctx, agentID)
	if err != nil {
		return nil, err
	}
	out := make([]Skill, 0, len(rows))
	for _, r := range rows {
		sk, err := FromAgentRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, nil
}

// GetForAgent returns one agent-scoped skill by ID.
func (s *Service) GetForAgent(ctx context.Context, agentID, skillID string) (Skill, error) {
	r, err := s.Store.GetAgentSkill(ctx, db.GetAgentSkillParams{ID: skillID, AgentID: agentID})
	if errors.Is(err, sql.ErrNoRows) {
		return Skill{}, ErrNotFound
	}
	if err != nil {
		return Skill{}, err
	}
	return FromAgentRow(r)
}

// GetForAgentBySlug returns one agent-scoped skill by slug.
func (s *Service) GetForAgentBySlug(ctx context.Context, agentID, slug string) (Skill, error) {
	r, err := s.Store.GetAgentSkillBySlug(ctx, db.GetAgentSkillBySlugParams{
		AgentID: agentID,
		Slug:    strings.ToLower(strings.TrimSpace(slug)),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Skill{}, ErrNotFound
	}
	if err != nil {
		return Skill{}, err
	}
	return FromAgentRow(r)
}

// CreateForAgent creates a manual skill attached to agentID.
func (s *Service) CreateForAgent(ctx context.Context, actorID, agentID string, in SkillInput) (Skill, error) {
	norm, err := validateSkillInput(in)
	if err != nil {
		return Skill{}, err
	}
	if _, err := s.Store.GetAgentSkillBySlug(ctx, db.GetAgentSkillBySlugParams{
		AgentID: agentID,
		Slug:    norm.Slug,
	}); err == nil {
		return Skill{}, ErrSlugTaken
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Skill{}, err
	}
	filesJSON, err := json.Marshal(norm.Files)
	if err != nil {
		return Skill{}, err
	}
	now := s.now().Unix()
	enabled := int64(1)
	if in.Enabled != nil && !*in.Enabled {
		enabled = 0
	}
	row := db.AgentSkill{
		ID:          id.New("askl"),
		AgentID:     agentID,
		Slug:        norm.Slug,
		Name:        norm.Name,
		Description: norm.Description,
		Content:     norm.Content,
		FilesJson:   string(filesJSON),
		SourceType:  SourceManual,
		Enabled:     enabled,
		CreatedBy:   actorID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.Store.CreateAgentSkill(ctx, db.CreateAgentSkillParams(row)); err != nil {
		return Skill{}, err
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			AgentID: agentID, UserID: actorID, Action: audit.SkillCreate, Target: row.Slug,
			Details: map[string]any{"id": row.ID, "scope": "agent"},
		})
	}
	s.changed(ctx, agentID)
	return FromAgentRow(row)
}

// UpdateForAgent updates an existing skill attached to agentID.
func (s *Service) UpdateForAgent(ctx context.Context, actorID, agentID, skillID string, in SkillInput) (Skill, error) {
	cur, err := s.Store.GetAgentSkill(ctx, db.GetAgentSkillParams{ID: skillID, AgentID: agentID})
	if errors.Is(err, sql.ErrNoRows) {
		return Skill{}, ErrNotFound
	}
	if err != nil {
		return Skill{}, err
	}
	norm, err := validateSkillInput(in)
	if err != nil {
		return Skill{}, err
	}
	if norm.Slug != cur.Slug {
		if other, err := s.Store.GetAgentSkillBySlug(ctx, db.GetAgentSkillBySlugParams{
			AgentID: agentID,
			Slug:    norm.Slug,
		}); err == nil && other.ID != cur.ID {
			return Skill{}, ErrSlugTaken
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Skill{}, err
		}
	}
	filesJSON, err := json.Marshal(norm.Files)
	if err != nil {
		return Skill{}, err
	}
	enabled := cur.Enabled
	if in.Enabled != nil {
		if *in.Enabled {
			enabled = 1
		} else {
			enabled = 0
		}
	}
	now := s.now().Unix()
	if err := s.Store.UpdateAgentSkill(ctx, db.UpdateAgentSkillParams{
		Slug:          norm.Slug,
		Name:          norm.Name,
		Description:   norm.Description,
		Content:       norm.Content,
		FilesJson:     string(filesJSON),
		SourceType:    cur.SourceType,
		SourceRepo:    cur.SourceRepo,
		SourceRef:     cur.SourceRef,
		SourcePath:    cur.SourcePath,
		SourceSkillID: cur.SourceSkillID,
		SourceUrl:     cur.SourceUrl,
		Enabled:       enabled,
		UpdatedAt:     now,
		ID:            cur.ID,
		AgentID:       agentID,
	}); err != nil {
		return Skill{}, err
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			AgentID: agentID, UserID: actorID, Action: audit.SkillUpdate, Target: norm.Slug,
			Details: map[string]any{"id": cur.ID, "scope": "agent", "enabled": enabled == 1},
		})
	}
	s.changed(ctx, agentID)
	return s.GetForAgent(ctx, agentID, cur.ID)
}

// UpsertForAgentBySlug creates or updates a manual agent skill by slug.
func (s *Service) UpsertForAgentBySlug(ctx context.Context, actorID, agentID string, in SkillInput) (Skill, bool, error) {
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if cur, err := s.Store.GetAgentSkillBySlug(ctx, db.GetAgentSkillBySlugParams{
		AgentID: agentID,
		Slug:    slug,
	}); err == nil {
		sk, err := s.UpdateForAgent(ctx, actorID, agentID, cur.ID, in)
		return sk, false, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Skill{}, false, err
	}
	sk, err := s.CreateForAgent(ctx, actorID, agentID, in)
	return sk, true, err
}

// SetEnabledForAgent toggles an agent skill on or off by slug.
func (s *Service) SetEnabledForAgent(ctx context.Context, actorID, agentID, slug string, enabled bool) (Skill, error) {
	cur, err := s.GetForAgentBySlug(ctx, agentID, slug)
	if err != nil {
		return Skill{}, err
	}
	return s.UpdateForAgent(ctx, actorID, agentID, cur.ID, SkillInput{
		Slug:        cur.Slug,
		Name:        cur.Name,
		Description: cur.Description,
		Content:     cur.Content,
		Files:       cur.Files,
		Enabled:     &enabled,
	})
}

// DeleteForAgent removes an agent skill and syncs the running agent.
func (s *Service) DeleteForAgent(ctx context.Context, actorID, agentID, skillID string) error {
	cur, err := s.Store.GetAgentSkill(ctx, db.GetAgentSkillParams{ID: skillID, AgentID: agentID})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	n, err := s.Store.DeleteAgentSkill(ctx, db.DeleteAgentSkillParams{ID: skillID, AgentID: agentID})
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			AgentID: agentID, UserID: actorID, Action: audit.SkillDelete, Target: cur.Slug,
			Details: map[string]any{"id": skillID, "scope": "agent"},
		})
	}
	s.changed(ctx, agentID)
	return nil
}

// InstallForAgentFromSource fetches a skill from skills.sh or any public GitHub
// repo and installs it onto agentID.
func (s *Service) InstallForAgentFromSource(ctx context.Context, actorID, agentID string, in InstallInput) (Skill, bool, error) {
	remote, err := s.FetchRemoteSkill(ctx, in.Source, in.SkillID, in.Path)
	if err != nil {
		return Skill{}, false, err
	}
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if slug == "" {
		slug = remote.Slug
	}
	if err := ValidateSlug(slug); err != nil {
		return Skill{}, false, err
	}
	files, err := ValidateFiles(remote.Content, remote.Files)
	if err != nil {
		return Skill{}, false, err
	}
	filesJSON, err := json.Marshal(files)
	if err != nil {
		return Skill{}, false, err
	}
	name := strings.TrimSpace(remote.Name)
	if name == "" {
		name = slug
	}
	enabled := int64(1)
	if in.Enabled != nil && !*in.Enabled {
		enabled = 0
	}
	now := s.now().Unix()

	existing, err := s.Store.GetAgentSkillBySlug(ctx, db.GetAgentSkillBySlugParams{
		AgentID: agentID,
		Slug:    slug,
	})
	if err == nil {
		if !in.Overwrite {
			return Skill{}, false, ErrSlugTaken
		}
		if err := s.Store.UpdateAgentSkill(ctx, db.UpdateAgentSkillParams{
			Slug:          slug,
			Name:          name,
			Description:   remote.Description,
			Content:       remote.Content,
			FilesJson:     string(filesJSON),
			SourceType:    remote.SourceType,
			SourceRepo:    remote.SourceRepo,
			SourceRef:     remote.SourceRef,
			SourcePath:    remote.Path,
			SourceSkillID: remote.SkillID,
			SourceUrl:     remote.SourceURL,
			Enabled:       enabled,
			UpdatedAt:     now,
			ID:            existing.ID,
			AgentID:       agentID,
		}); err != nil {
			return Skill{}, false, err
		}
		if s.Audit != nil {
			s.Audit.Record(ctx, audit.Entry{
				AgentID: agentID, UserID: actorID, Action: audit.SkillInstall, Target: slug,
				Details: map[string]any{"id": existing.ID, "scope": "agent", "source": remote.SourceRepo, "updated": true},
			})
		}
		s.changed(ctx, agentID)
		sk, err := s.GetForAgent(ctx, agentID, existing.ID)
		return sk, false, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Skill{}, false, err
	}

	row := db.AgentSkill{
		ID:            id.New("askl"),
		AgentID:       agentID,
		Slug:          slug,
		Name:          name,
		Description:   remote.Description,
		Content:       remote.Content,
		FilesJson:     string(filesJSON),
		SourceType:    remote.SourceType,
		SourceRepo:    remote.SourceRepo,
		SourceRef:     remote.SourceRef,
		SourcePath:    remote.Path,
		SourceSkillID: remote.SkillID,
		SourceUrl:     remote.SourceURL,
		Enabled:       enabled,
		CreatedBy:     actorID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := s.Store.CreateAgentSkill(ctx, db.CreateAgentSkillParams(row)); err != nil {
		return Skill{}, false, err
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			AgentID: agentID, UserID: actorID, Action: audit.SkillInstall, Target: slug,
			Details: map[string]any{"id": row.ID, "scope": "agent", "source": remote.SourceRepo, "created": true},
		})
	}
	s.changed(ctx, agentID)
	sk, err := FromAgentRow(row)
	return sk, true, err
}

// RefreshForAgent re-fetches an agent skill from its upstream GitHub / skills.sh source.
func (s *Service) RefreshForAgent(ctx context.Context, actorID, agentID, skillID string) (Skill, error) {
	cur, err := s.Store.GetAgentSkill(ctx, db.GetAgentSkillParams{ID: skillID, AgentID: agentID})
	if errors.Is(err, sql.ErrNoRows) {
		return Skill{}, ErrNotFound
	}
	if err != nil {
		return Skill{}, err
	}
	if cur.SourceRepo == "" {
		return Skill{}, fmt.Errorf("%w: skill %q has no external source to refresh", ErrValidation, cur.Slug)
	}
	remote, err := s.FetchRemoteSkill(ctx, cur.SourceRepo, cur.SourceSkillID, cur.SourcePath)
	if err != nil {
		return Skill{}, err
	}
	files, err := ValidateFiles(remote.Content, remote.Files)
	if err != nil {
		return Skill{}, err
	}
	filesJSON, err := json.Marshal(files)
	if err != nil {
		return Skill{}, err
	}
	name := strings.TrimSpace(remote.Name)
	if name == "" {
		name = cur.Name
	}
	now := s.now().Unix()
	if err := s.Store.UpdateAgentSkill(ctx, db.UpdateAgentSkillParams{
		Slug:          cur.Slug,
		Name:          name,
		Description:   remote.Description,
		Content:       remote.Content,
		FilesJson:     string(filesJSON),
		SourceType:    cur.SourceType,
		SourceRepo:    remote.SourceRepo,
		SourceRef:     remote.SourceRef,
		SourcePath:    remote.Path,
		SourceSkillID: remote.SkillID,
		SourceUrl:     remote.SourceURL,
		Enabled:       cur.Enabled,
		UpdatedAt:     now,
		ID:            cur.ID,
		AgentID:       agentID,
	}); err != nil {
		return Skill{}, err
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			AgentID: agentID, UserID: actorID, Action: audit.SkillRefresh, Target: cur.Slug,
			Details: map[string]any{"id": cur.ID, "scope": "agent", "ref": remote.SourceRef},
		})
	}
	s.changed(ctx, agentID)
	return s.GetForAgent(ctx, agentID, cur.ID)
}

// CopyAgentSkillsTx copies all agent_skills rows from srcAgentID to dstAgentID
// inside an existing database transaction (used when cloning an agent).
func CopyAgentSkillsTx(ctx context.Context, q *db.Queries, srcAgentID, dstAgentID string, now int64) error {
	rows, err := q.ListAgentSkills(ctx, srcAgentID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := q.CreateAgentSkill(ctx, db.CreateAgentSkillParams{
			ID:            id.New("askl"),
			AgentID:       dstAgentID,
			Slug:          r.Slug,
			Name:          r.Name,
			Description:   r.Description,
			Content:       r.Content,
			FilesJson:     r.FilesJson,
			SourceType:    r.SourceType,
			SourceRepo:    r.SourceRepo,
			SourceRef:     r.SourceRef,
			SourcePath:    r.SourcePath,
			SourceSkillID: r.SourceSkillID,
			SourceUrl:     r.SourceUrl,
			Enabled:       r.Enabled,
			CreatedBy:     r.CreatedBy,
			CreatedAt:     now,
			UpdatedAt:     now,
		}); err != nil {
			return err
		}
	}
	return nil
}
