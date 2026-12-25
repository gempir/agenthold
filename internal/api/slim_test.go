package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/store/db"
)

const slimAt = int64(1766650000123)

// slimSession stores a prompt with images and a long tool call.
func (e *env) slimSession(c *client, agentID string) (id string, data []string) {
	e.t.Helper()
	var sess gen.Session
	expect(e.t, "create session", c.do("POST", "/agents/"+agentID+"/sessions", map[string]string{}, &sess), 201)
	b64 := func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{7}, 3000)...)
	html := []byte("<html><script>alert(1)</script>" + strings.Repeat(" ", 3000))
	long := strings.Repeat("line of output\\n", 400)
	data = []string{
		// Key order and spacing that a re-encode would lose.
		`{"text":"look", "images":[{"mimeType":"image/png","data":"` + b64(png) + `"},{"mimeType":"image/png","data":"` + b64(html) + `"}]}`,
		`{"toolCallId":"t1","sessionUpdate":"tool_call","title":"Bash","rawInput":{"command":"ls <a>"}}`,
		`{"toolCallId":"t1","sessionUpdate":"tool_call_update","status":"completed","rawOutput":"` + long + `"}`,
		`{"stopReason":"end_turn"}`,
	}
	for i, typ := range []string{"prompt", "update", "update", "turn_end"} {
		if err := e.store.InsertSessionEvent(e.t.Context(), db.InsertSessionEventParams{SessionID: sess.Id, Seq: int64(i + 1), At: slimAt, Type: typ, Data: data[i]}); err != nil {
			e.t.Fatal(err)
		}
	}
	return sess.Id, data
}

// backlog returns the first backlog frame of a stream opened with query.
func (e *env) backlog(c *client, sessionID, query string) (frame []byte, extensions string) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/api/v1/sessions/" + sessionID + "/stream?" + query
	ws, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: c.http, HTTPHeader: http.Header{"Origin": {e.srv.URL}}, CompressionMode: websocket.CompressionContextTakeover})
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(1 << 22)
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			e.t.Fatal(err)
		}
		if bytes.Contains(b[:min(len(b), 4096)], []byte(`"backlog"`)) || bytes.Contains(b, []byte(`"type":"backlog"`)) {
			return b, res.Header.Get("Sec-WebSocket-Extensions")
		}
	}
}

func (c *client) fetch(path string) (*http.Response, []byte) {
	c.t.Helper()
	res, err := c.http.Get(c.base + "/api/v1" + path)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func TestSlimPagesAreOptIn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	ag := e.fakeAgent(alice, "")
	id, data := e.slimSession(alice, ag.Id)

	// Without slim=1, frames hold exactly the stored bytes, as they always did.
	at := time.UnixMilli(slimAt).UTC().Format(time.RFC3339Nano)
	event := func(i int, typ string) string {
		var b bytes.Buffer
		if err := json.Compact(&b, []byte(data[i])); err != nil {
			t.Fatal(err)
		}
		s := strings.NewReplacer("<", `\u003c`, ">", `\u003e`).Replace(b.String())
		return fmt.Sprintf(`{"seq":%d,"at":%q,"type":%q,"data":%s}`, i+1, at, typ, s)
	}
	all := []string{event(0, "prompt"), event(1, "update"), event(2, "update"), event(3, "turn_end")}
	want := `{"events":[` + strings.Join(all, ",") + `],"hasMore":false,"lastSeq":4,"oldestSeq":1,"type":"backlog"}`
	got, ext := e.backlog(alice, id, "batch=1&tail=80&after=0")
	if strings.TrimSpace(string(got)) != want {
		t.Errorf("plain tail frame changed:\n%.300s\nwant\n%.300s", got, want)
	}
	if ext != "" {
		t.Errorf("plain stream negotiated %q", ext)
	}
	want = `{"events":[` + strings.Join(all[1:], ",") + `],"lastSeq":4,"type":"backlog"}`
	if got, _ := e.backlog(alice, id, "batch=1&after=1"); strings.TrimSpace(string(got)) != want {
		t.Errorf("plain reconnect frame changed:\n%.300s", got)
	}
	if _, body := alice.fetch("/sessions/" + id + "/history?limit=80"); bytes.Contains(body, []byte("truncated")) || len(body) < 14000 {
		t.Errorf("plain history was slimmed (%d bytes)", len(body))
	}

	check := func(what string, evs []gen.SessionEvent) {
		t.Helper()
		byseq := map[int64]gen.SessionEvent{}
		for _, ev := range evs {
			byseq[ev.Seq] = ev
		}
		if p, ok := byseq[1]; ok && (p.Truncated == nil || !slices.Equal(*p.Truncated, []string{"images"})) {
			t.Errorf("%s: prompt truncated %v", what, p.Truncated)
		}
		if byseq[2].Truncated != nil {
			t.Errorf("%s: a short tool call was cut", what)
		}
		if u := byseq[3]; u.Truncated == nil || !slices.Equal(*u.Truncated, []string{"rawOutput"}) {
			t.Errorf("%s: output truncated %v", what, u.Truncated)
		}
	}
	for _, q := range []string{"batch=1&tail=80&after=0&slim=1", "batch=1&after=1&slim=1"} {
		var f struct{ Events []gen.SessionEvent }
		got, ext := e.backlog(alice, id, q)
		if !strings.Contains(ext, "server_no_context_takeover") {
			t.Errorf("%s: negotiated %q", q, ext)
		}
		if err := json.Unmarshal(got, &f); err != nil || len(f.Events) == 0 || len(got) > 3000 {
			t.Fatalf("%s: %v, %d events, %d bytes", q, err, len(f.Events), len(got))
		}
		check(q, f.Events)
	}
	var page gen.SessionHistoryPage
	expect(t, "older slim page", alice.do("GET", "/sessions/"+id+"/history?limit=80&before=4&slim=true", nil, &page), 200)
	check("history", page.Events)
}

func TestSessionEventAndImage(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	alice := e.login("alice", "Alice", "a@example.com")
	bob := e.login("bob", "Bob", "b@example.com")
	ag := e.fakeAgent(alice, "")
	id, data := e.slimSession(alice, ag.Id)
	var other gen.Session
	expect(t, "create session", alice.do("POST", "/agents/"+ag.Id+"/sessions", map[string]string{}, &other), 201)

	event, image := "/sessions/"+id+"/events/3", "/sessions/"+id+"/events/1/images/0"
	var ev gen.SessionEvent
	expect(t, "event", alice.do("GET", event, nil, &ev), 200)
	var want map[string]any
	_ = json.Unmarshal([]byte(data[2]), &want)
	if ev.Seq != 3 || ev.Truncated != nil || ev.Data["rawOutput"] != want["rawOutput"] {
		t.Fatalf("not the whole event: %.200v", ev)
	}

	res, body := alice.fetch(image + "?at=" + itoa(slimAt))
	h := res.Header
	if res.StatusCode != http.StatusOK || h.Get("Content-Type") != "image/png" || len(body) != 3008 {
		t.Fatalf("image: %d %s, %d bytes", res.StatusCode, h.Get("Content-Type"), len(body))
	}
	if cc := h.Get("Cache-Control"); !strings.HasPrefix(cc, "private,") || !strings.Contains(h.Get("Vary"), "Cookie") || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("image headers %v", h)
	}
	if res, _ := alice.fetch(image); res.Header.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("image without at: %q", res.Header.Get("Cache-Control"))
	}

	for what, path := range map[string]string{
		"html stored as an image": "/sessions/" + id + "/events/1/images/1",
		"image index":             "/sessions/" + id + "/events/1/images/2",
		"image of a tool event":   "/sessions/" + id + "/events/3/images/0",
		"image of another time":   image + "?at=" + itoa(slimAt+1),
		"missing seq":             "/sessions/" + id + "/events/99",
		// The seq exists, but in the first session.
		"event through another session": "/sessions/" + other.Id + "/events/3",
		"image through another session": "/sessions/" + other.Id + "/events/1/images/0",
	} {
		expect(t, what, alice.do("GET", path, nil, nil), 404)
	}

	// Same access as the history: outsiders and signed-out callers are refused,
	// a viewer of the session may read, and loses it when unshared.
	for _, path := range []string{event, image, image + "?at=" + itoa(slimAt), "/sessions/" + id + "/history"} {
		expect(t, "outsider "+path, bob.do("GET", path, nil, nil), 404)
		expect(t, "signed out "+path, e.anon().do("GET", path, nil, nil), 401)
	}
	bobID := bob.me().Id
	expect(t, "share", alice.do("POST", "/sessions/"+id+"/shares", map[string]string{"email": "b@example.com", "role": "viewer"}, nil), 200)
	expect(t, "viewer event", bob.do("GET", event, nil, nil), 200)
	expect(t, "viewer image", bob.do("GET", image, nil, nil), 200)
	expect(t, "unshare", alice.do("DELETE", "/sessions/"+id+"/shares/"+bobID, nil, nil), 204)
	expect(t, "former viewer event", bob.do("GET", event, nil, nil), 404)
	expect(t, "former viewer image", bob.do("GET", image, nil, nil), 404)
}
