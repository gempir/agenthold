-- +goose Up
CREATE TABLE agent_skills (
    id              TEXT PRIMARY KEY,
    agent_id        TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    slug            TEXT NOT NULL,
    name            TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    content         TEXT NOT NULL,
    files_json      TEXT NOT NULL DEFAULT '[]',
    source_type     TEXT NOT NULL DEFAULT 'manual',
    source_repo     TEXT NOT NULL DEFAULT '',
    source_ref      TEXT NOT NULL DEFAULT '',
    source_path     TEXT NOT NULL DEFAULT '',
    source_skill_id TEXT NOT NULL DEFAULT '',
    source_url      TEXT NOT NULL DEFAULT '',
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_by      TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    UNIQUE (agent_id, slug)
);

CREATE INDEX idx_agent_skills_agent_id ON agent_skills(agent_id);

-- +goose Down
DROP INDEX IF EXISTS idx_agent_skills_agent_id;
DROP TABLE agent_skills;
