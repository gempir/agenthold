-- name: CreateMemory :exec
INSERT INTO memories (
    id, scope, project_id, agent_id, title, content, tags,
    pinned, shared, source_session_id, created_by, created_by_name,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetMemory :one
SELECT * FROM memories WHERE id = ?;

-- name: UpdateMemory :exec
UPDATE memories SET
    title = ?, content = ?, tags = ?, pinned = ?, shared = ?, updated_at = ?
WHERE id = ?;

-- name: DeleteMemory :exec
DELETE FROM memories WHERE id = ?;

-- name: ListMemoriesByProject :many
SELECT * FROM memories
WHERE scope = 'project' AND project_id = ?
ORDER BY pinned DESC, updated_at DESC, id ASC;

-- name: ListSharedProjectMemoriesByRepoKey :many
SELECT m.* FROM memories m
JOIN memory_repos r ON r.memory_id = m.id
WHERE m.scope = 'project' AND m.shared = 1 AND r.repo_key = ?
ORDER BY m.pinned DESC, m.updated_at DESC, m.id ASC;

-- name: ListAllSharedProjectMemories :many
SELECT * FROM memories
WHERE scope = 'project' AND shared = 1
ORDER BY pinned DESC, updated_at DESC, id ASC;

-- name: ListMemoriesByAgent :many
SELECT * FROM memories
WHERE scope = 'agent' AND agent_id = ?
ORDER BY pinned DESC, updated_at DESC, id ASC;

-- name: DeleteAgentMemories :exec
DELETE FROM memories WHERE scope = 'agent' AND agent_id = ?;

-- name: DetachProjectMemoriesWithRepos :exec
UPDATE memories
SET project_id = ''
WHERE scope = 'project' AND project_id = ? AND shared = 1
  AND EXISTS (SELECT 1 FROM memory_repos WHERE memory_id = memories.id);

-- name: DeleteRemainingProjectMemories :exec
DELETE FROM memories WHERE scope = 'project' AND project_id = ?;

-- name: AddMemoryRepo :exec
INSERT INTO memory_repos (memory_id, repo_key)
VALUES (?, ?)
ON CONFLICT (memory_id, repo_key) DO NOTHING;

-- name: ListMemoryRepos :many
SELECT repo_key FROM memory_repos WHERE memory_id = ? ORDER BY repo_key ASC;

-- name: DeleteMemoryRepos :exec
DELETE FROM memory_repos WHERE memory_id = ?;
