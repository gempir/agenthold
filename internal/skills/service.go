package skills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/audit"
	"github.com/gempir/agenthold/internal/harness"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
	"github.com/gempir/agenthold/internal/tunnel"
)

// Service manages global organization skills, external catalog/GitHub fetches,
// and syncing skill folders into agent sandboxes across all harnesses.
type Service struct {
	Store *store.Store
	Audit *audit.Log
	// HTTP overrides the outbound HTTP client (used in tests). When nil, an
	// SSRF-safe client blocking loopback/private/link-local addresses is used.
	HTTP *http.Client
	Log  *slog.Logger
	Now  func() time.Time

	// CatalogBaseURL overrides https://skills.sh (used in tests).
	CatalogBaseURL string
	// GitHubBaseURL overrides https://github.com (used in tests).
	GitHubBaseURL string

	// PushAgentFiles pushes updated skills to running agents when skills change.
	// When agentID is empty, all running agents are synced; otherwise only that agent.
	PushAgentFiles func(ctx context.Context, agentID string)

	// ToolSkills resolves optional skills attached to enabled CLI/MCP tools for
	// an agent's owner.
	ToolSkills func(ctx context.Context, ag db.Agent) ([]DeliveredSkill, error)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) httpClient() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	tr := &http.Transport{
		DialContext: dialPublicOnly,
	}
	return &http.Client{
		Timeout:   45 * time.Second,
		Transport: tr,
	}
}

func dialPublicOnly(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsPrivate() {
			return nil, fmt.Errorf("refusing connection to non-public address %s", host)
		}
	}
	var dialer net.Dialer
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		err = dialErr
	}
	if err == nil {
		err = fmt.Errorf("host %s resolved to no addresses", host)
	}
	return nil, err
}

func (s *Service) changed(ctx context.Context, agentID string) {
	if s.PushAgentFiles != nil {
		go s.PushAgentFiles(context.WithoutCancel(ctx), agentID)
	}
}

// List returns all global skills (enabled and disabled).
func (s *Service) List(ctx context.Context) ([]Skill, error) {
	rows, err := s.Store.ListSkills(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Skill, 0, len(rows))
	for _, r := range rows {
		sk, err := FromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, nil
}

// ListEnabled returns all enabled global skills.
func (s *Service) ListEnabled(ctx context.Context) ([]Skill, error) {
	rows, err := s.Store.ListEnabledSkills(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Skill, 0, len(rows))
	for _, r := range rows {
		sk, err := FromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, sk)
	}
	return out, nil
}

// Get returns a single global skill by ID.
func (s *Service) Get(ctx context.Context, skillID string) (Skill, error) {
	r, err := s.Store.GetSkill(ctx, skillID)
	if errors.Is(err, sql.ErrNoRows) {
		return Skill{}, ErrNotFound
	}
	if err != nil {
		return Skill{}, err
	}
	return FromRow(r)
}

// GetBySlug returns a single global skill by slug.
func (s *Service) GetBySlug(ctx context.Context, slug string) (Skill, error) {
	r, err := s.Store.GetSkillBySlug(ctx, strings.ToLower(strings.TrimSpace(slug)))
	if errors.Is(err, sql.ErrNoRows) {
		return Skill{}, ErrNotFound
	}
	if err != nil {
		return Skill{}, err
	}
	return FromRow(r)
}

// Create creates a new manual global skill.
func (s *Service) Create(ctx context.Context, actorID string, in SkillInput) (Skill, error) {
	norm, err := validateSkillInput(in)
	if err != nil {
		return Skill{}, err
	}
	if _, err := s.Store.GetSkillBySlug(ctx, norm.Slug); err == nil {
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
	row := db.Skill{
		ID:          id.New("skl"),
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
	if err := s.Store.CreateSkill(ctx, db.CreateSkillParams(row)); err != nil {
		return Skill{}, err
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			UserID: actorID, Action: audit.SkillCreate, Target: row.Slug,
			Details: map[string]any{"id": row.ID},
		})
	}
	s.changed(ctx, "")
	return FromRow(row)
}

// Update updates an existing global skill by ID.
func (s *Service) Update(ctx context.Context, actorID, skillID string, in SkillInput) (Skill, error) {
	cur, err := s.Store.GetSkill(ctx, skillID)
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
		if other, err := s.Store.GetSkillBySlug(ctx, norm.Slug); err == nil && other.ID != cur.ID {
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
	if err := s.Store.UpdateSkill(ctx, db.UpdateSkillParams{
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
	}); err != nil {
		return Skill{}, err
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			UserID: actorID, Action: audit.SkillUpdate, Target: norm.Slug,
			Details: map[string]any{"id": cur.ID, "enabled": enabled == 1},
		})
	}
	s.changed(ctx, "")
	return s.Get(ctx, cur.ID)
}

// UpsertBySlug creates or updates a manual global skill identified by slug.
func (s *Service) UpsertBySlug(ctx context.Context, actorID string, in SkillInput) (Skill, bool, error) {
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	if cur, err := s.Store.GetSkillBySlug(ctx, slug); err == nil {
		sk, err := s.Update(ctx, actorID, cur.ID, in)
		return sk, false, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Skill{}, false, err
	}
	sk, err := s.Create(ctx, actorID, in)
	return sk, true, err
}

// SetEnabled toggles a global skill on or off by slug.
func (s *Service) SetEnabled(ctx context.Context, actorID, slug string, enabled bool) (Skill, error) {
	cur, err := s.GetBySlug(ctx, slug)
	if err != nil {
		return Skill{}, err
	}
	return s.Update(ctx, actorID, cur.ID, SkillInput{
		Slug:        cur.Slug,
		Name:        cur.Name,
		Description: cur.Description,
		Content:     cur.Content,
		Files:       cur.Files,
		Enabled:     &enabled,
	})
}

// Delete removes a global skill by ID and syncs running agents.
func (s *Service) Delete(ctx context.Context, actorID, skillID string) error {
	cur, err := s.Store.GetSkill(ctx, skillID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	n, err := s.Store.DeleteSkill(ctx, skillID)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			UserID: actorID, Action: audit.SkillDelete, Target: cur.Slug,
			Details: map[string]any{"id": skillID},
		})
	}
	s.changed(ctx, "")
	return nil
}

// InstallFromSource fetches a skill from skills.sh, any public GitHub repo,
// or a .well-known/skills host, and saves it as a global skill.
func (s *Service) InstallFromSource(ctx context.Context, actorID string, in InstallInput) (Skill, bool, error) {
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

	existing, err := s.Store.GetSkillBySlug(ctx, slug)
	if err == nil {
		if !in.Overwrite {
			return Skill{}, false, ErrSlugTaken
		}
		if err := s.Store.UpdateSkill(ctx, db.UpdateSkillParams{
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
		}); err != nil {
			return Skill{}, false, err
		}
		if s.Audit != nil {
			s.Audit.Record(ctx, audit.Entry{
				UserID: actorID, Action: audit.SkillInstall, Target: slug,
				Details: map[string]any{"id": existing.ID, "source": remote.SourceRepo, "updated": true},
			})
		}
		s.changed(ctx, "")
		sk, err := s.Get(ctx, existing.ID)
		return sk, false, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Skill{}, false, err
	}

	row := db.Skill{
		ID:            id.New("skl"),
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
	if err := s.Store.CreateSkill(ctx, db.CreateSkillParams(row)); err != nil {
		return Skill{}, false, err
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			UserID: actorID, Action: audit.SkillInstall, Target: slug,
			Details: map[string]any{"id": row.ID, "source": remote.SourceRepo, "created": true},
		})
	}
	s.changed(ctx, "")
	sk, err := FromRow(row)
	return sk, true, err
}

// Refresh re-fetches an installed GitHub / skills.sh global skill from its
// upstream source to pick up the latest version.
func (s *Service) Refresh(ctx context.Context, actorID, skillID string) (Skill, error) {
	cur, err := s.Store.GetSkill(ctx, skillID)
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
	if err := s.Store.UpdateSkill(ctx, db.UpdateSkillParams{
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
	}); err != nil {
		return Skill{}, err
	}
	if s.Audit != nil {
		s.Audit.Record(ctx, audit.Entry{
			UserID: actorID, Action: audit.SkillRefresh, Target: cur.Slug,
			Details: map[string]any{"id": cur.ID, "ref": remote.SourceRef},
		})
	}
	s.changed(ctx, "")
	return s.Get(ctx, cur.ID)
}

func validateSkillInput(in SkillInput) (SkillInput, error) {
	slug := strings.ToLower(strings.TrimSpace(in.Slug))
	name := strings.TrimSpace(in.Name)
	desc := strings.TrimSpace(in.Description)
	content := strings.TrimSpace(in.Content)
	if content == "" {
		return SkillInput{}, fmt.Errorf("%w: SKILL.md content is required", ErrValidation)
	}
	fmName, fmDesc, _ := ParseFrontmatter(content)
	if name == "" {
		name = fmName
	}
	if desc == "" {
		desc = fmDesc
	}
	if slug == "" {
		slug = NormalizeSlug(name)
	}
	if err := ValidateSlug(slug); err != nil {
		return SkillInput{}, err
	}
	if name == "" {
		name = slug
	}
	files, err := ValidateFiles(in.Content, in.Files)
	if err != nil {
		return SkillInput{}, err
	}
	return SkillInput{
		Slug:        slug,
		Name:        name,
		Description: desc,
		Content:     in.Content,
		Files:       files,
		Enabled:     in.Enabled,
	}, nil
}

type managedSkillsManifest struct {
	Skills map[string]managedSkillRecord `json:"skills"`
}

type managedSkillRecord struct {
	Hash  string   `json:"hash"`
	Files []string `json:"files"`
	Links []string `json:"links"`
}

// DeliveredForAgent resolves all skills active for ag:
// 1. Enabled agent-specific skills (highest precedence on slug collision)
// 2. Enabled global organization skills
// 3. Enabled tool-attached skills for ag's owner
func (s *Service) DeliveredForAgent(ctx context.Context, ag db.Agent) ([]DeliveredSkill, error) {
	agentSkills, err := s.ListEnabledForAgent(ctx, ag.ID)
	if err != nil {
		return nil, err
	}
	global, err := s.ListEnabled(ctx)
	if err != nil {
		return nil, err
	}
	bySlug := make(map[string]DeliveredSkill, len(agentSkills)+len(global))
	order := make([]string, 0, len(agentSkills)+len(global))
	for _, sk := range agentSkills {
		bySlug[sk.Slug] = DeliveredSkill{
			Slug:        sk.Slug,
			Name:        sk.Name,
			Description: sk.Description,
			Content:     sk.Content,
			Files:       sk.Files,
		}
		order = append(order, sk.Slug)
	}
	for _, sk := range global {
		if _, exists := bySlug[sk.Slug]; exists {
			continue
		}
		bySlug[sk.Slug] = DeliveredSkill{
			Slug:        sk.Slug,
			Name:        sk.Name,
			Description: sk.Description,
			Content:     sk.Content,
			Files:       sk.Files,
		}
		order = append(order, sk.Slug)
	}
	if s.ToolSkills != nil {
		toolSkills, err := s.ToolSkills(ctx, ag)
		if err != nil {
			s.log().Warn("skills: resolve tool skills", "agent", ag.ID, "err", err)
		} else {
			for _, ts := range toolSkills {
				if err := ValidateSlug(ts.Slug); err != nil {
					continue
				}
				if _, exists := bySlug[ts.Slug]; exists {
					continue
				}
				bySlug[ts.Slug] = ts
				order = append(order, ts.Slug)
			}
		}
	}
	slices.Sort(order)
	out := make([]DeliveredSkill, 0, len(order))
	for _, slug := range order {
		out = append(out, bySlug[slug])
	}
	return out, nil
}

// targetSkillDirs returns the deduplicated list of per-harness skill directories
// (relative to $HOME) that should symlink to CanonicalSkillsDir.
func targetSkillDirs(agentHarness string) []string {
	seen := map[string]bool{CanonicalSkillsDir: true}
	var dirs []string
	add := func(d string) {
		d = strings.Trim(strings.TrimSpace(d), "/")
		if d == "" || seen[d] {
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	for _, ad := range harness.List(false) {
		add(ad.SkillsDir)
	}
	if agentHarness != "" {
		if ad, ok := harness.Get(agentHarness); ok {
			add(ad.SkillsDir)
		}
	}
	slices.Sort(dirs)
	return dirs
}

// Prepare synchronizes all enabled global skills and active tool-attached skills
// into the agent's sandbox under .agents/skills/<slug>/ and symlinks them into
// every harness's user-level skills directory.
func (s *Service) Prepare(ctx context.Context, ag db.Agent, ts *tunnel.Session) error {
	delivered, err := s.DeliveredForAgent(ctx, ag)
	if err != nil {
		return err
	}
	linkDirs := targetSkillDirs(ag.Harness)

	prev := managedSkillsManifest{Skills: map[string]managedSkillRecord{}}
	var manifestBuf bytes.Buffer
	if err := ts.ReadFile(ctx, ManagedManifestPath, nil, &manifestBuf); err != nil {
		if !tunnel.IsMissingFile(err) {
			return fmt.Errorf("read %s: %w", ManagedManifestPath, err)
		}
	} else {
		if err := json.Unmarshal(manifestBuf.Bytes(), &prev); err != nil {
			return fmt.Errorf("decode %s: %w", ManagedManifestPath, err)
		}
		if prev.Skills == nil {
			prev.Skills = map[string]managedSkillRecord{}
		}
	}

	for slug, rec := range prev.Skills {
		if err := ValidateSlug(slug); err != nil {
			return err
		}
		for _, f := range rec.Files {
			if f == "SKILL.md" {
				continue
			}
			if clean, err := ValidateSkillFilePath(f); err != nil || clean != f {
				return fmt.Errorf("invalid managed skill file %q", f)
			}
		}
		for _, link := range rec.Links {
			if path.Base(link) != slug || !slices.Contains(linkDirs, path.Dir(link)) || path.Clean(link) != link {
				return fmt.Errorf("invalid managed skill link %q", link)
			}
		}
	}
	desired := make(map[string]DeliveredSkill, len(delivered))
	for _, sk := range delivered {
		desired[sk.Slug] = sk
	}

	next := managedSkillsManifest{Skills: make(map[string]managedSkillRecord, len(delivered))}
	changed := false

	// Remove skills that were previously managed by agenthold and are no longer desired.
	for slug, rec := range prev.Skills {
		if _, keep := desired[slug]; keep {
			continue
		}
		for _, link := range rec.Links {
			if err := ts.RemoveIfExists(ctx, link, false); err != nil {
				return err
			}
		}
		if err := ts.RemoveIfExists(ctx, path.Join(CanonicalSkillsDir, slug), true); err != nil {
			return err
		}
		changed = true
	}

	// Write new or updated skills and ensure harness symlinks exist.
	for _, sk := range delivered {
		renderedMD := EnsureFrontmatter(sk.Slug, sk.Name, sk.Description, sk.Content)
		links := make([]string, 0, len(linkDirs))
		for _, dir := range linkDirs {
			links = append(links, path.Join(dir, sk.Slug))
		}
		filesList := make([]string, 0, 1+len(sk.Files))
		filesList = append(filesList, "SKILL.md")
		for _, f := range sk.Files {
			filesList = append(filesList, f.Path)
		}
		slices.Sort(filesList)
		hash := skillHash(renderedMD, sk.Files, links)

		prevRec, wasManaged := prev.Skills[sk.Slug]
		if wasManaged && prevRec.Hash == hash && slices.Equal(prevRec.Links, links) {
			next.Skills[sk.Slug] = prevRec
			continue
		}

		baseDir := path.Join(CanonicalSkillsDir, sk.Slug)
		if err := ts.Mkdir(ctx, baseDir, true); err != nil {
			return fmt.Errorf("mkdir skill %s: %w", sk.Slug, err)
		}

		// Remove stale files from a previous version of this managed skill.
		if wasManaged {
			desiredSet := make(map[string]bool, len(filesList))
			for _, f := range filesList {
				desiredSet[f] = true
			}
			for _, oldFile := range prevRec.Files {
				if !desiredSet[oldFile] {
					if err := ts.RemoveIfExists(ctx, path.Join(baseDir, oldFile), false); err != nil {
						return err
					}
				}
			}
			linkSet := make(map[string]bool, len(links))
			for _, l := range links {
				linkSet[l] = true
			}
			for _, oldLink := range prevRec.Links {
				if !linkSet[oldLink] {
					if err := ts.RemoveIfExists(ctx, oldLink, false); err != nil {
						return err
					}
				}
			}
		}

		if err := ts.WriteFile(ctx, path.Join(baseDir, "SKILL.md"), 0o644, strings.NewReader(renderedMD)); err != nil {
			return fmt.Errorf("write skill %s SKILL.md: %w", sk.Slug, err)
		}
		for _, f := range sk.Files {
			mode := os.FileMode(0o644)
			if f.Executable {
				mode = 0o755
			}
			if err := ts.WriteFile(ctx, path.Join(baseDir, f.Path), mode, strings.NewReader(f.Content)); err != nil {
				return fmt.Errorf("write skill %s file %s: %w", sk.Slug, f.Path, err)
			}
		}

		var createdLinks []string
		for _, dir := range linkDirs {
			if err := ts.Mkdir(ctx, dir, true); err != nil {
				s.log().Warn("skills: mkdir harness dir", "agent", ag.ID, "dir", dir, "err", err)
				continue
			}
			linkPath := path.Join(dir, sk.Slug)
			target, err := filepath.Rel(dir, baseDir)
			if err != nil {
				continue
			}
			target = filepath.ToSlash(target)
			if err := ts.Symlink(ctx, linkPath, target); err != nil {
				// Leave user-created directories untouched rather than failing boot.
				s.log().Warn("skills: symlink skill", "agent", ag.ID, "link", linkPath, "target", target, "err", err)
				continue
			}
			createdLinks = append(createdLinks, linkPath)
		}

		next.Skills[sk.Slug] = managedSkillRecord{
			Hash:  hash,
			Files: filesList,
			Links: createdLinks,
		}
		changed = true
	}

	if changed || (len(next.Skills) == 0 && len(prev.Skills) > 0) {
		raw, err := json.Marshal(next)
		if err == nil {
			if err := ts.WriteFile(ctx, ManagedManifestPath, 0o600, bytes.NewReader(raw)); err != nil {
				return fmt.Errorf("write %s: %w", ManagedManifestPath, err)
			}
		}
	}
	return nil
}

func skillHash(md string, files []SkillFile, links []string) string {
	h := sha256.New()
	_, _ = h.Write([]byte("SKILL.md\x00"))
	_, _ = h.Write([]byte(md))
	_, _ = h.Write([]byte("\x00"))
	for _, f := range files {
		_, _ = h.Write([]byte(f.Path))
		if f.Executable {
			_, _ = h.Write([]byte("\x01"))
		} else {
			_, _ = h.Write([]byte("\x00"))
		}
		_, _ = h.Write([]byte(f.Content))
		_, _ = h.Write([]byte("\x00"))
	}
	for _, l := range links {
		_, _ = h.Write([]byte("L:"))
		_, _ = h.Write([]byte(l))
		_, _ = h.Write([]byte("\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// GuideSection returns a short AGENTS.md hint about the in-sandbox skills CLI.
func (s *Service) GuideSection() string {
	return "## Skills\n\nRun `agenthold skills --help` to list installed skills, browse skills.sh, or install skills from skills.sh or any public GitHub repository into this agent (or globally with `--global` for admins)."
}
