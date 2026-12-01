package session

import (
	"context"
	"encoding/json"
	"regexp"
)

// publishCommands logs the slash commands a harness advertises for a session
// as an ACP available_commands_update, tagged with the harness, so the UI can
// offer them (and pass them through natively, like /compact). A list is
// logged only when it differs from the last one logged for the session.
func (m *Manager) publishCommands(sessionID, harnessID string, cmds []SlashCommand) {
	type input struct {
		Hint string `json:"hint"`
	}
	type command struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Input       *input `json:"input,omitempty"`
	}
	list := make([]command, 0, len(cmds))
	for _, c := range cmds {
		cmd := command{Name: c.Name, Description: c.Description}
		if c.InputHint != "" {
			cmd.Input = &input{Hint: c.InputHint}
		}
		list = append(list, cmd)
	}
	raw, err := json.Marshal(map[string]any{
		"sessionUpdate":     "available_commands_update",
		"availableCommands": list,
		"harness":           harnessID,
	})
	if err != nil {
		return
	}
	if prev, ok := m.commandsLogged.Swap(sessionID, string(raw)); ok && prev.(string) == string(raw) {
		return
	}
	_ = m.log.append(context.WithoutCancel(m.ctx), sessionID, EventUpdate, "", json.RawMessage(raw))
}

// compactCommandPattern matches a /compact command and its optional focus.
var compactCommandPattern = regexp.MustCompile(`^\s*/compact(?:\s+([\s\S]*))?$`)

// parseCompact reports whether text is a /compact command, and its focus.
func parseCompact(text string) (focus string, ok bool) {
	m := compactCommandPattern.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// compactionUpdate is the normalized update for a context compaction:
// status "in_progress", "completed" or "failed"; trigger "manual" or "auto"
// ("" unknown); token counts before and after (0 unknown).
func compactionUpdate(status, trigger string, preTokens, postTokens int64, errMsg string) map[string]any {
	u := map[string]any{"sessionUpdate": "context_compaction", "status": status}
	if trigger != "" {
		u["trigger"] = trigger
	}
	if preTokens > 0 {
		u["preTokens"] = preTokens
	}
	if postTokens > 0 {
		u["postTokens"] = postTokens
	}
	if errMsg != "" {
		u["error"] = errMsg
	}
	return u
}
