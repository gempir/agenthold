-- name: ListHarnessVersions :many
SELECT * FROM harness_versions ORDER BY harness_id;

-- name: GetHarnessVersion :one
SELECT * FROM harness_versions WHERE harness_id = $1;

-- name: UpsertHarnessVersion :exec
INSERT INTO harness_versions (
    harness_id, auto_update, version, artifacts_json, latest_version, latest_json,
    checked_at, check_error, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (harness_id) DO UPDATE SET
    auto_update = excluded.auto_update,
    version = excluded.version,
    artifacts_json = excluded.artifacts_json,
    latest_version = excluded.latest_version,
    latest_json = excluded.latest_json,
    checked_at = excluded.checked_at,
    check_error = excluded.check_error,
    updated_at = excluded.updated_at;
