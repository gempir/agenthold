-- +goose Up
-- Server-wide version management of the built-in harnesses: which version new
-- harness processes run (installed into each sandbox on demand) instead of the
-- one pinned in the harnesses image layer.
CREATE TABLE harness_versions (
    harness_id     TEXT PRIMARY KEY,
    auto_update    INTEGER NOT NULL DEFAULT 1,
    version        TEXT NOT NULL DEFAULT '',
    artifacts_json TEXT NOT NULL DEFAULT '{}',
    latest_version TEXT NOT NULL DEFAULT '',
    latest_json    TEXT NOT NULL DEFAULT '{}',
    checked_at     INTEGER NOT NULL DEFAULT 0,
    check_error    TEXT NOT NULL DEFAULT '',
    updated_at     INTEGER NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE harness_versions;
