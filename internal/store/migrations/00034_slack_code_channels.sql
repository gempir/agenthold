-- +goose Up
-- Slack Code channels bound to sessions: every message in the channel goes to
-- the session, whose output the bot renders under its header message
-- (thread_ts). Members who link their Slack account are shared the session.
CREATE TABLE slack_code_channels (
    team_id    TEXT NOT NULL,
    channel_id TEXT NOT NULL,
    thread_ts  TEXT NOT NULL,
    session_id TEXT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    created_by TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (team_id, channel_id)
);
CREATE INDEX slack_code_channels_session ON slack_code_channels(session_id);

-- +goose Down
DROP TABLE slack_code_channels;
