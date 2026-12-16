-- name: ListRoles :many
SELECT * FROM roles ORDER BY builtin DESC, name;

-- name: GetRole :one
SELECT * FROM roles WHERE name = $1;

-- name: CreateRole :exec
INSERT INTO roles (name, description, builtin, created_at, updated_at) VALUES ($1, $2, 0, $3, $4);

-- name: UpdateRole :exec
UPDATE roles SET description = $1, updated_at = $2 WHERE name = $3;

-- name: DeleteRole :execrows
DELETE FROM roles WHERE name = $1 AND builtin = 0;

-- name: ListRolePermissions :many
SELECT * FROM role_permissions ORDER BY role, permission;

-- name: AddRolePermission :exec
INSERT INTO role_permissions (role, permission) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: ClearRolePermissions :exec
DELETE FROM role_permissions WHERE role = $1;

-- name: CountRoleHolders :many
-- How many users hold each role (any source), for the roles list.
SELECT role, CAST(COUNT(DISTINCT user_id) AS BIGINT) AS users FROM user_roles GROUP BY role;

-- name: ListUserRoles :many
SELECT * FROM user_roles WHERE user_id = $1 ORDER BY source, role;

-- name: ListAllUserRoles :many
SELECT * FROM user_roles ORDER BY user_id, source, role;

-- name: AddUserRole :exec
INSERT INTO user_roles (user_id, source, role) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: ClearUserRoles :exec
DELETE FROM user_roles WHERE user_id = $1 AND source = $2;

-- name: DeleteManualRoleGrants :exec
-- A deleted role's manual grants go with it; configured ones stay, so that
-- a role defined again applies to whom the identity provider gives it.
DELETE FROM user_roles WHERE role = $1 AND source = 'manual';

-- name: UserPermissions :many
-- The permissions of the roles a user holds, for roles that exist. The
-- built-in admin role has every permission, which the caller adds.
SELECT DISTINCT user_roles.role, CAST(COALESCE(role_permissions.permission, '') AS TEXT) AS permission
FROM user_roles
JOIN roles ON roles.name = user_roles.role
LEFT JOIN role_permissions ON role_permissions.role = user_roles.role
WHERE user_roles.user_id = $1;

-- name: SetUserDisabled :exec
UPDATE users SET disabled = $1, updated_at = $2 WHERE id = $3;

-- name: ListTeams :many
SELECT * FROM teams ORDER BY name, id;

-- name: GetTeam :one
SELECT * FROM teams WHERE id = $1;

-- name: CreateTeam :exec
INSERT INTO teams (id, name, description, created_at, updated_at) VALUES ($1, $2, $3, $4, $5);

-- name: UpdateTeam :exec
UPDATE teams SET name = $1, description = $2, updated_at = $3 WHERE id = $4;

-- name: DeleteTeam :execrows
DELETE FROM teams WHERE id = $1;

-- name: ListTeamRoles :many
SELECT * FROM team_roles ORDER BY team_id, role;

-- name: AddTeamRole :exec
INSERT INTO team_roles (team_id, role, access) VALUES ($1, $2, $3);

-- name: ClearTeamRoles :exec
DELETE FROM team_roles WHERE team_id = $1;

-- name: CountTeamAgents :many
SELECT team_id, CAST(COUNT(*) AS BIGINT) AS agents FROM agents WHERE team_id != '' GROUP BY team_id;

-- name: UnassignTeamAgents :exec
-- A deleted team's agents stay with their owners.
UPDATE agents SET team_id = '' WHERE team_id = $1;

-- name: UserTeams :many
-- The teams a user is in through its roles, with the highest access any of
-- them gives ('maintainer' sorts after 'member').
SELECT teams.id, teams.name, teams.description, CAST(MAX(team_roles.access) AS TEXT) AS access
FROM teams
JOIN team_roles ON team_roles.team_id = teams.id
JOIN user_roles ON user_roles.role = team_roles.role
WHERE user_roles.user_id = $1
GROUP BY teams.id, teams.name, teams.description
ORDER BY teams.name, teams.id;

-- name: UserTeamAccess :one
-- A user's access to one team: '' when it is not in it.
SELECT CAST(COALESCE(MAX(team_roles.access), '') AS TEXT) AS access
FROM team_roles
JOIN user_roles ON user_roles.role = team_roles.role
WHERE team_roles.team_id = $1 AND user_roles.user_id = $2;

-- name: SetAgentTeam :exec
UPDATE agents SET team_id = $1, updated_at = $2 WHERE id = $3;
