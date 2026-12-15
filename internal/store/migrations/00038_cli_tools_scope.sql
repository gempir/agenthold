-- +goose NO TRANSACTION
-- +goose Up
-- Add owner_id scope ('' = org-wide, user_id = personal) with per-scope unique slugs,
-- and per-user enable/disable preferences for tools.
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

CREATE TABLE cli_tools_new (
    id                             TEXT PRIMARY KEY,
    slug                           TEXT NOT NULL,
    name                           TEXT NOT NULL,
    description                    TEXT NOT NULL DEFAULT '',
    config_json                    TEXT NOT NULL DEFAULT '{}',
    oauth_client_secret_ciphertext BLOB NOT NULL DEFAULT x'',
    org_credential_ciphertext      BLOB NOT NULL DEFAULT x'',
    org_credential_label           TEXT NOT NULL DEFAULT '',
    allowed_roles_json             TEXT NOT NULL DEFAULT '["admin","user"]',
    enabled                        INTEGER NOT NULL DEFAULT 1,
    created_by                     TEXT NOT NULL DEFAULT '',
    created_at                     INTEGER NOT NULL,
    updated_at                     INTEGER NOT NULL,
    owner_id                       TEXT NOT NULL DEFAULT '',
    UNIQUE (owner_id, slug)
);

INSERT INTO cli_tools_new (
    id, slug, name, description, config_json,
    oauth_client_secret_ciphertext, org_credential_ciphertext, org_credential_label,
    allowed_roles_json, enabled, created_by, created_at, updated_at, owner_id
)
SELECT
    id, slug, name, description, config_json,
    oauth_client_secret_ciphertext, org_credential_ciphertext, org_credential_label,
    allowed_roles_json, enabled, created_by, created_at, updated_at, ''
FROM cli_tools;

DROP TABLE cli_tools;
ALTER TABLE cli_tools_new RENAME TO cli_tools;
CREATE INDEX cli_tools_owner ON cli_tools(owner_id);

CREATE TABLE user_cli_preferences (
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    cli_tool_id TEXT NOT NULL REFERENCES cli_tools(id) ON DELETE CASCADE,
    enabled     INTEGER NOT NULL DEFAULT 1,
    updated_at  INTEGER NOT NULL,
    PRIMARY KEY (user_id, cli_tool_id)
);

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
PRAGMA foreign_keys = OFF;
BEGIN TRANSACTION;

DROP TABLE user_cli_preferences;
DROP INDEX cli_tools_owner;

CREATE TABLE cli_tools_old (
    id                             TEXT PRIMARY KEY,
    slug                           TEXT NOT NULL UNIQUE,
    name                           TEXT NOT NULL,
    description                    TEXT NOT NULL DEFAULT '',
    config_json                    TEXT NOT NULL DEFAULT '{}',
    oauth_client_secret_ciphertext BLOB NOT NULL DEFAULT x'',
    org_credential_ciphertext      BLOB NOT NULL DEFAULT x'',
    org_credential_label           TEXT NOT NULL DEFAULT '',
    allowed_roles_json             TEXT NOT NULL DEFAULT '["admin","user"]',
    enabled                        INTEGER NOT NULL DEFAULT 1,
    created_by                     TEXT NOT NULL DEFAULT '',
    created_at                     INTEGER NOT NULL,
    updated_at                     INTEGER NOT NULL
);

INSERT INTO cli_tools_old (
    id, slug, name, description, config_json,
    oauth_client_secret_ciphertext, org_credential_ciphertext, org_credential_label,
    allowed_roles_json, enabled, created_by, created_at, updated_at
)
SELECT
    id, slug, name, description, config_json,
    oauth_client_secret_ciphertext, org_credential_ciphertext, org_credential_label,
    allowed_roles_json, enabled, created_by, created_at, updated_at
FROM cli_tools
WHERE owner_id = '';

DROP TABLE cli_tools;
ALTER TABLE cli_tools_old RENAME TO cli_tools;

COMMIT;
PRAGMA foreign_keys = ON;
