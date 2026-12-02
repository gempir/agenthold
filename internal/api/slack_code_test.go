package api_test

import (
	"strings"
	"testing"

	"github.com/slack-go/slack/slackevents"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/store/db"
)

func TestSlackCodeChannel(t *testing.T) {
	t.Parallel()
	se := newSlackEnv(t)
	se.fake.mu.Lock()
	se.fake.codeChannels = true
	se.fake.mu.Unlock()
	alice := se.login("alice", "Alice", "a@example.com")
	bob := se.login("bob", "Bob", "b@example.com")
	se.fakeAgent(alice, "")
	se.link(alice, "U1")

	// A mention opens a code channel, bound to the session.
	se.mention("U1", "C1", "100.1", "", "fix the build")
	create := se.fake.waitFor("channel created", func(c slackCall) bool { return c.method == "agents.conversations.create" })
	if create.body["origin_channel_id"] != "C1" || create.body["origin_message_ts"] != "100.1" {
		t.Fatalf("create %v", create.body)
	}
	var cc db.SlackCodeChannel
	var err error
	se.fake.waitFor("header in channel", func(c slackCall) bool {
		return c.method == "chat.postMessage" && strings.HasPrefix(c.params.Get("channel"), "CCODE") && c.params.Get("thread_ts") == ""
	})
	chID := ""
	for _, c := range se.fake.all() {
		if c.method == "chat.postMessage" && strings.HasPrefix(c.params.Get("channel"), "CCODE") {
			chID = c.params.Get("channel")
			break
		}
	}
	cc, err = se.store.GetSlackCodeChannel(t.Context(), db.GetSlackCodeChannelParams{TeamID: "T1", ChannelID: chID})
	if err != nil {
		t.Fatal(err)
	}
	se.fake.waitFor("answer", shows("chat.stopStream", "Done"))
	se.fake.waitFor("streamed text", func(c slackCall) bool {
		return strings.HasPrefix(c.method, "chat.") && strings.HasSuffix(c.method, "Stream") && strings.Contains(c.text(), "echo: fix the build")
	})
	se.waitIdle(cc.SessionID)

	// An unlinked member is asked to link; their message is not sent.
	se.reply("U2", chID, "300.1", "", "me too")
	se.fake.waitFor("link prompt", func(c slackCall) bool {
		return c.method == "chat.postEphemeral" && c.params.Get("user") == "U2" && strings.Contains(c.text(), "/slack/link?code=")
	})
	var sess gen.Session
	expect(t, "bob has no access", bob.do("GET", "/sessions/"+cc.SessionID, nil, &sess), 404)

	// Linking matches them and shares the thread.
	se.link(bob, "U2")
	se.fake.waitFor("matched", func(c slackCall) bool {
		return c.method == "chat.postEphemeral" && c.params.Get("user") == "U2" && strings.Contains(c.text(), "matched with")
	})
	expect(t, "bob shared", bob.do("GET", "/sessions/"+cc.SessionID, nil, &sess), 200)

	// Their messages now reach the session.
	se.reply("U2", chID, "300.2", "", "what about tests")
	se.fake.waitFor("bob's answer", func(c slackCall) bool {
		return strings.HasSuffix(c.method, "Stream") && strings.Contains(c.text(), "echo: what about tests")
	})

	// Joining a channel as a linked user shares too.
	carol := se.login("carol", "Carol", "c@example.com")
	se.link(carol, "U3")
	se.event(&slackevents.MemberJoinedChannelEvent{Type: "member_joined_channel", User: "U3", Channel: chID})
	se.fake.waitFor("carol matched", func(c slackCall) bool {
		return c.method == "chat.postEphemeral" && c.params.Get("user") == "U3" && strings.Contains(c.text(), "matched with")
	})
	expect(t, "carol shared", carol.do("GET", "/sessions/"+cc.SessionID, nil, &sess), 200)

	// The App Home only says who you are.
	se.event(&slackevents.AppHomeOpenedEvent{Type: "app_home_opened", User: "U1", Tab: "home"})
	home := se.fake.waitFor("home", func(c slackCall) bool { return c.method == "views.publish" })
	if txt := home.text(); !strings.Contains(txt, "Connected as") || strings.Contains(txt, "Your agents") {
		t.Fatalf("home %s", txt)
	}
}

func TestSlackCodeChannelStreamFallback(t *testing.T) {
	t.Parallel()
	se := newSlackEnv(t)
	se.fake.mu.Lock()
	se.fake.codeChannels = true
	se.fake.mu.Unlock()
	se.fake.failWith(func(c slackCall) string {
		if c.method == "chat.startStream" {
			return "unknown_method"
		}
		return ""
	})
	alice := se.login("alice", "Alice", "a@example.com")
	se.fakeAgent(alice, "")
	se.link(alice, "U1")
	se.mention("U1", "C1", "100.1", "", "hello")
	// Streaming is refused: the answer arrives as an ordinary message.
	se.fake.waitFor("answer", shows("chat.update", "echo: hello", "Done"))
}
