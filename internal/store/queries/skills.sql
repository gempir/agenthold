-- name: ListSkills :many
SELECT * FROM skills ORDER BY name ASC, slug ASC;

-- name: ListEnabledSkills :many
SELECT * FROM skills WHERE enabled = 1 ORDER BY name ASC, slug ASC;

-- name: GetSkill :one
SELECT * FROM skills WHERE id = ?;

-- name: GetSkillBySlug :one
SELECT * FROM skills WHERE slug = ?;

-- name: CreateSkill :exec
INSERT INTO skills (
    id, slug, name, description, content, files_json,
    source_type, source_repo, source_ref, source_path, source_skill_id, source_url,
    enabled, created_by, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateSkill :exec
UPDATE skills SET
    slug = ?, name = ?, description = ?, content = ?, files_json = ?,
    source_type = ?, source_repo = ?, source_ref = ?, source_path = ?, source_skill_id = ?, source_url = ?,
    enabled = ?, updated_at = ?
WHERE id = ?;

-- name: DeleteSkill :execrows
DELETE FROM skills WHERE id = ?;

-- name: ListAgentSkills :many
SELECT * FROM agent_skills WHERE agent_id = ? ORDER BY name ASC, slug ASC;

-- name: ListEnabledAgentSkills :many
SELECT * FROM agent_skills WHERE agent_id = ? AND enabled = 1 ORDER BY name ASC, slug ASC;

-- name: GetAgentSkill :one
SELECT * FROM agent_skills WHERE id = ? AND agent_id = ?;

-- name: GetAgentSkillBySlug :one
SELECT * FROM agent_skills WHERE agent_id = ? AND slug = ?;

-- name: CreateAgentSkill :exec
INSERT INTO agent_skills (
    id, agent_id, slug, name, description, content, files_json,
    source_type, source_repo, source_ref, source_path, source_skill_id, source_url,
    enabled, created_by, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateAgentSkill :exec
UPDATE agent_skills SET
    slug = ?, name = ?, description = ?, content = ?, files_json = ?,
    source_type = ?, source_repo = ?, source_ref = ?, source_path = ?, source_skill_id = ?, source_url = ?,
    enabled = ?, updated_at = ?
WHERE id = ? AND agent_id = ?;

-- name: DeleteAgentSkill :execrows
DELETE FROM agent_skills WHERE id = ? AND agent_id = ?;
