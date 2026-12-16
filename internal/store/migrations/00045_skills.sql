-- +goose Up
CREATE TABLE skills (
    id              TEXT PRIMARY KEY,
    slug            TEXT NOT NULL UNIQUE,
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
    updated_at      INTEGER NOT NULL
);

-- +goose Down
DROP TABLE skills;
