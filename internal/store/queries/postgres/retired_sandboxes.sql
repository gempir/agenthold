-- name: ListRetiredSandboxes :many
SELECT sandbox_id FROM retired_sandboxes WHERE node_id = $1 ORDER BY sandbox_id;

-- name: DeleteRetiredSandbox :exec
DELETE FROM retired_sandboxes WHERE node_id = $1 AND sandbox_id = $2;
