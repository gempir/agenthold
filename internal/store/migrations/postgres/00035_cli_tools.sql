-- +goose Up
-- Admin-managed CLI tools and per-user (or org-fallback) credentials.
CREATE TABLE cli_tools (
    id                             TEXT PRIMARY KEY,
    slug                           TEXT NOT NULL UNIQUE,
    name                           TEXT NOT NULL,
    description                    TEXT NOT NULL DEFAULT '',
    config_json                    TEXT NOT NULL DEFAULT '{}',
    oauth_client_secret_ciphertext BYTEA NOT NULL DEFAULT ''::bytea,
    org_credential_ciphertext      BYTEA NOT NULL DEFAULT ''::bytea,
    org_credential_label           TEXT NOT NULL DEFAULT '',
    allowed_roles_json             TEXT NOT NULL DEFAULT '["admin","user"]',
    enabled                        BIGINT NOT NULL DEFAULT 1,
    created_by                     TEXT NOT NULL DEFAULT '',
    created_at                     BIGINT NOT NULL,
    updated_at                     BIGINT NOT NULL
);

CREATE TABLE user_cli_credentials (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    cli_tool_id   TEXT NOT NULL REFERENCES cli_tools(id) ON DELETE CASCADE,
    mode          TEXT NOT NULL,
    ciphertext    BYTEA NOT NULL,
    label         TEXT NOT NULL DEFAULT '',
    expires_at    BIGINT NOT NULL DEFAULT 0,
    refresh_error TEXT NOT NULL DEFAULT '',
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL,
    last_used_at  BIGINT NOT NULL DEFAULT 0,
    UNIQUE (user_id, cli_tool_id)
);
CREATE INDEX user_cli_credentials_tool ON user_cli_credentials(cli_tool_id);
CREATE INDEX user_cli_credentials_refresh ON user_cli_credentials(mode, expires_at);

-- +goose Down
DROP INDEX user_cli_credentials_refresh;
DROP INDEX user_cli_credentials_tool;
DROP TABLE user_cli_credentials;
DROP TABLE cli_tools;
