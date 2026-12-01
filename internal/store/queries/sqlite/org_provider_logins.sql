-- name: UpsertOrgProviderLogin :exec
INSERT INTO org_provider_logins (provider, kind, label, encrypted_payload, enabled, updated_by, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (provider) DO UPDATE SET
    kind = excluded.kind,
    label = excluded.label,
    encrypted_payload = excluded.encrypted_payload,
    enabled = excluded.enabled,
    updated_by = excluded.updated_by,
    updated_at = excluded.updated_at;

-- name: GetOrgProviderLogin :one
SELECT * FROM org_provider_logins WHERE provider = ?;

-- name: ListOrgProviderLogins :many
SELECT * FROM org_provider_logins ORDER BY provider;

-- name: DeleteOrgProviderLogin :execrows
DELETE FROM org_provider_logins WHERE provider = ?;
