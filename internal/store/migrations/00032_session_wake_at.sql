-- +goose Up
-- When the agent of a session scheduled itself to continue (unix seconds;
-- NULL: nothing scheduled). Set from the harness's ScheduleWakeup tool call,
-- cleared when the next turn starts.
ALTER TABLE agent_sessions ADD COLUMN wake_at INTEGER;

-- +goose Down
ALTER TABLE agent_sessions DROP COLUMN wake_at;
