-- name: ListRoles :many
SELECT * FROM roles ORDER BY builtin DESC, name;

-- name: GetRole :one
SELECT * FROM roles WHERE name = ?;

-- name: CreateRole :exec
INSERT INTO roles (name, description, builtin, created_at, updated_at) VALUES (?, ?, 0, ?, ?);

-- name: UpdateRole :exec
UPDATE roles SET description = ?, updated_at = ? WHERE name = ?;

-- name: DeleteRole :execrows
DELETE FROM roles WHERE name = ? AND builtin = 0;

-- name: ListRolePermissions :many
SELECT * FROM role_permissions ORDER BY role, permission;

-- name: AddRolePermission :exec
INSERT INTO role_permissions (role, permission) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: ClearRolePermissions :exec
DELETE FROM role_permissions WHERE role = ?;

-- name: CountRoleHolders :many
-- How many users hold each role (any source), for the roles list.
SELECT role, CAST(COUNT(DISTINCT user_id) AS INTEGER) AS users FROM user_roles GROUP BY role;

-- name: ListUserRoles :many
SELECT * FROM user_roles WHERE user_id = ? ORDER BY source, role;

-- name: ListAllUserRoles :many
SELECT * FROM user_roles ORDER BY user_id, source, role;

-- name: AddUserRole :exec
INSERT INTO user_roles (user_id, source, role) VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: ClearUserRoles :exec
DELETE FROM user_roles WHERE user_id = ? AND source = ?;

-- name: DeleteManualRoleGrants :exec
-- A deleted role's manual grants go with it; configured ones stay, so that
-- a role defined again applies to whom the identity provider gives it.
DELETE FROM user_roles WHERE role = ? AND source = 'manual';

-- name: UserPermissions :many
-- The permissions of the roles a user holds, for roles that exist. The
-- built-in admin role has every permission, which the caller adds.
SELECT DISTINCT user_roles.role, CAST(COALESCE(role_permissions.permission, '') AS TEXT) AS permission
FROM user_roles
JOIN roles ON roles.name = user_roles.role
LEFT JOIN role_permissions ON role_permissions.role = user_roles.role
WHERE user_roles.user_id = ?;

-- name: SetUserDisabled :exec
UPDATE users SET disabled = ?, updated_at = ? WHERE id = ?;

-- name: ListTeams :many
SELECT * FROM teams ORDER BY name, id;

-- name: GetTeam :one
SELECT * FROM teams WHERE id = ?;

-- name: CreateTeam :exec
INSERT INTO teams (id, name, description, created_at, updated_at) VALUES (?, ?, ?, ?, ?);

-- name: UpdateTeam :exec
UPDATE teams SET name = ?, description = ?, updated_at = ? WHERE id = ?;

-- name: DeleteTeam :execrows
DELETE FROM teams WHERE id = ?;

-- name: ListTeamRoles :many
SELECT * FROM team_roles ORDER BY team_id, role;

-- name: AddTeamRole :exec
INSERT INTO team_roles (team_id, role, access) VALUES (?, ?, ?);

-- name: ClearTeamRoles :exec
DELETE FROM team_roles WHERE team_id = ?;

-- name: CountTeamAgents :many
SELECT team_id, CAST(COUNT(*) AS INTEGER) AS agents FROM agents WHERE team_id != '' GROUP BY team_id;

-- name: UnassignTeamAgents :exec
-- A deleted team's agents stay with their owners as personal agents.
UPDATE agents SET kind = 'personal', team_id = '' WHERE team_id = ?;

-- name: ListAgentsByTeam :many
SELECT * FROM agents WHERE team_id = ? ORDER BY name, id;

-- name: UserTeams :many
-- The teams a user is in through its roles, with the highest access any of
-- them gives ('maintainer' sorts before 'member').
SELECT teams.id, teams.name, teams.description, CAST(MIN(team_roles.access) AS TEXT) AS access
FROM teams
JOIN team_roles ON team_roles.team_id = teams.id
JOIN user_roles ON user_roles.role = team_roles.role
WHERE user_roles.user_id = ?
GROUP BY teams.id, teams.name, teams.description
ORDER BY teams.name, teams.id;

-- name: UserTeamAccess :one
-- A user's access to one team: '' when it is not in it.
SELECT CAST(COALESCE(MIN(team_roles.access), '') AS TEXT) AS access
FROM team_roles
JOIN user_roles ON user_roles.role = team_roles.role
WHERE team_roles.team_id = ? AND user_roles.user_id = ?;

-- name: ListTeamUsers :many
-- The users in a team through their roles.
SELECT * FROM users
WHERE id IN (
    SELECT user_roles.user_id FROM user_roles
    JOIN team_roles ON team_roles.role = user_roles.role
    WHERE team_roles.team_id = ?)
ORDER BY name, id;

-- name: SetAgentTeam :exec
-- Keeps kind, team_id and login_user_id consistent: team agents never keep a
-- personal login binding.
UPDATE agents
SET kind = CASE WHEN sqlc.arg(team_id) != '' THEN 'team' ELSE 'personal' END,
    team_id = sqlc.arg(team_id),
    login_user_id = CASE WHEN sqlc.arg(team_id) != '' THEN '' ELSE login_user_id END,
    updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id);
