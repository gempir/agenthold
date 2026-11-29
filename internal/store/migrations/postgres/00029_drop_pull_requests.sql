-- +goose Up
-- Pull request tracking was removed.
DROP INDEX session_pull_requests_watching;
DROP TABLE session_pull_requests;

-- +goose Down
CREATE TABLE session_pull_requests (
    id               TEXT PRIMARY KEY,
    session_id       TEXT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    host             TEXT NOT NULL,
    repo             TEXT NOT NULL,
    number           BIGINT NOT NULL,
    url              TEXT NOT NULL,
    title            TEXT NOT NULL DEFAULT '',
    state            TEXT NOT NULL DEFAULT 'open',
    head_sha         TEXT NOT NULL DEFAULT '',
    checks_state     TEXT NOT NULL DEFAULT '',
    watching         BIGINT NOT NULL DEFAULT 0,
    wake_count       BIGINT NOT NULL DEFAULT 0,
    comment_streak   BIGINT NOT NULL DEFAULT 0,
    fail_count       BIGINT NOT NULL DEFAULT 0,
    last_checked_at  BIGINT,
    last_fingerprint TEXT NOT NULL DEFAULT '',
    created_at       BIGINT NOT NULL,
    updated_at       BIGINT NOT NULL,
    UNIQUE (session_id, host, repo, number)
);
CREATE INDEX session_pull_requests_watching ON session_pull_requests(watching);
