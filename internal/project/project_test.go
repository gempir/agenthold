package project

import (
	"errors"
	"testing"
)

func TestCleanSources(t *testing.T) {
	got, err := CleanSources([]SourceInput{
		{URL: "https://github.com/o/api.git"},
		{URL: "git@github.com:o/web"},
		{Kind: KindFolder, Name: "notes"},
		{Path: "code/tool"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []SourceInput{
		{Name: "api", Kind: KindRepo, URL: "https://github.com/o/api.git"},
		{Name: "web", Kind: KindRepo, URL: "git@github.com:o/web"},
		{Name: "notes", Kind: KindFolder},
		{Name: "tool", Kind: KindFolder, Path: "code/tool"},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("source %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	for _, bad := range [][]SourceInput{
		{{Kind: KindRepo, Name: "x"}},
		{{Name: "x"}, {Name: "X"}},
		{{Name: ".threads"}},
		{{Name: "x", Path: "/abs"}},
		{{Name: "x", Path: "../up"}},
		{{Name: "x", Kind: KindFolder, URL: "https://x"}},
		{{URL: "-oops"}},
		{{Name: "x", DefaultBranch: "a..b"}},
		{{Name: "x", Kind: "svn"}},
	} {
		if _, err := CleanSources(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("CleanSources(%+v) = %v", bad, err)
		}
	}
}
