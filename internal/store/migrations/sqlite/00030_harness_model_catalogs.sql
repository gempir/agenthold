-- +goose Up
-- The last model catalog any agent's harness reported, per harness: what the
-- picker shows for an agent whose own harness has not reported yet.
CREATE TABLE harness_model_catalogs (
    harness TEXT PRIMARY KEY,
    data    TEXT NOT NULL,
    seen_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE harness_model_catalogs;
