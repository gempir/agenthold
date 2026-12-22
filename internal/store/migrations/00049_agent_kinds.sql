-- +goose Up
-- Agents come in two kinds: 'personal' (one owner, may use personal
-- subscriptions or API keys) and 'team' (belongs to a team, uses API
-- credentials only — never personal subscriptions).

ALTER TABLE agents ADD COLUMN kind TEXT NOT NULL DEFAULT 'personal'
    CHECK (kind IN ('personal', 'team'));
CREATE INDEX agents_kind ON agents(kind);

-- Existing agents assigned to a team become team agents and lose any
-- personal account login binding.
UPDATE agents SET kind = 'team', login_user_id = '' WHERE team_id != '';

-- Per-team API credentials (API key or gateway only; never personal
-- subscriptions or OAuth tokens). Team agents prefer these over org-level
-- API credentials.
CREATE TABLE team_provider_logins (
    team_id           TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    -- 'claude-code' | 'codex' | 'antigravity' | 'opencode'
    provider          TEXT NOT NULL,
    -- 'api_key' | 'gateway'
    kind              TEXT NOT NULL CHECK (kind IN ('api_key', 'gateway')),
    label             TEXT NOT NULL DEFAULT '',
    -- XChaCha20-Poly1305(master key, payload json, aad = "team-provider:" + team_id + ":" + provider)
    encrypted_payload BLOB NOT NULL,
    enabled           INTEGER NOT NULL DEFAULT 1,
    updated_by        TEXT,
    updated_at        INTEGER NOT NULL,
    PRIMARY KEY (team_id, provider)
);

-- +goose Down
DROP TABLE team_provider_logins;
DROP INDEX agents_kind;
ALTER TABLE agents DROP COLUMN kind;
