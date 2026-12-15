-- name: ListCLITools :many
SELECT * FROM cli_tools ORDER BY CASE WHEN owner_id = '' THEN 0 ELSE 1 END, name ASC, slug ASC;

-- name: ListOrgCLITools :many
SELECT * FROM cli_tools WHERE owner_id = '' ORDER BY name ASC, slug ASC;

-- name: ListEnabledOrgCLITools :many
SELECT * FROM cli_tools WHERE owner_id = '' AND enabled = 1 ORDER BY name ASC, slug ASC;

-- name: ListPersonalCLITools :many
SELECT * FROM cli_tools WHERE owner_id = ? ORDER BY name ASC, slug ASC;

-- name: ListEnabledCLIToolsForUser :many
SELECT * FROM cli_tools
WHERE enabled = 1 AND (owner_id = '' OR owner_id = ?)
ORDER BY CASE WHEN owner_id = '' THEN 0 ELSE 1 END, name ASC, slug ASC;

-- name: GetCLITool :one
SELECT * FROM cli_tools WHERE id = ?;

-- name: GetCLIToolByOwnerSlug :one
SELECT * FROM cli_tools WHERE owner_id = ? AND slug = ?;

-- name: CreateCLITool :exec
INSERT INTO cli_tools (
    id, owner_id, slug, name, description, config_json,
    oauth_client_secret_ciphertext, org_credential_ciphertext, org_credential_label,
    allowed_roles_json, enabled, created_by, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateCLITool :exec
UPDATE cli_tools SET
    slug = ?, name = ?, description = ?, config_json = ?,
    oauth_client_secret_ciphertext = ?, allowed_roles_json = ?, enabled = ?, updated_at = ?
WHERE id = ?;

-- name: PromoteCLIToolToOrg :exec
UPDATE cli_tools SET
    owner_id = '', slug = ?, allowed_roles_json = ?, enabled = 1, updated_at = ?
WHERE id = ?;

-- name: SetCLIToolOrgCredential :exec
UPDATE cli_tools SET
    org_credential_ciphertext = ?, org_credential_label = ?, updated_at = ?
WHERE id = ?;

-- name: DeleteCLITool :execrows
DELETE FROM cli_tools WHERE id = ?;

-- name: ListUserCLICredentials :many
SELECT * FROM user_cli_credentials WHERE user_id = ? ORDER BY cli_tool_id ASC;

-- name: GetUserCLICredential :one
SELECT * FROM user_cli_credentials WHERE user_id = ? AND cli_tool_id = ?;

-- name: GetUserCLICredentialByID :one
SELECT * FROM user_cli_credentials WHERE id = ?;

-- name: UpsertUserCLICredential :exec
INSERT INTO user_cli_credentials (
    id, user_id, cli_tool_id, mode, ciphertext, label,
    expires_at, refresh_error, created_at, updated_at, last_used_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (user_id, cli_tool_id) DO UPDATE SET
    id = excluded.id,
    mode = excluded.mode,
    ciphertext = excluded.ciphertext,
    label = excluded.label,
    expires_at = excluded.expires_at,
    refresh_error = excluded.refresh_error,
    updated_at = excluded.updated_at;

-- name: RefreshUserCLICredential :execrows
UPDATE user_cli_credentials
SET ciphertext = sqlc.arg(ciphertext), label = sqlc.arg(label),
    expires_at = sqlc.arg(expires_at), refresh_error = '', updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND updated_at = sqlc.arg(prev_updated_at);

-- name: SetUserCLICredentialRefreshError :exec
UPDATE user_cli_credentials
SET refresh_error = ?, updated_at = ?
WHERE id = ?;

-- name: TouchUserCLICredential :exec
UPDATE user_cli_credentials SET last_used_at = ? WHERE id = ?;

-- name: ListRefreshableUserCLICredentials :many
SELECT * FROM user_cli_credentials
WHERE mode = 'oauth2' AND expires_at > 0 AND expires_at < ?
ORDER BY expires_at ASC;

-- name: DeleteUserCLICredential :execrows
DELETE FROM user_cli_credentials WHERE user_id = ? AND cli_tool_id = ?;

-- name: CountUserCLICredentialsByTool :one
SELECT COUNT(*) FROM user_cli_credentials WHERE cli_tool_id = ?;

-- name: ListUserCLIPreferences :many
SELECT * FROM user_cli_preferences WHERE user_id = ?;

-- name: UpsertUserCLIPreference :exec
INSERT INTO user_cli_preferences (user_id, cli_tool_id, enabled, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT (user_id, cli_tool_id) DO UPDATE SET
    enabled = excluded.enabled,
    updated_at = excluded.updated_at;
