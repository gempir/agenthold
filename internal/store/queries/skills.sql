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
