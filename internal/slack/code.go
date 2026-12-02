package slack

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	slackgo "github.com/slack-go/slack"

	"github.com/gempir/agenthold/internal/api/gen"
	"github.com/gempir/agenthold/internal/authz"
	"github.com/gempir/agenthold/internal/store/db"
)

// Slack Code (https://docs.slack.dev/ai/slack-code/): a mention that starts a
// conversation gets a code channel of its own. Every message in the channel
// goes to the bound session; the bot renders the session under its header
// message. People in the channel are matched to agenthold users through the
// link flow, and a matched member is shared the session (as a collaborator),
// so the thread shows up in their agenthold too. Members who have not linked
// are asked to, and their messages wait until they do.

var defaultAPIURL = "https://slack.com/api/"

// callAPI calls a Web API method slack-go has no wrapper for, as the bot.
func (s *Service) callAPI(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	inst := s.installation()
	if inst.botToken == "" {
		return nil, errNotConfigured
	}
	base := s.o.APIURL
	if base == "" {
		base = defaultAPIURL
	}
	body, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+inst.botToken)
	res, err := s.o.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("slack %s: status %d", method, res.StatusCode)
	}
	if ok, _ := out["ok"].(bool); !ok {
		e, _ := out["error"].(string)
		return out, errors.New("slack " + method + ": " + e)
	}
	return out, nil
}

var nameRe = regexp.MustCompile(`[^a-z0-9]+`)

// codeChannelName makes a channel name from the first message.
func codeChannelName(text string) string {
	n := strings.Trim(nameRe.ReplaceAllString(strings.ToLower(text), "-"), "-")
	if len(n) > 40 {
		n = strings.Trim(n[:40], "-")
	}
	if n == "" {
		return "agenthold"
	}
	return "agenthold-" + n
}

// codeUnavailableFor is how long a refusal (the feature or a scope is off)
// stops the bot from trying to open code channels.
const codeUnavailableFor = 10 * time.Minute

// openCodeChannel creates a code channel for the conversation a mention
// started and posts the header in it. It reports false when Slack does not
// allow it, and the caller falls back to a thread under the mention.
func (s *Service) openCodeChannel(ctx context.Context, c chatStart, sess gen.Session, blocks []slackgo.Block, text string) (channel, headerTS string, ok bool) {
	s.mu.Lock()
	off := s.now().Before(s.codeOffUntil)
	s.mu.Unlock()
	if off {
		return "", "", false
	}
	name := codeChannelName(c.text)
	var out map[string]any
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		out, err = s.callAPI(ctx, "agents.conversations.create", map[string]any{
			"name": name, "session_id": sess.Id, "origin_channel_id": c.channel, "origin_message_ts": c.msgTS,
		})
		if err == nil || !strings.HasSuffix(err.Error(), "name_taken") {
			break
		}
		name += "-" + randomID()[:4]
	}
	if err != nil {
		switch e := err.Error(); {
		case strings.HasSuffix(e, "missing_scope"), strings.HasSuffix(e, "unknown_method"), strings.HasSuffix(e, "not_allowed_token_type"),
			strings.HasSuffix(e, "feature_not_enabled"), strings.HasSuffix(e, "not_enabled"), strings.HasSuffix(e, "access_denied"):
			s.mu.Lock()
			s.codeOffUntil = s.now().Add(codeUnavailableFor)
			s.mu.Unlock()
		}
		s.lg.Info("slack code channel unavailable, using a thread", "err", err)
		return "", "", false
	}
	if m, _ := out["channel"].(map[string]any); m != nil {
		channel, _ = m["id"].(string)
	}
	if channel == "" {
		channel, _ = out["channel_id"].(string)
	}
	if channel == "" {
		return "", "", false
	}
	ts, err := s.post(ctx, channel, "", text, blocks)
	if err != nil {
		return "", "", false
	}
	_, _ = s.post(ctx, c.channel, c.threadTS, "Started a code channel", []slackgo.Block{
		sectionBlock(":speech_balloon: Continue in <#" + channel + ">. Everyone there who connects their agenthold account takes part in the thread."),
	})
	return channel, ts, true
}

// registerCodeChannel records the code channel of a bound session.
func (s *Service) registerCodeChannel(ctx context.Context, c chatStart, channel, headerTS, sessionID string) {
	if err := s.o.Store.CreateSlackCodeChannel(ctx, db.CreateSlackCodeChannelParams{
		TeamID: c.team, ChannelID: channel, ThreadTs: headerTS, SessionID: sessionID, AgentID: c.agent.Id,
		CreatedBy: c.userID, CreatedAt: s.now().Unix(),
	}); err != nil {
		s.lg.Warn("record code channel", "err", err)
		return
	}
	link := s.chatURL(c.agent.Id, sessionID)
	_, err := s.callAPI(ctx, "agents.conversations.setProperties", map[string]any{
		"channel_id": channel,
		"code_channel": map[string]any{"context_bar_items": []any{
			map[string]any{"key": "agenthold", "label": "agenthold · " + c.agent.Name, "url": link},
		}},
	})
	if err != nil {
		s.lg.Debug("code channel properties", "err", err)
	}
}

// codeChannel returns the code channel record of a channel.
func (s *Service) codeChannel(ctx context.Context, team, channel string) (db.SlackCodeChannel, bool) {
	if strings.HasPrefix(channel, "D") {
		return db.SlackCodeChannel{}, false
	}
	cc, err := s.o.Store.GetSlackCodeChannel(ctx, db.GetSlackCodeChannelParams{TeamID: team, ChannelID: channel})
	if errors.Is(err, sql.ErrNoRows) || err != nil {
		return cc, false
	}
	return cc, true
}

// codeIncoming handles a message in a code channel.
func (s *Service) codeIncoming(ctx context.Context, in incoming, text string, cc db.SlackCodeChannel) {
	r := reply{channel: in.channel, user: in.user}
	_, u, ok, err := s.linkedUser(ctx, in.team, in.user)
	if err != nil {
		s.lg.Warn("slack user lookup", "err", err)
		return
	}
	if !ok {
		if s.linkPromptDue(threadKey{in.team, in.channel, ""}, in.user) {
			s.askToLink(ctx, r, in.team)
		}
		return
	}
	s.shareWith(ctx, cc, u.ID)
	if text == "" {
		return
	}
	s.enqueue(threadKey{in.team, in.channel, cc.ThreadTs}, cc.SessionID, &queued{userID: u.ID, slackUser: in.user, text: text, msgTS: in.ts})
}

// shareWith shares the code channel's session with a matched member.
func (s *Service) shareWith(ctx context.Context, cc db.SlackCodeChannel, userID string) bool {
	if userID == cc.CreatedBy {
		return false
	}
	ag, err := s.o.Store.GetAgent(ctx, cc.AgentID)
	if err != nil || ag.OwnerID == userID {
		return false
	}
	if _, err := s.o.Store.GetSessionShare(ctx, db.GetSessionShareParams{SessionID: cc.SessionID, UserID: userID}); err == nil {
		return false // already has access
	}
	if err := s.o.Store.UpsertSessionShare(ctx, db.UpsertSessionShareParams{
		SessionID: cc.SessionID, UserID: userID, Role: string(authz.SessionCollaborator), CreatedBy: cc.CreatedBy, CreatedAt: s.now().Unix(),
	}); err != nil {
		s.lg.Warn("share code channel session", "err", err)
		return false
	}
	return true
}

// onMemberJoined matches someone who joined a code channel: shared when
// linked, asked to link otherwise.
func (s *Service) onMemberJoined(ctx context.Context, team, channel, slackUser string) {
	if slackUser == "" || slackUser == s.installation().botUserID {
		return
	}
	cc, ok := s.codeChannel(ctx, team, channel)
	if !ok {
		return
	}
	s.matchMember(ctx, team, cc, slackUser)
}

func (s *Service) matchMember(ctx context.Context, team string, cc db.SlackCodeChannel, slackUser string) {
	r := reply{channel: cc.ChannelID, user: slackUser}
	_, u, ok, err := s.linkedUser(ctx, team, slackUser)
	if err != nil {
		return
	}
	if !ok {
		s.linkPromptDue(threadKey{team, cc.ChannelID, ""}, slackUser)
		blocks, err := s.linkBlocks(ctx, team, slackUser)
		if err != nil {
			return
		}
		intro := sectionBlock(":wave: This channel works with an agenthold agent. Connect your agenthold account to take part: your messages here reach the agent as you, and the thread is shared with you in agenthold.")
		s.send(ctx, r, "Connect your agenthold account", append([]slackgo.Block{intro}, blocks[1:]...))
		return
	}
	if s.shareWith(ctx, cc, u.ID) {
		s.say(ctx, r, ":link: You are matched with *"+escape(u.Name)+"* in agenthold, and this thread is shared with you: <"+s.chatURL(cc.AgentID, cc.SessionID)+"|open it>.")
	}
}

// syncLinked shares the code channels a newly linked Slack user is in.
func (s *Service) syncLinked(ctx context.Context, team, slackUser string) {
	c := s.api()
	if c == nil {
		return
	}
	rows, err := s.o.Store.ListSlackCodeChannels(ctx, team)
	if err != nil {
		return
	}
	for _, cc := range rows {
		if !s.isMember(ctx, c, cc.ChannelID, slackUser) {
			continue
		}
		s.matchMember(ctx, team, cc, slackUser)
	}
}

func (s *Service) isMember(ctx context.Context, c *slackgo.Client, channel, slackUser string) bool {
	cursor := ""
	for page := 0; page < 20; page++ {
		ids, next, err := c.GetUsersInConversationContext(ctx, &slackgo.GetUsersInConversationParameters{ChannelID: channel, Cursor: cursor, Limit: 1000})
		if err != nil {
			return false
		}
		for _, id := range ids {
			if id == slackUser {
				return true
			}
		}
		if next == "" {
			return false
		}
		cursor = next
	}
	return false
}
