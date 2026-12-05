-- name: CreateMemory :exec
INSERT INTO memories (
    id, scope, project_id, agent_id, title, content, tags,
    pinned, shared, source_session_id, created_by, created_by_name,
    created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14);

-- name: GetMemory :one
SELECT * FROM memories WHERE id = $1;

-- name: UpdateMemory :exec
UPDATE memories SET
    title = $1, content = $2, tags = $3, pinned = $4, shared = $5, updated_at = $6
WHERE id = $7;

-- name: DeleteMemory :exec
DELETE FROM memories WHERE id = $1;

-- name: ListMemoriesByProject :many
SELECT * FROM memories
WHERE scope = 'project' AND project_id = $1
ORDER BY pinned DESC, updated_at DESC, id ASC;

-- name: ListSharedProjectMemoriesByRepoKey :many
SELECT m.* FROM memories m
JOIN memory_repos r ON r.memory_id = m.id
WHERE m.scope = 'project' AND m.shared = 1 AND r.repo_key = $1
ORDER BY m.pinned DESC, m.updated_at DESC, m.id ASC;

-- name: ListAllSharedProjectMemories :many
SELECT * FROM memories
WHERE scope = 'project' AND shared = 1
ORDER BY pinned DESC, updated_at DESC, id ASC;

-- name: ListMemoriesByAgent :many
SELECT * FROM memories
WHERE scope = 'agent' AND agent_id = $1
ORDER BY pinned DESC, updated_at DESC, id ASC;

-- name: DeleteAgentMemories :exec
DELETE FROM memories WHERE scope = 'agent' AND agent_id = $1;

-- name: DetachProjectMemoriesWithRepos :exec
UPDATE memories
SET project_id = ''
WHERE scope = 'project' AND project_id = $1 AND shared = 1
  AND EXISTS (SELECT 1 FROM memory_repos WHERE memory_id = memories.id);

-- name: DeleteRemainingProjectMemories :exec
DELETE FROM memories WHERE scope = 'project' AND project_id = $1;

-- name: AddMemoryRepo :exec
INSERT INTO memory_repos (memory_id, repo_key)
VALUES ($1, $2)
ON CONFLICT (memory_id, repo_key) DO NOTHING;

-- name: ListMemoryRepos :many
SELECT repo_key FROM memory_repos WHERE memory_id = $1 ORDER BY repo_key ASC;

-- name: DeleteMemoryRepos :exec
DELETE FROM memory_repos WHERE memory_id = $1;
