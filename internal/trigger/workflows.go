package trigger

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gempir/agenthold/internal/auth"
	"github.com/gempir/agenthold/internal/id"
	"github.com/gempir/agenthold/internal/store/db"
)

// WorkflowInput describes changes to a schedule or webhook. Omitted fields
// retain their previous values. The first prompt is step 1 for both kinds.
type WorkflowInput struct {
	Name            *string   `json:"name"`
	Prompt          *string   `json:"prompt"`
	Steps           *[]string `json:"steps"`
	Enabled         *bool     `json:"enabled"`
	Cron            *string   `json:"cron"`
	Timezone        *string   `json:"timezone"`
	SigningSecret   *string   `json:"signing_secret"`
	SignatureHeader *string   `json:"signature_header"`
}

// InvalidError reports a workflow definition the caller can correct.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

func (in WorkflowInput) apply(name, prompt, raw *string, enabled *int64) error {
	if in.Name != nil {
		*name = strings.TrimSpace(*in.Name)
	}
	if *name == "" || len(*name) > 100 {
		return &InvalidError{"name must be 1 to 100 characters"}
	}
	if in.Enabled != nil {
		*enabled = 0
		if *in.Enabled {
			*enabled = 1
		}
	}
	if in.Prompt != nil {
		*prompt = *in.Prompt
	}
	if strings.TrimSpace(*prompt) == "" {
		return &InvalidError{"prompt is required"}
	}
	if err := ValidateReferences(*prompt, 1); err != nil {
		return &InvalidError{err.Error()}
	}
	if in.Steps == nil {
		if *raw == "" {
			*raw = "[]"
		}
		return nil
	}
	steps := *in.Steps
	if len(steps) > 49 {
		return &InvalidError{"a workflow can have at most 50 steps"}
	}
	for i, step := range steps {
		if err := ValidateReferences(step, i+2); err != nil {
			return &InvalidError{err.Error()}
		}
		if strings.TrimSpace(step) == "" || utf8.RuneCountInString(step) > 16000 {
			return &InvalidError{"each follow-up step needs a prompt of 1 to 16000 characters"}
		}
	}
	b, err := json.Marshal(steps)
	*raw = string(b)
	return err
}

// SaveSchedule creates a schedule and its thread when s has no ID, or edits
// an existing schedule. The caller authorizes the target agent first.
func (r *Runner) SaveSchedule(ctx context.Context, s db.Schedule, in WorkflowInput, now time.Time) (db.Schedule, error) {
	wasEnabled := s.Enabled == 1
	if s.ID == "" {
		s.Enabled = 1
	}
	if err := in.apply(&s.Name, &s.Prompt, &s.StepsJson, &s.Enabled); err != nil {
		return s, err
	}
	s.Prompt = strings.TrimSpace(s.Prompt)
	if in.Cron != nil {
		s.Cron = strings.TrimSpace(*in.Cron)
	}
	if in.Timezone != nil {
		s.Timezone = *in.Timezone
	}
	if s.Timezone == "" {
		s.Timezone = "UTC"
	}
	// A prompt-only edit must not skip a run already due or reset an interval.
	if s.ID == "" || in.Cron != nil || in.Timezone != nil || (!wasEnabled && s.Enabled == 1) {
		next, err := Next(s.Cron, s.Timezone, now)
		if err != nil {
			return s, &InvalidError{err.Error()}
		}
		s.NextRunAt = next.Unix()
	}
	s.UpdatedAt = now.Unix()
	if s.ID != "" {
		return s, r.Store.UpdateSchedule(ctx, db.UpdateScheduleParams{
			Name: s.Name, Cron: s.Cron, Timezone: s.Timezone, Prompt: s.Prompt, StepsJson: s.StepsJson, Enabled: s.Enabled, NextRunAt: s.NextRunAt, UpdatedAt: s.UpdatedAt, ID: s.ID,
		})
	}
	sess, err := r.Sessions.Create(ctx, s.AgentID, s.CreatedBy, "Schedule: "+s.Name)
	if err != nil {
		return s, err
	}
	s.ID, s.SessionID, s.CreatedAt = id.New("sch"), sess.ID, now.Unix()
	return s, r.Store.CreateSchedule(ctx, db.CreateScheduleParams{
		ID: s.ID, AgentID: s.AgentID, SessionID: s.SessionID, Name: s.Name, Cron: s.Cron, Timezone: s.Timezone,
		Prompt: s.Prompt, StepsJson: s.StepsJson, Enabled: s.Enabled, CreatedBy: s.CreatedBy, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt, NextRunAt: s.NextRunAt,
	})
}

// RunSchedule starts a manual run, including for a disabled schedule.
func (r *Runner) RunSchedule(ctx context.Context, s db.Schedule, userID string) error {
	return r.Workflow(ctx, s.AgentID, s.SessionID, s.CreatedBy, "schedule: "+s.Name, s.Prompt, s.StepsJson, map[string]any{"schedule": s.Name, "runBy": userID})
}

// SaveWebhook creates a webhook and its thread when w has no ID, or edits an
// existing webhook. Only creation returns the secret delivery URL.
func (r *Runner) SaveWebhook(ctx context.Context, w db.Webhook, in WorkflowInput, now time.Time) (db.Webhook, string, error) {
	create := w.ID == ""
	if create {
		w.ID, w.Enabled = id.New("whk"), 1
	}
	if err := in.apply(&w.Name, &w.PromptTemplate, &w.StepsJson, &w.Enabled); err != nil {
		return w, "", err
	}
	if in.SignatureHeader != nil {
		w.SignatureHeader = strings.TrimSpace(*in.SignatureHeader)
	}
	if w.SignatureHeader == "" {
		w.SignatureHeader = "X-Hub-Signature-256"
	}
	if in.SigningSecret != nil {
		w.SigningSecret = nil
		if *in.SigningSecret != "" {
			ct, err := r.Box.Seal([]byte(*in.SigningSecret), []byte(w.ID))
			if err != nil {
				return w, "", err
			}
			w.SigningSecret = ct
		}
	}
	w.UpdatedAt = now.Unix()
	if !create {
		return w, "", r.Store.UpdateWebhook(ctx, db.UpdateWebhookParams{
			Name: w.Name, PromptTemplate: w.PromptTemplate, StepsJson: w.StepsJson, SigningSecret: w.SigningSecret, SignatureHeader: w.SignatureHeader, Enabled: w.Enabled, UpdatedAt: w.UpdatedAt, ID: w.ID,
		})
	}
	sess, err := r.Sessions.Create(ctx, w.AgentID, w.CreatedBy, "Webhook: "+w.Name)
	if err != nil {
		return w, "", err
	}
	token := id.Random(24)
	w.SessionID, w.TokenHash, w.CreatedAt = sess.ID, auth.HashToken(token), now.Unix()
	if err := r.Store.CreateWebhook(ctx, db.CreateWebhookParams{
		ID: w.ID, AgentID: w.AgentID, SessionID: w.SessionID, Name: w.Name, TokenHash: w.TokenHash, PromptTemplate: w.PromptTemplate, StepsJson: w.StepsJson,
		SigningSecret: w.SigningSecret, SignatureHeader: w.SignatureHeader, Enabled: w.Enabled, CreatedBy: w.CreatedBy, CreatedAt: w.CreatedAt, UpdatedAt: w.UpdatedAt,
	}); err != nil {
		return w, "", err
	}
	return w, r.PublicURL + "/api/v1/hooks/" + token, nil
}
