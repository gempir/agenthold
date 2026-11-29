package guide

import (
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/store/db"
)

func TestRender(t *testing.T) {
	got := Render("# {{name}}\n\n{{description}}\n\n\n\ntext {{unknown}}\n\n{{empty}}\n", map[string]string{
		"name": "Shop", "description": "", "empty": "",
	})
	if want := "# Shop\n\ntext {{unknown}}\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestDefaultsRender(t *testing.T) {
	got := Render(DefaultProject, map[string]string{
		"name": "Shop", "layout": "- `api/`: git repository", "workflow": "work", "instructions": "", "description": "", "repo_guides": "@api/AGENTS.md",
	})
	for _, want := range []string{"# Project Shop", Marker, "- `api/`", "@api/AGENTS.md"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "{{") {
		t.Fatalf("unfilled variable:\n%s", got)
	}
	if !strings.Contains(Render(DefaultHome, nil), Marker) {
		t.Fatal("the home guide has no marker")
	}
}

func TestEffectiveAndStored(t *testing.T) {
	if e := Effective(db.User{}); e.Project != DefaultProject || e.Home != DefaultHome {
		t.Fatalf("defaults: %+v", e)
	}
	if e := Effective(db.User{HomeGuide: "mine"}); e.Home != "mine" {
		t.Fatalf("custom: %+v", e)
	}
	if Stored("  \n", DefaultHome) != "" || Stored(DefaultHome+"\n", DefaultHome) != "" {
		t.Fatal("the default or blank should store nothing")
	}
	if Stored("a\r\nb", DefaultHome) != "a\nb" {
		t.Fatal("line endings")
	}
}
