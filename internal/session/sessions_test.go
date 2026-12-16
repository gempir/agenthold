package session

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTitleFrom(t *testing.T) {
	t.Run("keeps prompt longer than 60 runes intact without ellipsis", func(t *testing.T) {
		prompt := `we need RBAC. we currently just ship the roles "admin" and "user" and want custom roles per team`
		if got := TitleFrom(prompt); got != prompt {
			t.Fatalf("TitleFrom() = %q, want %q", got, prompt)
		}
	})

	t.Run("collapses newlines and repeated whitespace", func(t *testing.T) {
		if got := TitleFrom("  first line\n\tsecond   line  "); got != "first line second line" {
			t.Fatalf("TitleFrom() = %q, want %q", got, "first line second line")
		}
	})

	t.Run("caps at MaxTitleRunes without trailing ellipsis", func(t *testing.T) {
		prompt := strings.Repeat("é", MaxTitleRunes+40)
		got := TitleFrom(prompt)
		if n := utf8.RuneCountInString(got); n != MaxTitleRunes {
			t.Fatalf("rune count = %d, want %d", n, MaxTitleRunes)
		}
		if strings.HasSuffix(got, "…") {
			t.Fatalf("TitleFrom() unexpectedly appended ellipsis: %q", got)
		}
	})

	t.Run("falls back for blank text", func(t *testing.T) {
		if got := TitleFrom("   \n\t  "); got != "Session" {
			t.Fatalf("TitleFrom() = %q, want %q", got, "Session")
		}
	})
}
