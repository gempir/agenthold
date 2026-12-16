-- +goose Up
-- Role-based access control. A role is a named set of permissions; a user has
-- any number of roles; teams grant their roles' holders access to the team's
-- agents. The permissions themselves are defined in code (internal/authz).

-- Roles an admin defined, plus the built-in admin and user. The built-in
-- admin always has every permission (it has no role_permissions rows).
CREATE TABLE roles (
    name        TEXT PRIMARY KEY,
    description TEXT NOT NULL DEFAULT '',
    builtin     INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE TABLE role_permissions (
    role       TEXT NOT NULL REFERENCES roles(name) ON DELETE CASCADE,
    permission TEXT NOT NULL,
    PRIMARY KEY (role, permission)
);

-- A user's roles. source: 'config' (sign-in configuration, replaced at every
-- sign-in and server start) or 'manual' (given by an admin). role has no
-- foreign key: configuration and identity providers (Keycloak client roles)
-- may name a role before an admin defines it; it grants nothing until then.
CREATE TABLE user_roles (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    source  TEXT NOT NULL,
    role    TEXT NOT NULL,
    PRIMARY KEY (user_id, source, role)
);
CREATE INDEX user_roles_role ON user_roles(role);

CREATE TABLE teams (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- Holders of role are in the team. access: 'member' (uses the team's agents)
-- or 'maintainer' (controls them like an owner).
CREATE TABLE team_roles (
    team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    role    TEXT NOT NULL REFERENCES roles(name) ON DELETE CASCADE,
    access  TEXT NOT NULL DEFAULT 'member',
    PRIMARY KEY (team_id, role)
);
CREATE INDEX team_roles_role ON team_roles(role);

-- The team an agent belongs to ('' = only its owner's).
ALTER TABLE agents ADD COLUMN team_id TEXT NOT NULL DEFAULT '';
CREATE INDEX agents_team ON agents(team_id);

-- An admin cut the user off: no role grants anything.
ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0;

INSERT INTO roles (name, description, builtin, created_at, updated_at) VALUES
    ('admin', 'Manages the installation. Always has every permission.', 1, 0, 0),
    ('user', 'Uses its own, shared and team agents.', 1, 0, 0);
-- Creating agents is the agents.create permission, which no role but admin
-- has by default: an admin grants it to user or to another role.
INSERT INTO role_permissions (role, permission) VALUES
    ('user', 'access');

INSERT INTO user_roles (user_id, source, role)
    SELECT id, 'config', role FROM users WHERE role IN ('admin', 'user');
INSERT INTO user_roles (user_id, source, role)
    SELECT id, 'manual', role_override FROM users WHERE role_override IN ('admin', 'user');
-- Grants are now additive. A manual demotion of a configured admin
-- must not silently restore administrator access on upgrade or restart.
UPDATE users SET disabled = 1
WHERE role_override = 'disabled' OR (role = 'admin' AND role_override = 'user');

ALTER TABLE users DROP COLUMN role_override;
ALTER TABLE users DROP COLUMN role;

-- +goose Down
ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'disabled';
ALTER TABLE users ADD COLUMN role_override TEXT NOT NULL DEFAULT '';
UPDATE users SET role = 'user' WHERE id IN (SELECT user_id FROM user_roles WHERE source = 'config' AND role = 'user');
UPDATE users SET role = 'admin' WHERE id IN (SELECT user_id FROM user_roles WHERE source = 'config' AND role = 'admin');
UPDATE users SET role_override = 'disabled' WHERE disabled = 1;
ALTER TABLE users DROP COLUMN disabled;
DROP INDEX agents_team;
ALTER TABLE agents DROP COLUMN team_id;
DROP TABLE team_roles;
DROP TABLE teams;
DROP TABLE user_roles;
DROP TABLE role_permissions;
DROP TABLE roles;
