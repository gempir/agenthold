package api

import (
	"testing"

	"github.com/gempir/agenthold/internal/session"
)

func TestFullName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, description, want string }{
		{"Opus", "Opus 5.6 · For complex work and everyday tasks", "Opus 5.6"},
		{"Sonnet", "Sonnet 6", "Sonnet 6"},
		{"Opus", "Opus 5.6, the newest", "Opus 5.6"},
		{"Opus", "Newest Opus", "Opus"},
		{"Opus", "", "Opus"},
		{"Opus", "Opus 1M context", "Opus"},
		{"Default (recommended)", "Use the default model (currently Opus 5.6)", "Default (recommended)"},
		{"Opus 5.5", "Opus 5.6 · For complex work", "Opus 5.5"},
	} {
		if got := fullName(session.ConfigValue{Name: tc.name, Description: tc.description}); got != tc.want {
			t.Errorf("fullName(%q, %q) = %q, want %q", tc.name, tc.description, got, tc.want)
		}
	}
}
