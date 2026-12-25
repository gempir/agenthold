package session

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func slimOne(t *testing.T, typ, data string) (Event, map[string]any) {
	t.Helper()
	if !json.Valid([]byte(data)) {
		t.Fatalf("test data is not JSON: %.80s", data)
	}
	in := []Event{{Seq: 7, Type: typ, Data: json.RawMessage(data)}}
	out := SlimEvents(in)
	if string(in[0].Data) != data || in[0].Truncated != nil {
		t.Fatal("SlimEvents changed its input")
	}
	if !json.Valid(out[0].Data) || !utf8.Valid(out[0].Data) {
		t.Fatalf("not valid JSON or UTF-8: %.80s", out[0].Data)
	}
	var m map[string]any
	_ = json.Unmarshal(out[0].Data, &m)
	return out[0], m
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestSlimCutsToolFields(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 5000)
	cmd := "cat <<'EOF'\n" + long + "\nEOF"
	ev, d := slimOne(t, EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t1","title":`+quoted(cmd)+
		`,"status":"completed","rawInput":{"command":`+quoted(cmd)+`,"stdin":`+quoted(long)+`,"timeout":12345678901234567890},"rawOutput":`+quoted(long)+
		`,"content":[{"type":"diff","path":"a.go","oldText":null,"newText":`+quoted(long)+`}],"locations":[{"path":"a.go"}],"other":`+quoted(long)+`}`)
	if !slices.Equal(ev.Truncated, []string{"content", "rawInput", "rawOutput"}) {
		t.Fatalf("truncated %v", ev.Truncated)
	}
	in := d["rawInput"].(map[string]any)
	// What a closed card shows and copies stays whole, and so do unknown fields.
	if d["title"] != cmd || in["command"] != cmd || d["other"] != long || d["status"] != "completed" {
		t.Fatal("a field the closed card needs was cut")
	}
	if in["stdin"] != long[:slimPreviewBytes] || d["rawOutput"] != long[:slimPreviewBytes] {
		t.Fatal("long strings were not cut to the preview")
	}
	diff := d["content"].([]any)[0].(map[string]any)
	if diff["type"] != "diff" || diff["path"] != "a.go" || diff["oldText"] != nil || len(diff["newText"].(string)) != slimPreviewBytes {
		t.Fatalf("diff %v", diff)
	}
	if !strings.Contains(string(ev.Data), "12345678901234567890") {
		t.Fatal("a number lost precision")
	}
}

func TestSlimKeepsUTF8Whole(t *testing.T) {
	t.Parallel()
	for pad := range 4 {
		s := strings.Repeat("x", pad) + strings.Repeat("🚀", 1000)
		_, d := slimOne(t, EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","rawOutput":`+quoted(s)+`}`)
		got := d["rawOutput"].(string)
		if !strings.HasPrefix(s, got) || got == "" || strings.ContainsRune(got, utf8.RuneError) {
			t.Fatalf("pad %d: bad cut %q", pad, got)
		}
	}
}

func TestSlimLeavesAlone(t *testing.T) {
	t.Parallel()
	long := quoted(strings.Repeat("a", 5000))
	app := `{"_meta":{"ui":{"html":` + long + `}}}`
	for name, tc := range map[string]struct{ typ, data string }{
		"short output":         {EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","rawOutput":"ok"}`},
		"message":              {EventUpdate, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":` + long + `}}`},
		"message naming tools": {EventUpdate, `{"sessionUpdate":"agent_message_chunk","kind":"tool_call","content":{"type":"text","text":` + long + `}}`},
		"plan steps":           {EventUpdate, `{"sessionUpdate":"tool_call","toolCallId":"t","rawInput":{"steps":[{"title":` + long + `,"status":"done"}]}}`},
		"app at the root":      {EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","rawOutput":` + long + `,"_meta":{"ui":{"html":"<b>"}}}`},
		"app in the output":    {EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","rawOutput":` + app + `}`},
		"app as output string": {EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","rawOutput":` + quoted(" "+app) + `}`},
		"app in content text":  {EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","content":[{"type":"content","content":{"type":"text","text":` + quoted(app) + `}}]}`},
		"app resource":         {EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","rawOutput":{"content":[{"type":"resource","resource":{"uri":"ui://x","text":` + long + `}}]}}`},
		"ui_resource":          {EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","rawOutput":{"ui_resource":{"html":` + long + `}}}`},
		"visual":               {EventVisual, `{"title":"x","html":` + long + `}`},
		"mcp app":              {EventMCPApp, `{"title":"tool_call","html":` + long + `}`},
		"permission":           {EventPermission, `{"requestId":"r","toolCall":{"title":` + long + `},"sessionUpdate":"tool_call"}`},
		"prompt text":          {EventPrompt, `{"text":` + long + `}`},
		"images not a list":    {EventPrompt, `{"text":"x","images":` + long + `}`},
		"images of strings":    {EventPrompt, `{"text":"x","images":[` + long + `]}`},
		"not an object":        {EventUpdate, `["tool_call",` + long + `]`},
		"many short strings":   {EventUpdate, `{"sessionUpdate":"tool_call_update","toolCallId":"t","rawOutput":["` + strings.Repeat(`ab","`, 900) + `"]}`},
	} {
		ev, _ := slimOne(t, tc.typ, tc.data)
		if string(ev.Data) != tc.data || ev.Truncated != nil {
			t.Errorf("%s: was changed (truncated %v)", name, ev.Truncated)
		}
	}
	bad := []Event{{Type: EventUpdate, Data: json.RawMessage(`{"sessionUpdate":"tool_call",` + strings.Repeat("x", 2000))}}
	if got := SlimEvents(bad); !reflect.DeepEqual(got, bad) {
		t.Error("invalid JSON was changed")
	}
}

func TestSlimDropsImageData(t *testing.T) {
	t.Parallel()
	big := quoted(strings.Repeat("A", 4000))
	ev, d := slimOne(t, EventPrompt, `{"text":"look","user":{"name":"A"},"images":[{"mimeType":"image/png","data":"AAAA"},{"mimeType":"image/jpeg","data":`+big+`}]}`)
	if !slices.Equal(ev.Truncated, []string{"images"}) || d["text"] != "look" {
		t.Fatalf("truncated %v, data %v", ev.Truncated, d)
	}
	want := []any{map[string]any{"mimeType": "image/png", "data": "AAAA"}, map[string]any{"mimeType": "image/jpeg"}}
	if !reflect.DeepEqual(d["images"], want) {
		t.Fatalf("images %v", d["images"])
	}
}
