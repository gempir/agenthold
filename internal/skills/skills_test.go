package skills_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gempir/agenthold/internal/skills"
	"github.com/gempir/agenthold/internal/store"
)

func makeTarGz(t *testing.T, root string, files map[string]struct {
	content string
	mode    int64
},
) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for rel, f := range files {
		mode := f.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{
			Name: root + "/" + rel,
			Mode: mode,
			Size: int64(len(f.content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newTestSkillsService(t *testing.T) (*skills.Service, *store.Store) {
	t.Helper()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &skills.Service{
		Store: st,
		HTTP:  &http.Client{Timeout: 5 * time.Second},
	}
	return svc, st
}

func TestParseSource(t *testing.T) {
	cases := []struct {
		in      string
		kind    string
		owner   string
		repo    string
		ref     string
		subpath string
		skillID string
		host    string
		wantErr bool
	}{
		{in: "vercel-labs/agent-skills", kind: "github", owner: "vercel-labs", repo: "agent-skills", ref: "HEAD"},
		{in: "vercel-labs/agent-skills@v1.2.3", kind: "github", owner: "vercel-labs", repo: "agent-skills", ref: "v1.2.3"},
		{in: "https://github.com/vercel-labs/agent-skills", kind: "github", owner: "vercel-labs", repo: "agent-skills", ref: "HEAD"},
		{in: "https://github.com/vercel-labs/agent-skills/tree/main/skills/react-best-practices", kind: "github", owner: "vercel-labs", repo: "agent-skills", ref: "main", subpath: "skills/react-best-practices"},
		{in: "https://github.com/vercel-labs/agent-skills/blob/main/skills/react-best-practices/SKILL.md", kind: "github", owner: "vercel-labs", repo: "agent-skills", ref: "main", subpath: "skills/react-best-practices"},
		{in: "https://skills.sh/vercel-labs/agent-skills/vercel-react-best-practices", kind: "github", owner: "vercel-labs", repo: "agent-skills", ref: "HEAD", skillID: "vercel-react-best-practices"},
		{in: "open.feishu.cn/lark-event", kind: "wellknown", host: "open.feishu.cn", skillID: "lark-event"},
		{in: "", wantErr: true},
		{in: "not-a-repo", wantErr: true},
	}
	for _, tc := range cases {
		got, err := skills.ParseSource(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseSource(%q): expected error, got %+v", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseSource(%q): unexpected error: %v", tc.in, err)
			continue
		}
		if got.Kind != tc.kind || got.Owner != tc.owner || got.Repo != tc.repo || got.Ref != tc.ref || got.Subpath != tc.subpath || got.SkillID != tc.skillID || got.Host != tc.host {
			t.Errorf("ParseSource(%q) = %+v, want kind=%q owner=%q repo=%q ref=%q subpath=%q skillID=%q host=%q",
				tc.in, got, tc.kind, tc.owner, tc.repo, tc.ref, tc.subpath, tc.skillID, tc.host)
		}
	}
}

func TestFrontmatter(t *testing.T) {
	md := "---\nname: react-best-practices\ndescription: >-\n  Optimize React rendering\n  and bundles.\n---\n\n# React\n"
	name, desc, ok := skills.ParseFrontmatter(md)
	if !ok || name != "react-best-practices" || desc != "Optimize React rendering and bundles." {
		t.Fatalf("ParseFrontmatter got ok=%v name=%q desc=%q", ok, name, desc)
	}

	plain := "# My Skill\n\nDo the thing."
	ensured := skills.EnsureFrontmatter("my-skill", "My Skill", "Helps do the thing", plain)
	if !strings.HasPrefix(ensured, "---\nname: my-skill\n") || !strings.Contains(ensured, "# My Skill") {
		t.Fatalf("EnsureFrontmatter unexpected output:\n%s", ensured)
	}
	n2, d2, ok2 := skills.ParseFrontmatter(ensured)
	if !ok2 || n2 != "my-skill" || d2 != "Helps do the thing" {
		t.Fatalf("round-trip frontmatter failed: ok=%v n=%q d=%q", ok2, n2, d2)
	}
}

func TestBrowseAndSearchCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/skills/all-time/0":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total":   2,
				"hasMore": false,
				"page":    0,
				"skills": []map[string]any{
					{"source": "vercel-labs/skills", "skillId": "find-skills", "name": "find-skills", "installs": 4700000, "isOfficial": true},
					{"source": "vercel-labs/agent-skills", "skillId": "vercel-react-best-practices", "name": "vercel-react-best-practices", "installs": 960000},
				},
			})
		case "/api/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"query": r.URL.Query().Get("q"),
				"count": 1,
				"skills": []map[string]any{
					{"id": "vercel-labs/agent-skills/vercel-react-best-practices", "source": "vercel-labs/agent-skills", "skillId": "vercel-react-best-practices", "name": "vercel-react-best-practices", "installs": 960000},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc, _ := newTestSkillsService(t)
	svc.CatalogBaseURL = srv.URL

	page, err := svc.BrowseCatalog(context.Background(), "", "all-time", 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Skills) != 2 || page.Skills[0].SkillID != "find-skills" || !page.Skills[0].IsOfficial {
		t.Fatalf("unexpected catalog page: %+v", page)
	}

	search, err := svc.BrowseCatalog(context.Background(), "react", "", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if search.Tab != "search" || len(search.Skills) != 1 || search.Skills[0].SkillID != "vercel-react-best-practices" {
		t.Fatalf("unexpected search page: %+v", search)
	}
}

func TestInspectInstallAndRefreshFromGitHub(t *testing.T) {
	version := 1
	sha1 := "1111111111111111111111111111111111111111"
	sha2 := "2222222222222222222222222222222222222222"

	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/acme/agent-skills/archive/HEAD.tar.gz" {
			http.NotFound(w, r)
			return
		}
		sha := sha1
		body := "---\nname: acme-react\ndescription: React guidelines v1\n---\n\n# React v1\n"
		if version == 2 {
			sha = sha2
			body = "---\nname: acme-react\ndescription: React guidelines v2\n---\n\n# React v2\n"
		}
		tarball := makeTarGz(t, "agent-skills-"+sha, map[string]struct {
			content string
			mode    int64
		}{
			"skills/react/SKILL.md":            {content: body},
			"skills/react/references/hooks.md": {content: "# Hooks\n"},
			"skills/react/scripts/check.sh":    {content: "#!/bin/sh\necho ok\n", mode: 0o755},
			".automations/triage/SKILL.md":     {content: "---\nname: internal\n---\n"},
			"skills/go-testing/SKILL.md":       {content: "---\nname: go-testing\ndescription: Go test patterns\n---\n# Go\n"},
		})
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(tarball)
	}))
	defer gh.Close()

	svc, _ := newTestSkillsService(t)
	svc.GitHubBaseURL = gh.URL

	res, err := svc.InspectSource(context.Background(), "acme/agent-skills")
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit != sha1 {
		t.Fatalf("expected commit %s, got %q", sha1, res.Commit)
	}
	if len(res.Skills) != 2 {
		t.Fatalf("expected 2 skills (ignoring .automations), got %d: %+v", len(res.Skills), res.Skills)
	}

	// Installing without specifying skillId fails on multi-skill repo.
	if _, _, err := svc.InstallFromSource(context.Background(), "usr_admin", skills.InstallInput{Source: "acme/agent-skills"}); !errors.Is(err, skills.ErrValidation) {
		t.Fatalf("expected validation error for ambiguous multi-skill repo, got %v", err)
	}

	// Install by frontmatter name (skillId) even though directory is "skills/react".
	installed, created, err := svc.InstallFromSource(context.Background(), "usr_admin", skills.InstallInput{
		Source:  "acme/agent-skills",
		SkillID: "acme-react",
	})
	if err != nil || !created {
		t.Fatalf("install failed: created=%v err=%v", created, err)
	}
	if installed.Slug != "acme-react" || installed.SourceRef != sha1 || len(installed.Files) != 2 {
		t.Fatalf("unexpected installed skill: %+v", installed)
	}
	foundExec := false
	for _, f := range installed.Files {
		if f.Path == "scripts/check.sh" && f.Executable {
			foundExec = true
		}
	}
	if !foundExec {
		t.Fatalf("expected executable scripts/check.sh in files: %+v", installed.Files)
	}

	// Duplicate install without overwrite returns ErrSlugTaken.
	if _, _, err := svc.InstallFromSource(context.Background(), "usr_admin", skills.InstallInput{
		Source:  "acme/agent-skills",
		SkillID: "acme-react",
	}); !errors.Is(err, skills.ErrSlugTaken) {
		t.Fatalf("expected ErrSlugTaken, got %v", err)
	}

	// Refresh picks up v2 and new commit SHA.
	version = 2
	refreshed, err := svc.Refresh(context.Background(), "usr_admin", installed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.SourceRef != sha2 || !strings.Contains(refreshed.Content, "React v2") {
		t.Fatalf("unexpected refreshed skill: %+v", refreshed)
	}
}
