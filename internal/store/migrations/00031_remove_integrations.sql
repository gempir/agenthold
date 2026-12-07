-- +goose Up
-- Executor, user secrets, MCP server and skill libraries and organization
-- tools and skills were removed. Organization provider logins stay.
DROP INDEX user_tool_preferences_tool;
DROP TABLE user_tool_preferences;
DROP TABLE org_skills;
DROP TABLE org_tools;
DROP TABLE agent_skills;
DROP TABLE skills;
DROP TABLE agent_mcp_servers;
DROP INDEX mcp_servers_agent;
DROP TABLE mcp_servers;
DROP INDEX agent_secrets_secret;
DROP TABLE agent_secrets;
DROP TABLE secrets;
ALTER TABLE agents DROP COLUMN executor_approval_mode;
ALTER TABLE agents DROP COLUMN executor_enabled;
ALTER TABLE images DROP COLUMN secret_ids;

-- +goose Down
CREATE TABLE secrets (
    id          TEXT PRIMARY KEY,
    owner_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    -- XChaCha20-Poly1305(master key, value, aad = id)
    ciphertext  BLOB NOT NULL,
    -- JSON secrets.Rule
    rule        TEXT NOT NULL,
    -- What the sandbox sees instead of the value.
    placeholder TEXT NOT NULL UNIQUE,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    UNIQUE (owner_id, name)
);

CREATE TABLE agent_secrets (
    agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    secret_id  TEXT NOT NULL REFERENCES secrets(id) ON DELETE CASCADE,
    -- Environment variable that holds the placeholder inside the sandbox ('' for none).
    env_var    TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    PRIMARY KEY (agent_id, secret_id)
);
CREATE INDEX agent_secrets_secret ON agent_secrets(secret_id);

-- MCP servers. agent_id = '' means the owner's library (attached per agent);
-- otherwise the server belongs to that agent alone.
CREATE TABLE mcp_servers (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    agent_id   TEXT NOT NULL DEFAULT '',
    name       TEXT NOT NULL,
    transport  TEXT NOT NULL CHECK (transport IN ('stdio', 'http')),
    command    TEXT NOT NULL DEFAULT '',
    args       TEXT NOT NULL DEFAULT '[]', -- JSON array
    env        TEXT NOT NULL DEFAULT '{}', -- JSON object
    url        TEXT NOT NULL DEFAULT '',
    headers    TEXT NOT NULL DEFAULT '{}', -- JSON object
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (owner_id, agent_id, name)
);
CREATE INDEX mcp_servers_agent ON mcp_servers(agent_id);

CREATE TABLE agent_mcp_servers (
    agent_id  TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    server_id TEXT NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    PRIMARY KEY (agent_id, server_id)
);

-- A user's skills library (Agent Skills: a SKILL.md per skill).
CREATE TABLE skills (
    id          TEXT PRIMARY KEY,
    owner_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL, -- directory name: lowercase letters, digits, dashes
    description TEXT NOT NULL,
    content     TEXT NOT NULL, -- SKILL.md body (without front matter)
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    UNIQUE (owner_id, name)
);

CREATE TABLE agent_skills (
    agent_id TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    skill_id TEXT NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
    PRIMARY KEY (agent_id, skill_id)
);

CREATE TABLE org_tools (
    id                 TEXT PRIMARY KEY,
    slug               TEXT NOT NULL UNIQUE,
    name               TEXT NOT NULL,
    description        TEXT NOT NULL DEFAULT '',
    -- 'mcp_http' | 'mcp_stdio' | 'executor_app'
    kind               TEXT NOT NULL,
    -- 'none' | 'org_shared' | 'user_oauth'
    auth_mode          TEXT NOT NULL DEFAULT 'none',
    config_json        TEXT NOT NULL DEFAULT '{}',
    -- XChaCha20-Poly1305(master key, secret, aad = "org-tool:" + id); NULL when unset.
    encrypted_secret   BLOB,
    secret_hosts_json  TEXT NOT NULL DEFAULT '[]',
    enabled_by_default INTEGER NOT NULL DEFAULT 1,
    allowed_roles_json TEXT NOT NULL DEFAULT '["admin","user"]',
    created_by         TEXT,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
);

CREATE TABLE org_skills (
    id                 TEXT PRIMARY KEY,
    name               TEXT NOT NULL UNIQUE,
    description        TEXT NOT NULL,
    content            TEXT NOT NULL,
    enabled_by_default INTEGER NOT NULL DEFAULT 1,
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL
);

CREATE TABLE user_tool_preferences (
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    org_tool_id TEXT NOT NULL REFERENCES org_tools(id) ON DELETE CASCADE,
    enabled     INTEGER NOT NULL DEFAULT 1,
    PRIMARY KEY (user_id, org_tool_id)
);

CREATE INDEX user_tool_preferences_tool ON user_tool_preferences(org_tool_id);
ALTER TABLE images ADD COLUMN secret_ids TEXT NOT NULL DEFAULT '[]';
ALTER TABLE agents ADD COLUMN executor_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN executor_approval_mode TEXT NOT NULL DEFAULT 'model';
