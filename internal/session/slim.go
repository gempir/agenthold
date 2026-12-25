package session

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gempir/agenthold/internal/store/db"
)

const (
	// slimFieldBytes is the size up to which a tool field or image is sent whole.
	slimFieldBytes = 1024
	// slimPreviewBytes is what is kept of each longer string in a trimmed field.
	slimPreviewBytes = 256
)

// slimToolFields are the tool_call fields that only an opened tool card shows.
var slimToolFields = []string{"rawInput", "rawOutput", "content"}

// slimSummaryKeys are the rawInput values a closed tool card shows or copies
// (toolDetail and rawCommand in ToolCard.tsx). They always stay whole.
var slimSummaryKeys = []string{"command", "cmd", "file_path", "path", "pattern", "url", "query"}

// SlimEvents returns events for a thread view that loads long content on
// demand: long strings in tool inputs and outputs are cut to a preview, and
// prompt images lose their data. Event.Truncated names the fields that were
// cut; the whole event stays available by its seq. Events with a shape this
// does not know are returned as they are, and the input is not modified.
func SlimEvents(events []Event) []Event {
	out := slices.Clone(events)
	for i, ev := range out {
		if len(ev.Data) <= slimFieldBytes {
			continue
		}
		switch ev.Type {
		case EventPrompt:
			out[i] = slimPrompt(ev)
		case EventUpdate:
			out[i] = slimTool(ev)
		}
	}
	return out
}

func slimPrompt(ev Event) Event {
	var data map[string]json.RawMessage
	if json.Unmarshal(ev.Data, &data) != nil {
		return ev
	}
	var images []map[string]json.RawMessage
	if json.Unmarshal(data["images"], &images) != nil {
		return ev
	}
	cut := false
	for _, im := range images {
		if len(im["data"]) > slimFieldBytes {
			delete(im, "data")
			cut = true
		}
	}
	if !cut {
		return ev
	}
	return ev.withSlimData(data, map[string]any{"images": images})
}

func slimTool(ev Event) Event {
	if !bytes.Contains(ev.Data, []byte(`"tool_call`)) {
		return ev
	}
	var data map[string]json.RawMessage
	if json.Unmarshal(ev.Data, &data) != nil {
		return ev
	}
	var kind string
	if json.Unmarshal(data["sessionUpdate"], &kind) != nil || (kind != "tool_call" && kind != "tool_call_update") {
		return ev
	}
	if holdsApp(ev.Data, 0) || holdsApp(data["rawOutput"], 0) {
		return ev // an MCP app is shown without opening the card
	}
	cut := map[string]any{}
	for _, field := range slimToolFields {
		raw := data[field]
		if len(raw) <= slimFieldBytes {
			continue
		}
		if field == "rawInput" {
			if v, ok := slimInput(raw); ok {
				cut[field] = v
			}
		} else if v, ok := slimJSON(raw); ok {
			cut[field] = v
		}
	}
	if len(cut) == 0 {
		return ev
	}
	return ev.withSlimData(data, cut)
}

// withSlimData returns ev with the cut fields replaced and named in Truncated.
func (ev Event) withSlimData(data map[string]json.RawMessage, cut map[string]any) Event {
	fields := make([]string, 0, len(cut))
	for field, v := range cut {
		raw, err := json.Marshal(v)
		if err != nil {
			return ev
		}
		data[field] = raw
		fields = append(fields, field)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return ev
	}
	slices.Sort(fields)
	ev.Data, ev.Truncated = raw, fields
	return ev
}

// slimInput cuts a tool's input but keeps what the closed card and the plan need.
func slimInput(raw json.RawMessage) (any, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return slimJSON(raw)
	}
	if steps := bytes.TrimSpace(obj["steps"]); len(steps) > 0 && steps[0] == '[' {
		return nil, false // update_steps: the thread's plan
	}
	cut := false
	for k, v := range obj {
		if len(v) <= slimPreviewBytes || slices.Contains(slimSummaryKeys, k) {
			continue
		}
		s, ok := slimJSON(v)
		if !ok {
			continue
		}
		b, err := json.Marshal(s)
		if err != nil {
			return nil, false
		}
		obj[k] = b
		cut = true
	}
	return obj, cut
}

// slimJSON cuts every long string value in raw, keeping its structure, and
// reports whether there was one.
func slimJSON(raw json.RawMessage) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, false
	}
	cut := false
	v = clipStrings(v, &cut)
	return v, cut
}

func clipStrings(v any, cut *bool) any {
	switch x := v.(type) {
	case string:
		if len(x) <= slimPreviewBytes {
			return x
		}
		*cut = true
		n := slimPreviewBytes
		for !utf8.RuneStart(x[n]) {
			n--
		}
		return x[:n]
	case []any:
		for i := range x {
			x[i] = clipStrings(x[i], cut)
		}
	case map[string]any:
		for k := range x {
			x[k] = clipStrings(x[k], cut)
		}
	}
	return v
}

// holdsApp reports whether raw may carry an MCP app where the web client looks
// for one (extractMcpAppFromObj in session.ts): under _meta.ui, ui_resource or
// uiResource, or as a resource in content, also in JSON kept as a string.
func holdsApp(raw json.RawMessage, depth int) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) != nil || !strings.HasPrefix(strings.TrimSpace(s), "{") {
			return false
		}
		raw = json.RawMessage(s)
	}
	if depth > 8 {
		return true // not worth looking further: leave the event alone
	}
	obj := jsonObject(raw)
	if obj == nil {
		return false
	}
	if meta := jsonObject(obj["_meta"]); jsonObject(meta["ui"]) != nil {
		return true
	}
	if jsonObject(obj["ui_resource"]) != nil || jsonObject(obj["uiResource"]) != nil {
		return true
	}
	var content []json.RawMessage
	if json.Unmarshal(obj["content"], &content) != nil {
		return false
	}
	for _, entry := range content {
		inner := jsonObject(entry)
		if nested := jsonObject(inner["content"]); nested != nil {
			inner = nested
		}
		var typ string
		_ = json.Unmarshal(inner["type"], &typ)
		if typ == "resource" || jsonObject(inner["resource"]) != nil {
			return true
		}
		if text := inner["text"]; len(text) > 0 && text[0] == '"' && holdsApp(text, depth+1) {
			return true
		}
	}
	return false
}

// jsonObject decodes a JSON object; nil for anything else.
func jsonObject(raw json.RawMessage) map[string]json.RawMessage {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	return obj
}

// Event returns one stored event of a session, or ErrEventNotFound.
func (m *Manager) Event(ctx context.Context, sessionID string, seq int64) (Event, error) {
	row, err := m.store.GetSessionEvent(ctx, db.GetSessionEventParams{SessionID: sessionID, Seq: seq})
	if errors.Is(err, sql.ErrNoRows) {
		return Event{}, ErrEventNotFound
	}
	if err != nil {
		return Event{}, err
	}
	return eventFromRow(row), nil
}

// promptImageTypes are the image types a browser may show inline.
var promptImageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// PromptImageBytes returns image i of a prompt event, decoded, and its type.
// Anything that is not one of the supported image types is not found.
func (e Event) PromptImageBytes(i int) ([]byte, string, error) {
	var data struct {
		Images []PromptImage `json:"images"`
	}
	if e.Type != EventPrompt || json.Unmarshal(e.Data, &data) != nil || i < 0 || i >= len(data.Images) {
		return nil, "", ErrEventNotFound
	}
	raw, err := base64.StdEncoding.DecodeString(data.Images[i].Data)
	if err != nil {
		return nil, "", ErrEventNotFound
	}
	typ := http.DetectContentType(raw)
	if !slices.Contains(promptImageTypes, typ) {
		return nil, "", ErrEventNotFound
	}
	return raw, typ, nil
}
