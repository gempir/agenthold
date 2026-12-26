-- Deleted threads wait under a placeholder agent (id 'deleted_...') until their
-- events are gone: see deleted.go.

-- name: EnsureDeletedUser :exec
-- Owns the placeholders, so that no user's lists and searches contain them.
-- Nobody can sign in as this user: it has no identity.
INSERT INTO users (id, disabled, thread_auto_settle_days, created_at, updated_at) VALUES ('deleted', 1, 0, 0, 0)
ON CONFLICT (id) DO NOTHING;

-- name: CreateDeletedAgent :exec
-- It has no sandbox, so no list of agents contains it and no access check passes.
INSERT INTO agents (id, owner_id, name, image, harness, cpus, memory_mb, created_at, updated_at)
VALUES (?, 'deleted', '', '', '', 0, 0, sqlc.arg(now), sqlc.arg(now));

-- name: MoveAgentThreadsToDeleted :execrows
-- Without a project, parent, wake-up and settling, nothing else lists them.
UPDATE agent_sessions SET agent_id = sqlc.arg(deleted_id),
    origin_agent_id = '', origin_session_id = '', project_id = '', settled_at = NULL, wake_at = NULL
WHERE agent_id = sqlc.arg(agent_id);

-- name: MoveThreadToDeleted :execrows
UPDATE agent_sessions SET agent_id = sqlc.arg(deleted_id),
    origin_agent_id = '', origin_session_id = '', project_id = '', settled_at = NULL, wake_at = NULL
WHERE id = sqlc.arg(id);

-- name: DeleteSharesOfDeleted :exec
DELETE FROM session_shares WHERE session_id IN (SELECT s.id FROM agent_sessions s WHERE s.agent_id = ?);

-- name: DeleteQueueOfDeleted :exec
DELETE FROM session_queued_messages WHERE session_id IN (SELECT s.id FROM agent_sessions s WHERE s.agent_id = ?);

-- name: DeleteReviewCommentsOfDeleted :exec
DELETE FROM session_review_comments WHERE session_id IN (SELECT s.id FROM agent_sessions s WHERE s.agent_id = ?);

-- name: DeleteSchedulesOfDeleted :exec
DELETE FROM schedules WHERE session_id IN (SELECT s.id FROM agent_sessions s WHERE s.agent_id = ?);

-- name: DeleteWebhooksOfDeleted :exec
DELETE FROM webhooks WHERE session_id IN (SELECT s.id FROM agent_sessions s WHERE s.agent_id = ?);

-- name: ListRemovedAgents :many
SELECT id FROM agents WHERE id GLOB 'deleted_*' ORDER BY created_at, id;

-- name: NextDeletedThread :one
SELECT id FROM agent_sessions WHERE agent_id = ? LIMIT 1;

-- name: DeleteEmptyDeletedAgent :exec
DELETE FROM agents WHERE agents.id = ? AND agents.id GLOB 'deleted_*'
    AND NOT EXISTS (SELECT 1 FROM agent_sessions WHERE agent_sessions.agent_id = agents.id);
