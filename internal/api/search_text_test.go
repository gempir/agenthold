package api

import (
	"testing"

	"github.com/gempir/agenthold/internal/session"
)

func TestExtractSearchableEventText(t *testing.T) {
	for _, c := range []struct {
		name, typ, data, want string
		tool                  bool
	}{
		{"prompt", session.EventPrompt, `{"text":"fix the login"}`, "fix the login", false},
		{"agent message", session.EventUpdate, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"opened PR #12"}}`, "opened PR #12", false},
		{"tool call with files", session.EventUpdate, `{"sessionUpdate":"tool_call","title":"Edit","locations":[{"path":"web/src/a.ts"}],"rawInput":{"file_path":"web/src/b.ts"}}`, "Edit web/src/a.ts web/src/b.ts", true},
		{"tool call command", session.EventUpdate, `{"sessionUpdate":"tool_call","title":"Bash","rawInput":{"command":"gh pr create"}}`, "Bash gh pr create", true},
		{"tool title holds path", session.EventUpdate, `{"sessionUpdate":"tool_call","title":"Read web/a.ts","locations":[{"path":"web/a.ts"}]}`, "Read web/a.ts", true},
		{"error", session.EventError, `{"message":"boom"}`, "boom", false},
		{"other", "turn_end", `{}`, "", false},
	} {
		got, tool := extractSearchableEventText(c.typ, c.data)
		if got != c.want || tool != c.tool {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", c.name, got, tool, c.want, c.tool)
		}
	}
}
