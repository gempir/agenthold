-- name: UpsertTeamProviderLogin :exec
INSERT INTO team_provider_logins (team_id, provider, kind, label, encrypted_payload, enabled, updated_by, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (team_id, provider) DO UPDATE SET
    kind = excluded.kind,
    label = excluded.label,
    encrypted_payload = excluded.encrypted_payload,
    enabled = excluded.enabled,
    updated_by = excluded.updated_by,
    updated_at = excluded.updated_at;

-- name: GetTeamProviderLogin :one
SELECT * FROM team_provider_logins WHERE team_id = ? AND provider = ?;

-- name: ListTeamProviderLogins :many
SELECT * FROM team_provider_logins WHERE team_id = ? ORDER BY provider;

-- name: DeleteTeamProviderLogin :execrows
DELETE FROM team_provider_logins WHERE team_id = ? AND provider = ?;
