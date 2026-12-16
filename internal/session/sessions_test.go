package session

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gempir/agenthold/internal/store"
	"github.com/gempir/agenthold/internal/store/db"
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

func TestBackfillTruncatedTitles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if err := st.CreateUser(ctx, db.CreateUserParams{
		ID: "u1", Email: "a@example.com", Name: "Alice", CreatedAt: 100, UpdatedAt: 100,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAgent(ctx, db.CreateAgentParams{
		ID: "a1", OwnerID: "u1", Name: "bot", Image: "base", Harness: "fake", Cpus: 1, MemoryMb: 1024,
		IdleMinutes: 15, PermissionPolicy: PolicyAutoApprove, CreatedAt: 100, UpdatedAt: 100,
	}); err != nil {
		t.Fatal(err)
	}

	l := newLog(st)
	addSession := func(id, title string, updatedAt int64, prompts ...string) {
		t.Helper()
		if err := st.CreateAgentSession(ctx, db.CreateAgentSessionParams{
			ID: id, AgentID: "a1", Title: title, CreatedBy: "u1", CreatedAt: updatedAt, UpdatedAt: updatedAt,
		}); err != nil {
			t.Fatal(err)
		}
		for _, p := range prompts {
			if err := l.append(ctx, id, EventPrompt, "u1", map[string]any{"text": p}); err != nil {
				t.Fatal(err)
			}
		}
	}

	rbacPrompt := "we need RBAC.\nwe currently just ship the roles \"admin\" and \"user\" and want custom roles"
	rbacLegacy := string([]rune(strings.Join(strings.Fields(rbacPrompt), " "))[:60]) + "…"
	addSession("s-rbac", rbacLegacy, 1234, rbacPrompt, "follow-up message")

	veryLongPrompt := strings.Repeat("é", MaxTitleRunes+25)
	veryLongLegacy := string([]rune(veryLongPrompt)[:60]) + "…"
	addSession("s-long", veryLongLegacy, 2345, veryLongPrompt)

	// User-renamed 61-rune title ending in "…" that does not match the opening prompt.
	custom61 := strings.Repeat("x", 60) + "…"
	addSession("s-custom61", custom61, 3456, "something completely different that is also longer than sixty characters total")

	// Short user title ending in "…"
	addSession("s-short-ellipsis", "Investigating…", 4567, "Investigating why the build failed on arm64 runners after upgrading Go")

	// Already normal title
	addSession("s-normal", "Fix login", 5678, "Fix login")

	n, err := BackfillTruncatedTitles(ctx, st)
	if err != nil {
		t.Fatalf("BackfillTruncatedTitles: %v", err)
	}
	if n != 2 {
		t.Fatalf("backfilled count = %d, want 2", n)
	}

	check := func(id, wantTitle string, wantUpdated int64) {
		t.Helper()
		s, err := st.GetAgentSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if s.Title != wantTitle {
			t.Fatalf("session %s title = %q, want %q", id, s.Title, wantTitle)
		}
		if s.UpdatedAt != wantUpdated {
			t.Fatalf("session %s updated_at = %d, want %d", id, s.UpdatedAt, wantUpdated)
		}
	}

	check("s-rbac", TitleFrom(rbacPrompt), 1234)
	check("s-long", TitleFrom(veryLongPrompt), 2345)
	check("s-custom61", custom61, 3456)
	check("s-short-ellipsis", "Investigating…", 4567)
	check("s-normal", "Fix login", 5678)

	// Idempotent on second run.
	n2, err := BackfillTruncatedTitles(ctx, st)
	if err != nil {
		t.Fatalf("second BackfillTruncatedTitles: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("second run count = %d, want 0", n2)
	}
}
