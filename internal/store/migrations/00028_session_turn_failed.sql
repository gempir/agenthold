-- +goose Up
-- Whether the last turn of the session ended in an error; cleared when the
-- next turn starts. The sidebar shows it instead of "Done".
ALTER TABLE agent_sessions ADD COLUMN last_turn_failed BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE agent_sessions DROP COLUMN last_turn_failed;
