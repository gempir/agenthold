-- name: ListServices :many
SELECT * FROM services WHERE agent_id = $1 ORDER BY name;

-- name: GetService :one
SELECT * FROM services WHERE agent_id = $1 AND name = $2;

-- name: UpsertService :exec
INSERT INTO services (agent_id, name, command, workdir, env, enabled, created_at, updated_at)
VALUES (sqlc.arg(agent_id), sqlc.arg(name), sqlc.arg(command), sqlc.arg(workdir), sqlc.arg(env), sqlc.arg(enabled), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (agent_id, name) DO UPDATE SET
    command = excluded.command, workdir = excluded.workdir, env = excluded.env,
    enabled = excluded.enabled, updated_at = excluded.updated_at;

-- name: SetServiceEnabled :execrows
UPDATE services SET enabled = $1, updated_at = $2 WHERE agent_id = $3 AND name = $4;

-- name: DeleteService :execrows
DELETE FROM services WHERE agent_id = $1 AND name = $2;

-- name: CopyServices :exec
INSERT INTO services (agent_id, name, command, workdir, env, enabled, created_at, updated_at)
SELECT sqlc.arg(dst_id)::text, src.name, src.command, src.workdir, src.env, src.enabled, sqlc.arg(now)::bigint, sqlc.arg(now)::bigint FROM services AS src WHERE src.agent_id = sqlc.arg(src_id);
