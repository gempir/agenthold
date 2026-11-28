-- +goose Up
DROP TABLE model_prices;
DROP TABLE usage_records;

-- +goose Down
-- Recreate the schema for older binaries. Deleted records cannot be restored.
CREATE TABLE usage_records (
    id                 TEXT PRIMARY KEY,
    user_id            TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id           TEXT NOT NULL,
    session_id         TEXT NOT NULL,
    harness            TEXT NOT NULL,
    model              TEXT NOT NULL DEFAULT '',
    input_tokens       BIGINT NOT NULL DEFAULT 0,
    output_tokens      BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens  BIGINT NOT NULL DEFAULT 0,
    cache_write_tokens BIGINT NOT NULL DEFAULT 0,
    cost_usd           DOUBLE PRECISION NOT NULL DEFAULT 0,
    created_at         BIGINT NOT NULL
);

CREATE INDEX usage_records_user_created ON usage_records(user_id, created_at);
CREATE INDEX usage_records_created ON usage_records(created_at);

CREATE TABLE model_prices (
    model            TEXT PRIMARY KEY,
    input_per_m      DOUBLE PRECISION NOT NULL,
    output_per_m     DOUBLE PRECISION NOT NULL,
    cache_read_per_m DOUBLE PRECISION NOT NULL DEFAULT 0,
    updated_at       BIGINT NOT NULL
);
