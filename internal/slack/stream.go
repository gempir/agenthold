package slack

import (
	"context"
	"strings"
	"time"
)

// Streaming (https://docs.slack.dev/ai/developing-agents/): in a code
// channel a turn is one streamed message (chat.startStream, appendStream,
// stopStream) instead of a message the bot keeps updating. Slack finalizes a
// stream 10 minutes after it started, so a stream is closed at streamMaxAge
// and the turn goes on in ordinary messages. Anything Slack refuses on the
// streaming path also drops the turn back to ordinary messages, which work
// everywhere. The channel's working indicator (agents.sessions.setStatus) is
// on while a turn runs; Slack ends it after an hour, so it is renewed.

const (
	streamMaxAge = 8 * time.Minute
	statusEvery  = 30 * time.Minute
)

// streamState is a turn's stream.
type streamState struct {
	open     bool
	startAt  time.Time
	sent     int               // bytes of turnView.text already streamed
	tools    map[string]string // tool id → status already streamed
	statusAt time.Time
}

func taskStatus(s string) string {
	switch s {
	case "completed":
		return "complete"
	case "failed":
		return "error"
	case "in_progress":
		return "in_progress"
	}
	return "pending"
}

// chunks are what the stream has not shown yet.
func (t *thread) chunks(tv *turnView) []any {
	st := &tv.stream
	if st.tools == nil {
		st.tools = map[string]string{}
	}
	var out []any
	for _, x := range tv.tools {
		if st.tools[x.id] == x.status {
			continue
		}
		st.tools[x.id] = x.status
		out = append(out, map[string]any{"type": "task_update", "id": x.id, "title": truncate(oneLine(x.title), 250), "status": taskStatus(x.status)})
	}
	if st.sent < len(tv.text) {
		out = append(out, map[string]any{"type": "markdown_text", "text": tv.text[st.sent:]})
		st.sent = len(tv.text)
	}
	return out
}

func (t *thread) setProcessing(ctx context.Context, status string) {
	_, err := t.s.callAPI(ctx, "agents.sessions.setStatus", map[string]any{"channel_id": t.key.channel, "status": status})
	if err != nil {
		t.s.lg.Debug("set session status", "err", err)
	}
}

// pushStream shows the turn through its stream. It reports false when the
// turn has to use ordinary messages.
func (t *thread) pushStream(ctx context.Context, tv *turnView) bool {
	st := &tv.stream
	now := time.Now()
	if st.open && now.Sub(st.startAt) >= streamMaxAge && !tv.ended {
		t.closeStream(ctx, tv, nil)
		tv.noStream, tv.text, st.sent, tv.ts = true, "", 0, ""
		tv.dirty = true
		return false
	}
	chunks := t.chunks(tv)
	args := map[string]any{"channel": t.key.channel}
	switch {
	case !st.open && tv.ts == "":
		if len(chunks) == 0 && !tv.ended {
			chunks = []any{map[string]any{"type": "markdown_text", "text": "…"}}
		}
		args["thread_ts"] = t.key.ts
		args["task_display_mode"] = "plan"
		args["recipient_team_id"] = t.key.team
		if t.lastUser != "" {
			args["recipient_user_id"] = t.lastUser
		}
		if len(chunks) > 0 {
			args["chunks"] = chunks
		}
		out, err := t.s.callAPI(ctx, "chat.startStream", args)
		ts, _ := out["ts"].(string)
		if err != nil || ts == "" {
			t.s.lg.Info("slack streaming unavailable, using messages", "err", err)
			tv.noStream, st.sent, st.tools = true, 0, nil
			return false
		}
		tv.ts, st.open, st.startAt = ts, true, now
		chunks = nil
		t.setProcessing(ctx, "processing")
		st.statusAt = now
		if !tv.ended {
			tv.pushed = now
			tv.dirty, tv.fails = false, 0
			return true
		}
	case st.open && !tv.ended:
		if len(chunks) == 0 {
			tv.dirty = false
			return true
		}
		args["ts"], args["chunks"] = tv.ts, chunks
		if _, err := t.s.callAPI(ctx, "chat.appendStream", args); err != nil {
			t.s.lg.Info("slack stream append failed, using messages", "err", err)
			t.dropStream(tv)
			return false
		}
		if now.Sub(st.statusAt) >= statusEvery {
			t.setProcessing(ctx, "processing")
			st.statusAt = now
		}
		tv.pushed, tv.dirty = now, false
		return true
	case !st.open:
		return false
	}
	// The turn ended: close the stream with the footer.
	t.closeStream(ctx, tv, chunks)
	return true
}

// closeStream stops the open stream, showing the chunks and, once the turn
// ended, its footer.
func (t *thread) closeStream(ctx context.Context, tv *turnView, chunks []any) {
	st := &tv.stream
	if !st.open {
		return
	}
	args := map[string]any{"channel": t.key.channel, "ts": tv.ts}
	if chunks == nil {
		chunks = t.chunks(tv)
	}
	if len(chunks) > 0 {
		args["chunks"] = chunks
	}
	if tv.ended && tv.footer != "" {
		args["blocks"] = []any{map[string]any{"type": "context", "elements": []any{map[string]any{"type": "mrkdwn", "text": tv.footer}}}}
	}
	if _, err := t.s.callAPI(ctx, "chat.stopStream", args); err != nil {
		t.s.lg.Info("slack stream stop failed", "err", err)
	}
	st.open = false
	if tv.ended {
		t.setProcessing(ctx, "active")
		tv.pushed, tv.dirty = time.Now(), false
	}
}

// dropStream abandons a broken stream: the turn goes on as ordinary
// messages, from the full text.
func (t *thread) dropStream(tv *turnView) {
	tv.noStream, tv.ts, tv.stream = true, "", streamState{}
	tv.dirty = true
}

func (t *thread) streaming(tv *turnView) bool {
	return t.code && !tv.noStream && !strings.HasPrefix(t.key.channel, "D")
}
