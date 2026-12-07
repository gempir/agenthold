package skills

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const defaultGitHubBaseURL = "https://github.com"

var (
	ghOwnerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	ghRepoRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	ghRefRe   = regexp.MustCompile(`^[A-Za-z0-9._/@-]{1,128}$`)
	hexSHARe  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// ParsedSource describes a normalized GitHub repository or well-known skill host.
type ParsedSource struct {
	Kind       string // "github" | "wellknown"
	SourceType string // SourceGitHub | SourceSkillsSH
	Owner      string
	Repo       string
	Ref        string // defaults to "HEAD" for GitHub
	Subpath    string // optional directory path inside the repo
	SkillID    string // optional skill id (e.g. from skills.sh URL)
	Host       string // non-empty for "wellknown"
	Original   string
}

func (s *Service) githubBaseURL() string {
	if u := strings.TrimRight(strings.TrimSpace(s.GitHubBaseURL), "/"); u != "" {
		return u
	}
	return defaultGitHubBaseURL
}

// ParseSource parses a GitHub shorthand ("owner/repo", "owner/repo@ref"),
// a GitHub URL ("https://github.com/owner/repo[/tree/ref/path]"),
// a skills.sh URL ("https://skills.sh/owner/repo/skill-id"),
// or a domain hosting /.well-known/skills/index.json.
func ParseSource(raw string) (ParsedSource, error) {
	orig := strings.TrimSpace(raw)
	if orig == "" {
		return ParsedSource{}, fmt.Errorf("%w: source is required", ErrValidation)
	}
	// Strip leading "https://" or "http://" if present.
	if strings.HasPrefix(orig, "http://") || strings.HasPrefix(orig, "https://") {
		u, err := url.Parse(orig)
		if err != nil || u.Host == "" {
			return ParsedSource{}, fmt.Errorf("%w: invalid source URL %q", ErrValidation, orig)
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			return ParsedSource{}, fmt.Errorf("%w: unsupported URL scheme %q", ErrValidation, u.Scheme)
		}
		host := strings.ToLower(u.Hostname())
		segs := splitCleanPath(u.Path)
		switch host {
		case "github.com", "www.github.com":
			return parseGitHubSegments(orig, SourceGitHub, segs)
		case "skills.sh", "www.skills.sh":
			if len(segs) == 2 && strings.Contains(segs[0], ".") {
				return ParsedSource{
					Kind:       "wellknown",
					SourceType: SourceSkillsSH,
					Host:       strings.ToLower(segs[0]),
					SkillID:    segs[1],
					Original:   orig,
				}, nil
			}
			if len(segs) >= 3 {
				ps, err := parseGitHubSegments(orig, SourceSkillsSH, segs[:2])
				if err != nil {
					return ParsedSource{}, err
				}
				ps.SkillID = segs[2]
				return ps, nil
			}
			if len(segs) == 2 {
				return parseGitHubSegments(orig, SourceSkillsSH, segs)
			}
			return ParsedSource{}, fmt.Errorf("%w: invalid skills.sh URL %q", ErrValidation, orig)
		default:
			if !strings.Contains(host, ".") {
				return ParsedSource{}, fmt.Errorf("%w: unsupported source host %q", ErrValidation, host)
			}
			ps := ParsedSource{
				Kind:       "wellknown",
				SourceType: SourceSkillsSH,
				Host:       host,
				Original:   orig,
			}
			if len(segs) > 0 && segs[0] != ".well-known" {
				ps.SkillID = segs[len(segs)-1]
			}
			return ps, nil
		}
	}

	// Bare "github.com/owner/repo..." or "skills.sh/owner/repo/skill"
	lower := strings.ToLower(orig)
	if strings.HasPrefix(lower, "github.com/") || strings.HasPrefix(lower, "www.github.com/") ||
		strings.HasPrefix(lower, "skills.sh/") || strings.HasPrefix(lower, "www.skills.sh/") {
		return ParseSource("https://" + orig)
	}

	// Bare domain for .well-known/skills (e.g. "open.feishu.cn" or "open.feishu.cn/lark-event")
	segs := splitCleanPath(orig)
	if len(segs) >= 1 && strings.Contains(segs[0], ".") && !strings.Contains(segs[0], "@") {
		ps := ParsedSource{
			Kind:       "wellknown",
			SourceType: SourceSkillsSH,
			Host:       strings.ToLower(segs[0]),
			Original:   orig,
		}
		if len(segs) >= 2 {
			ps.SkillID = segs[1]
		}
		return ps, nil
	}

	// Shorthand "owner/repo" or "owner/repo@ref" or "owner/repo/subpath"
	if len(segs) < 2 {
		return ParsedSource{}, fmt.Errorf("%w: expected GitHub repo (owner/repo or https://github.com/owner/repo), got %q", ErrValidation, orig)
	}
	owner := segs[0]
	repoPart := segs[1]
	ref := "HEAD"
	if at := strings.IndexByte(repoPart, '@'); at >= 0 {
		ref = strings.TrimSpace(repoPart[at+1:])
		repoPart = repoPart[:at]
	}
	repo := strings.TrimSuffix(repoPart, ".git")
	if !ghOwnerRe.MatchString(owner) || !ghRepoRe.MatchString(repo) {
		return ParsedSource{}, fmt.Errorf("%w: invalid GitHub repository %q", ErrValidation, orig)
	}
	if ref == "" || !ghRefRe.MatchString(ref) || strings.Contains(ref, "..") {
		return ParsedSource{}, fmt.Errorf("%w: invalid git ref %q", ErrValidation, ref)
	}
	subpath := ""
	if len(segs) > 2 {
		subpath = strings.Join(segs[2:], "/")
		if strings.EqualFold(path.Base(subpath), "SKILL.md") {
			subpath = path.Dir(subpath)
			if subpath == "." {
				subpath = ""
			}
		}
	}
	return ParsedSource{
		Kind:       "github",
		SourceType: SourceGitHub,
		Owner:      owner,
		Repo:       repo,
		Ref:        ref,
		Subpath:    subpath,
		Original:   orig,
	}, nil
}

func parseGitHubSegments(orig, sourceType string, segs []string) (ParsedSource, error) {
	if len(segs) < 2 {
		return ParsedSource{}, fmt.Errorf("%w: GitHub URL must include owner and repo: %q", ErrValidation, orig)
	}
	owner := segs[0]
	repo := strings.TrimSuffix(segs[1], ".git")
	if !ghOwnerRe.MatchString(owner) || !ghRepoRe.MatchString(repo) {
		return ParsedSource{}, fmt.Errorf("%w: invalid GitHub repository %s/%s", ErrValidation, owner, repo)
	}
	ref := "HEAD"
	subpath := ""
	if len(segs) >= 4 && (segs[2] == "tree" || segs[2] == "blob") {
		ref = segs[3]
		if len(segs) > 4 {
			subpath = strings.Join(segs[4:], "/")
		}
		if segs[2] == "blob" && strings.EqualFold(path.Base(subpath), "SKILL.md") {
			subpath = path.Dir(subpath)
			if subpath == "." {
				subpath = ""
			}
		}
	}
	if ref == "" || !ghRefRe.MatchString(ref) || strings.Contains(ref, "..") {
		return ParsedSource{}, fmt.Errorf("%w: invalid git ref %q", ErrValidation, ref)
	}
	return ParsedSource{
		Kind:       "github",
		SourceType: sourceType,
		Owner:      owner,
		Repo:       repo,
		Ref:        ref,
		Subpath:    strings.Trim(subpath, "/"),
		Original:   orig,
	}, nil
}

func splitCleanPath(raw string) []string {
	parts := strings.Split(strings.Trim(raw, "/"), "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." {
			continue
		}
		out = append(out, p)
	}
	return out
}

// InspectSource fetches a public GitHub repository (or .well-known/skills host)
// and discovers all valid SKILL.md bundles inside it.
func (s *Service) InspectSource(ctx context.Context, rawSource string) (InspectResult, error) {
	ps, err := ParseSource(rawSource)
	if err != nil {
		return InspectResult{}, err
	}
	if ps.Kind == "wellknown" {
		return s.inspectWellKnown(ctx, ps)
	}
	return s.inspectGitHub(ctx, ps)
}

func (s *Service) inspectGitHub(ctx context.Context, ps ParsedSource) (InspectResult, error) {
	archiveURL := fmt.Sprintf("%s/%s/%s/archive/%s.tar.gz", s.githubBaseURL(), url.PathEscape(ps.Owner), url.PathEscape(ps.Repo), escapeRefPath(ps.Ref))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, archiveURL, nil)
	if err != nil {
		return InspectResult{}, err
	}
	req.Header.Set("User-Agent", "agenthold")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return InspectResult{}, fmt.Errorf("%w: download GitHub archive for %s/%s: %w", ErrUpstream, ps.Owner, ps.Repo, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return InspectResult{}, fmt.Errorf("%w: GitHub repository %s/%s (ref %s) not found or is private", ErrUpstream, ps.Owner, ps.Repo, ps.Ref)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return InspectResult{}, fmt.Errorf("%w: GitHub returned HTTP %d for %s/%s", ErrUpstream, resp.StatusCode, ps.Owner, ps.Repo)
	}

	commit := ""
	if resp.Request != nil && resp.Request.URL != nil {
		base := path.Base(resp.Request.URL.Path)
		if hexSHARe.MatchString(base) {
			commit = base
		}
	}

	gz, err := gzip.NewReader(io.LimitReader(resp.Body, MaxTarballBytes))
	if err != nil {
		return InspectResult{}, fmt.Errorf("%w: decode GitHub tarball: %w", ErrUpstream, err)
	}
	defer gz.Close()

	type rawFile struct {
		content    string
		executable bool
	}
	// Collect files grouped by relative repo path.
	allFiles := map[string]rawFile{}
	var skillMDPaths []string
	var totalUnpacked int64
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return InspectResult{}, fmt.Errorf("%w: read GitHub tarball: %w", ErrUpstream, err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(path.Clean(hdr.Name), "./")
		slash := strings.IndexByte(name, '/')
		if slash <= 0 || slash+1 >= len(name) {
			continue
		}
		rootDir := name[:slash]
		if commit == "" {
			if dash := strings.LastIndexByte(rootDir, '-'); dash >= 0 && hexSHARe.MatchString(rootDir[dash+1:]) {
				commit = rootDir[dash+1:]
			}
		}
		rel := name[slash+1:]
		if rel == "" || strings.HasPrefix(rel, "..") || strings.Contains(rel, "\x00") {
			continue
		}
		if ps.Subpath != "" && rel != ps.Subpath && !strings.HasPrefix(rel, ps.Subpath+"/") {
			continue
		}
		if hdr.Size < 0 || hdr.Size > MaxFileBytes {
			continue
		}
		totalUnpacked += hdr.Size
		if totalUnpacked > MaxUnpackedBytes {
			return InspectResult{}, fmt.Errorf("%w: repository archive exceeds scan size limit", ErrUpstream)
		}
		data, err := io.ReadAll(io.LimitReader(tr, MaxFileBytes+1))
		if err != nil {
			return InspectResult{}, fmt.Errorf("%w: read tarball entry %s: %w", ErrUpstream, rel, err)
		}
		if len(data) > MaxFileBytes || !utf8.Valid(data) {
			continue
		}
		if path.Base(rel) == "SKILL.md" {
			skillMDPaths = append(skillMDPaths, rel)
		}
		allFiles[rel] = rawFile{
			content:    string(data),
			executable: hdr.Mode&0o111 != 0,
		}
	}

	// Filter out internal automation/hidden directories unless explicitly targeted by subpath.
	var keptSkillDirs []string
	skillMDByDir := map[string]string{}
	for _, p := range skillMDPaths {
		dir := path.Dir(p)
		if dir == "." {
			dir = ""
		}
		if ps.Subpath == "" && isIgnoredRepoDir(dir) {
			continue
		}
		keptSkillDirs = append(keptSkillDirs, dir)
		skillMDByDir[dir] = p
	}
	slices.Sort(keptSkillDirs)

	// Build RemoteSkill entries, avoiding nesting one skill inside another's companion files.
	skillDirSet := make(map[string]bool, len(keptSkillDirs))
	for _, d := range keptSkillDirs {
		skillDirSet[d] = true
	}

	repoName := ps.Owner + "/" + ps.Repo
	resolvedRef := commit
	if resolvedRef == "" {
		resolvedRef = ps.Ref
	}
	repoWebURL := fmt.Sprintf("https://github.com/%s/%s", ps.Owner, ps.Repo)

	discovered := make([]RemoteSkill, 0, len(keptSkillDirs))
	for _, dir := range keptSkillDirs {
		mdPath := skillMDByDir[dir]
		mdContent := allFiles[mdPath].content
		fmName, fmDesc, _ := ParseFrontmatter(mdContent)

		baseName := ps.Repo
		if dir != "" {
			baseName = path.Base(dir)
		}
		skillID := strings.TrimSpace(fmName)
		if skillID == "" {
			skillID = baseName
		}
		slug := NormalizeSlug(skillID)
		if slug == "" {
			slug = NormalizeSlug(baseName)
		}
		if slug == "" {
			continue
		}
		displayName := strings.TrimSpace(fmName)
		if displayName == "" {
			displayName = baseName
		}

		// Collect companion files inside dir (excluding nested skill directories and repo-level root files when dir == "").
		var companions []SkillFile
		prefix := ""
		if dir != "" {
			prefix = dir + "/"
		}
		totalBytes := len(mdContent)
		var relPaths []string
		for fp := range allFiles {
			if fp == mdPath {
				continue
			}
			if prefix != "" {
				if !strings.HasPrefix(fp, prefix) {
					continue
				}
			} else if isIgnoredRootCompanion(fp) {
				continue
			}
			subRel := strings.TrimPrefix(fp, prefix)
			if belongsToNestedSkill(dir, fp, skillDirSet) {
				continue
			}
			relPaths = append(relPaths, subRel)
		}
		slices.Sort(relPaths)
		for _, subRel := range relPaths {
			if len(companions) >= MaxFilesPerSkill {
				break
			}
			fullRel := subRel
			if prefix != "" {
				fullRel = prefix + subRel
			}
			rf := allFiles[fullRel]
			if totalBytes+len(rf.content) > MaxTotalSkillBytes {
				continue
			}
			clean, err := ValidateSkillFilePath(subRel)
			if err != nil {
				continue
			}
			totalBytes += len(rf.content)
			companions = append(companions, SkillFile{
				Path:       clean,
				Content:    rf.content,
				Executable: rf.executable,
			})
		}

		srcURL := repoWebURL
		if dir != "" {
			branch := ps.Ref
			if branch == "" || branch == "HEAD" {
				branch = resolvedRef
			}
			if branch == "" || branch == "HEAD" {
				branch = "main"
			}
			srcURL = fmt.Sprintf("%s/tree/%s/%s", repoWebURL, branch, dir)
		}

		discovered = append(discovered, RemoteSkill{
			Slug:        slug,
			SkillID:     skillID,
			Name:        displayName,
			Description: fmDesc,
			Path:        dir,
			Content:     mdContent,
			Files:       companions,
			SourceType:  ps.SourceType,
			SourceRepo:  repoName,
			SourceRef:   resolvedRef,
			SourceURL:   srcURL,
		})
	}

	// If a specific skills.sh skillId was embedded in the URL, filter to it when found.
	if ps.SkillID != "" {
		if matched, ok := matchRemoteSkill(discovered, ps.SkillID, ""); ok {
			discovered = []RemoteSkill{matched}
		}
	}

	return InspectResult{
		Source:     ps.Original,
		SourceType: ps.SourceType,
		Repo:       repoName,
		Ref:        ps.Ref,
		Commit:     commit,
		SourceURL:  repoWebURL,
		Skills:     discovered,
	}, nil
}

func (s *Service) inspectWellKnown(ctx context.Context, ps ParsedSource) (InspectResult, error) {
	base := "https://" + ps.Host
	indexURL := base + "/.well-known/skills/index.json"
	raw, err := s.fetchJSON(ctx, indexURL)
	if err != nil {
		return InspectResult{}, err
	}
	var idx struct {
		Skills []struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Files       []string `json:"files"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(raw, &idx); err != nil {
		return InspectResult{}, fmt.Errorf("%w: decode %s: %w", ErrUpstream, indexURL, err)
	}
	out := make([]RemoteSkill, 0, len(idx.Skills))
	for _, entry := range idx.Skills {
		if ps.SkillID != "" && !strings.EqualFold(entry.Name, ps.SkillID) && NormalizeSlug(entry.Name) != NormalizeSlug(ps.SkillID) {
			continue
		}
		slug := NormalizeSlug(entry.Name)
		if slug == "" {
			continue
		}
		skillURL := fmt.Sprintf("%s/.well-known/skills/%s/SKILL.md", base, url.PathEscape(entry.Name))
		mdBytes, err := s.fetchText(ctx, skillURL, MaxContentBytes)
		if err != nil {
			// Skip broken entries when listing many; fail if targeting one specifically.
			if ps.SkillID != "" {
				return InspectResult{}, err
			}
			continue
		}
		md := string(mdBytes)
		fmName, fmDesc, _ := ParseFrontmatter(md)
		name := fmName
		if name == "" {
			name = entry.Name
		}
		desc := fmDesc
		if desc == "" {
			desc = entry.Description
		}
		var files []SkillFile
		total := len(md)
		for _, f := range entry.Files {
			if strings.EqualFold(f, "SKILL.md") || len(files) >= MaxFilesPerSkill {
				continue
			}
			clean, err := ValidateSkillFilePath(f)
			if err != nil {
				continue
			}
			// Only fetch companion files when targeting a specific skill to keep inspect fast.
			if ps.SkillID == "" && len(idx.Skills) > 5 {
				continue
			}
			fURL := fmt.Sprintf("%s/.well-known/skills/%s/%s", base, url.PathEscape(entry.Name), escapeRefPath(clean))
			fb, err := s.fetchText(ctx, fURL, MaxFileBytes)
			if err != nil || !utf8.Valid(fb) || total+len(fb) > MaxTotalSkillBytes {
				continue
			}
			total += len(fb)
			files = append(files, SkillFile{Path: clean, Content: string(fb)})
		}
		out = append(out, RemoteSkill{
			Slug:        slug,
			SkillID:     entry.Name,
			Name:        name,
			Description: desc,
			Path:        entry.Name,
			Content:     md,
			Files:       files,
			SourceType:  SourceSkillsSH,
			SourceRepo:  ps.Host,
			SourceURL:   base + "/.well-known/skills/" + entry.Name,
		})
	}
	return InspectResult{
		Source:     ps.Original,
		SourceType: SourceSkillsSH,
		Repo:       ps.Host,
		SourceURL:  base,
		Skills:     out,
	}, nil
}

func (s *Service) fetchText(ctx context.Context, rawURL string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agenthold")
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: fetch %s: %w", ErrUpstream, rawURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: %s returned HTTP %d", ErrUpstream, rawURL, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrUpstream, rawURL, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s exceeds size limit", ErrUpstream, rawURL)
	}
	return data, nil
}

// FetchRemoteSkill inspects rawSource and selects one matching skill.
func (s *Service) FetchRemoteSkill(ctx context.Context, rawSource, skillID, skillPath string) (RemoteSkill, error) {
	ps, err := ParseSource(rawSource)
	if err != nil {
		return RemoteSkill{}, err
	}
	wantID := strings.TrimSpace(skillID)
	if wantID == "" {
		wantID = ps.SkillID
	}
	wantPath := strings.Trim(strings.TrimSpace(skillPath), "/")
	if wantPath == "" {
		wantPath = ps.Subpath
	}
	// For well-known sources, pass wantID down so companion files are fetched.
	if ps.Kind == "wellknown" && wantID != "" {
		ps.SkillID = wantID
	}
	var res InspectResult
	if ps.Kind == "wellknown" {
		res, err = s.inspectWellKnown(ctx, ps)
	} else {
		res, err = s.inspectGitHub(ctx, ps)
	}
	if err != nil {
		return RemoteSkill{}, err
	}
	if len(res.Skills) == 0 {
		return RemoteSkill{}, fmt.Errorf("%w: no SKILL.md found in %s", ErrNotFound, rawSource)
	}
	if wantID == "" && wantPath == "" {
		if len(res.Skills) == 1 {
			return res.Skills[0], nil
		}
		names := make([]string, 0, len(res.Skills))
		for _, sk := range res.Skills {
			names = append(names, sk.SkillID)
		}
		return RemoteSkill{}, fmt.Errorf("%w: multiple skills found in %s (%s); specify skillId or path", ErrValidation, rawSource, strings.Join(names, ", "))
	}
	if matched, ok := matchRemoteSkill(res.Skills, wantID, wantPath); ok {
		return matched, nil
	}
	return RemoteSkill{}, fmt.Errorf("%w: skill %q not found in %s", ErrNotFound, firstNonEmpty(wantID, wantPath), rawSource)
}

func matchRemoteSkill(list []RemoteSkill, skillID, skillPath string) (RemoteSkill, bool) {
	skillPath = strings.Trim(skillPath, "/")
	if skillPath != "" {
		for _, sk := range list {
			if strings.Trim(sk.Path, "/") == skillPath {
				return sk, true
			}
		}
	}
	if skillID != "" {
		normWant := NormalizeSlug(skillID)
		for _, sk := range list {
			if strings.EqualFold(sk.SkillID, skillID) || strings.EqualFold(sk.Name, skillID) {
				return sk, true
			}
		}
		for _, sk := range list {
			if sk.Path != "" && strings.EqualFold(path.Base(sk.Path), skillID) {
				return sk, true
			}
		}
		for _, sk := range list {
			if sk.Slug == normWant || NormalizeSlug(path.Base(sk.Path)) == normWant {
				return sk, true
			}
		}
	}
	return RemoteSkill{}, false
}

func isIgnoredRepoDir(dir string) bool {
	if dir == "" {
		return false
	}
	parts := strings.Split(dir, "/")
	first := parts[0]
	// Standard agent skill dot-directories are allowed!
	if first == ".agents" || first == ".claude" || first == ".codex" || first == ".opencode" || first == ".cursor" || first == ".gemini" {
		return false
	}
	for _, seg := range parts {
		if seg == "node_modules" || seg == ".git" || seg == ".github" || seg == ".vc" || seg == ".automations" || seg == "vendor" {
			return true
		}
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func isIgnoredRootCompanion(rel string) bool {
	// When SKILL.md lives at repo root, skip standard repo scaffolding like .git/.github/node_modules.
	parts := strings.Split(rel, "/")
	for _, seg := range parts {
		if seg == ".git" || seg == ".github" || seg == "node_modules" || seg == "vendor" {
			return true
		}
	}
	return false
}

func belongsToNestedSkill(parentDir, filePath string, skillDirs map[string]bool) bool {
	d := path.Dir(filePath)
	for d != "." && d != "" && d != parentDir {
		if skillDirs[d] {
			return true
		}
		next := path.Dir(d)
		if next == d {
			break
		}
		d = next
	}
	return false
}

func escapeRefPath(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
