-- name: ListRetiredSandboxes :many
SELECT sandbox_id FROM retired_sandboxes WHERE node_id = ? ORDER BY sandbox_id;

-- name: DeleteRetiredSandbox :exec
DELETE FROM retired_sandboxes WHERE node_id = ? AND sandbox_id = ?;
