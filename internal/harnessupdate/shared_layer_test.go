package harnessupdate

import (
	"strings"
	"testing"

	"github.com/gempir/agenthold/internal/harness"
	_ "github.com/gempir/agenthold/internal/harness/claude"
	"github.com/gempir/agenthold/internal/store"
)

func TestBuildSharedLayerScript(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &Service{
		Store: st,
		Pins: map[string]string{
			"claude-code": "2.1.355",
			"codex":       "0.171.0",
			"opencode":    "1.19.5",
			"antigravity": "1.5.21",
		},
	}

	// Nothing newer than pinned versions -> empty script.
	script, err := s.BuildSharedLayerScript(ctx)
	if err != nil {
		t.Fatalf("BuildSharedLayerScript: %v", err)
	}
	if script != "" {
		t.Fatalf("expected empty script when at image pins, got:\n%s", script)
	}

	// Select a newer version of claude-code.
	r, err := s.row(ctx, "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	r.Version = "2.1.400"
	r.LatestVersion = "2.1.400"
	if err := s.save(ctx, r); err != nil {
		t.Fatal(err)
	}
	script, err = s.BuildSharedLayerScript(ctx)
	if err != nil {
		t.Fatalf("BuildSharedLayerScript: %v", err)
	}
	if !strings.Contains(script, SharedDir) || !strings.Contains(script, "@anthropic-ai/claude-code@2.1.400") {
		t.Fatalf("unexpected shared layer script:\n%s", script)
	}
	ad, _ := harness.Get("claude-code")
	if !strings.Contains(script, sharedHarnessDir(ad)) {
		t.Fatalf("script missing shared harness dir %q:\n%s", sharedHarnessDir(ad), script)
	}
}
