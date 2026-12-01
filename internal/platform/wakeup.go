package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gempir/agenthold/internal/store/db"
)

// Bounds of a scheduled wake-up's delay.
const (
	MinWakeupDelay = 60 * time.Second
	MaxWakeupDelay = 7 * 24 * time.Hour
)

var wakeupTools = []map[string]any{
	{
		"name": "schedule_wakeup",
		"description": "Continue this thread on your own later: after delay_seconds the server sends prompt to this " +
			"thread as a new message, waking your machine if it sleeps by then. Use it to wait for something you " +
			"cannot watch from here (CI runs, deploys, other people) instead of sleeping or polling in a loop: end " +
			"your turn after scheduling. One wake-up per thread: a new call replaces the pending one, and any new " +
			"message in the thread cancels it. stop: true cancels it.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"delay_seconds": map[string]any{
					"type": "integer", "minimum": int(MinWakeupDelay.Seconds()), "maximum": int(MaxWakeupDelay.Seconds()),
					"description": "Seconds from now until the wake-up (60 to 604800).",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "The message you get when you wake up: what to check or do next. Write it for yourself, with enough context.",
				},
				"reason": map[string]any{"type": "string", "description": "Short note for your users on what you are waiting for."},
				"stop":   map[string]any{"type": "boolean", "description": "Cancel the pending wake-up instead."},
			},
		},
	},
}

func isWakeupTool(tool string) bool { return tool == "schedule_wakeup" }

func (p *Service) wakeupCall(ctx context.Context, caller db.Agent, sessionID string, args json.RawMessage) (string, error) {
	var in struct {
		DelaySeconds *float64 `json:"delay_seconds"`
		Prompt       string   `json:"prompt"`
		Reason       string   `json:"reason"`
		Stop         bool     `json:"stop"`
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &in); err != nil {
			return "", errors.New("invalid arguments")
		}
	}
	if sessionID == "" {
		return "", errors.New("schedule_wakeup works only inside a thread")
	}
	s, err := p.ownThread(ctx, caller, "", sessionID)
	if err != nil {
		return "", err
	}
	if in.Stop {
		if err := p.Store.SetSessionWakeup(ctx, db.SetSessionWakeupParams{ID: s.ID}); err != nil {
			return "", err
		}
		return "Cancelled the scheduled wake-up of this thread.", nil
	}
	if in.DelaySeconds == nil {
		return "", errors.New("delay_seconds is required (or stop: true)")
	}
	delay := time.Duration(*in.DelaySeconds * float64(time.Second))
	if delay < MinWakeupDelay || delay > MaxWakeupDelay {
		return "", fmt.Errorf("delay_seconds must be between %d and %d", int(MinWakeupDelay.Seconds()), int(MaxWakeupDelay.Seconds()))
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		prompt = "Your scheduled wake-up is due."
		if r := strings.TrimSpace(in.Reason); r != "" {
			prompt += " You were waiting for: " + r
		}
	}
	if len(prompt) > 8000 {
		return "", errors.New("prompt is too long (8000 bytes at most)")
	}
	// The wake-up prompts as whoever prompted this turn, like a schedule
	// prompts as its creator; the thread's creator otherwise.
	by := s.CreatedBy
	if p.Sessions != nil {
		if u := p.Sessions.TurnUser(s.ID); u != "" {
			by = u
		}
	}
	at := p.now().Add(delay)
	if err := p.Store.SetSessionWakeup(ctx, db.SetSessionWakeupParams{
		WakeAt: sql.NullInt64{Int64: at.Unix(), Valid: true}, WakePrompt: prompt, WakeBy: by, ID: s.ID,
	}); err != nil {
		return "", err
	}
	return fmt.Sprintf("Scheduled: this thread wakes up at %s (in %s). End your turn now; "+
		"you get the prompt then, even if your machine sleeps meanwhile.", at.UTC().Format(time.RFC3339), delay.Round(time.Second)), nil
}

func (p *Service) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}
