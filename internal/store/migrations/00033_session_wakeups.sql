-- +goose Up
-- A scheduled wake-up (wake_at) is run by the server: it prompts the thread
-- with wake_prompt as wake_by when it is due, waking the agent if it sleeps.
ALTER TABLE agent_sessions ADD COLUMN wake_prompt TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_sessions ADD COLUMN wake_by TEXT NOT NULL DEFAULT '';
CREATE INDEX agent_sessions_wake_at ON agent_sessions(wake_at) WHERE wake_at IS NOT NULL;

-- +goose Down
DROP INDEX agent_sessions_wake_at;
ALTER TABLE agent_sessions DROP COLUMN wake_by;
ALTER TABLE agent_sessions DROP COLUMN wake_prompt;
