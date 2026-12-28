package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/gempir/agenthold/internal/api/gen"
)

func TestPresenceReviewCommentsAndHandoff(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	ag := tm.agent.Id
	var sess gen.Session
	expect(t, "create session", tm.alice.do("POST", "/agents/"+ag+"/sessions", map[string]string{"title": "Collab review"}, &sess), 201)
	tm.join("bob")
	tm.join("carol")

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(tm.e.srv.URL, "http") + "/api/v1/sessions/" + sess.Id + "/stream?after=0"
	aliceWS, r1, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: tm.alice.http, HTTPHeader: http.Header{"Origin": {tm.e.srv.URL}}})
	if r1 != nil && r1.Body != nil {
		r1.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = aliceWS.CloseNow() }()
	var initAlice map[string]any
	if err := wsjson.Read(ctx, aliceWS, &initAlice); err != nil {
		t.Fatalf("initial alice stream frame: %v", err)
	}

	bobWS, r2, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: tm.bob.http, HTTPHeader: http.Header{"Origin": {tm.e.srv.URL}}})
	if r2 != nil && r2.Body != nil {
		r2.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bobWS.CloseNow() }()
	var initBob map[string]any
	if err := wsjson.Read(ctx, bobWS, &initBob); err != nil {
		t.Fatalf("initial bob stream frame: %v", err)
	}

	// Bob sends typing presence_update; Alice receives it in a presence frame.
	if err := wsjson.Write(ctx, bobWS, map[string]string{"type": "presence_update", "activity": "typing"}); err != nil {
		t.Fatal(err)
	}
	waitForFrame := func(match func(map[string]any) bool) map[string]any {
		t.Helper()
		for {
			var f map[string]any
			if err := wsjson.Read(ctx, aliceWS, &f); err != nil {
				t.Fatalf("ws read: %v", err)
			}
			if match(f) {
				return f
			}
		}
	}
	waitForFrame(func(f map[string]any) bool {
		if f["type"] != "presence" {
			return false
		}
		vs, _ := f["viewers"].([]any)
		for _, raw := range vs {
			v, _ := raw.(map[string]any)
			if v["id"] == tm.ids["bob"] && v["activity"] == "typing" {
				return true
			}
		}
		return false
	})

	// Bob posts a collaborative diff review comment; Alice sees review_comments_updated live.
	var comment gen.SessionReviewComment
	expect(t, "member creates review comment", tm.bob.do("POST", "/sessions/"+sess.Id+"/review-comments", map[string]any{
		"filePath": "internal/auth.go", "startLine": 12, "endLine": 15, "side": "new", "body": "Handle nil token",
	}, &comment), 201)
	if comment.UserName != "Bob" || comment.StartLine != 12 || comment.EndLine != 15 {
		t.Fatalf("unexpected comment: %+v", comment)
	}
	waitForFrame(func(f map[string]any) bool {
		if f["type"] != "review_comments_updated" {
			return false
		}
		cs, _ := f["comments"].([]any)
		return len(cs) == 1
	})

	// Carol resolves Bob's review comment.
	var resolved gen.SessionReviewComment
	expect(t, "carol resolves comment", tm.carol.do("POST", "/sessions/"+sess.Id+"/review-comments/"+comment.Id+"/resolve", nil, &resolved), 200)
	if resolved.ResolvedAt == nil {
		t.Fatal("expected resolvedAt to be set")
	}

	// Explicit handoff endpoint + @teammate mention in prompt.
	var handoff gen.SessionHandoffResult
	expect(t, "explicit handoff", tm.alice.do("POST", "/sessions/"+sess.Id+"/handoff", map[string]string{
		"target": tm.emails["carol"], "note": "Please take over deployment",
	}, &handoff), 200)
	if handoff.To.Id != tm.ids["carol"] || !strings.Contains(handoff.Message, "@Carol") {
		t.Fatalf("unexpected handoff: %+v", handoff)
	}

	expect(t, "mention handoff in prompt", tm.carol.do("POST", "/sessions/"+sess.Id+"/prompt", map[string]string{
		"text": "Fixed the lint issue, @Alice ready for final check",
	}, nil), 202)
	tm.e.sessions.Wait()

	var events []gen.SessionEvent
	expect(t, "events include handoffs", tm.alice.do("GET", "/sessions/"+sess.Id+"/events", nil, &events), 200)
	handoffCount := 0
	for _, ev := range events {
		if ev.Type == gen.SessionEventTypeNotice && ev.Data["kind"] == "handoff" {
			handoffCount++
		}
	}
	if handoffCount < 2 {
		t.Fatalf("expected at least 2 handoff notice events, got %d (%+v)", handoffCount, events)
	}
}

// TestHandoffOnlyWithinTheTeam: a personal agent has no teammates to hand off
// to, and a team agent only its own team's.
func TestHandoffOnlyWithinTheTeam(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	var sess gen.Session
	expect(t, "create session", tm.alice.do("POST", "/agents/"+tm.agent.Id+"/sessions", map[string]string{}, &sess), 201)
	handoff := func(who string) int {
		return tm.alice.do("POST", "/sessions/"+sess.Id+"/handoff", map[string]string{"target": tm.emails[who]}, nil)
	}
	expect(t, "personal agent", handoff("bob"), 404)
	tm.join("bob")
	expect(t, "team member", handoff("bob"), 200)
	expect(t, "not in the team", handoff("carol"), 404)
}
