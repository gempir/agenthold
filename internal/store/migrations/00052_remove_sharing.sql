-- +goose Up
-- Agents are no longer shared with single users or by single thread: the only
-- way to give others access is a team agent.
DROP INDEX session_shares_user;
DROP TABLE session_shares;
DROP INDEX agent_shares_user;
DROP TABLE agent_shares;

-- +goose Down
CREATE TABLE agent_shares (
    agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (agent_id, user_id)
);
CREATE INDEX agent_shares_user ON agent_shares(user_id);
CREATE TABLE session_shares (
    session_id TEXT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role       TEXT NOT NULL,
    created_by TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (session_id, user_id)
);
CREATE INDEX session_shares_user ON session_shares(user_id);
