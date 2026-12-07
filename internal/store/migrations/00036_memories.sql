-- +goose Up
-- Project and agent memories indexed into @MEMORY.md and managed via MCP tools and UI.
-- Project memories with shared = 1 are shared across all users and agents working on the
-- same project or any project pointing to the same normalized repository key (memory_repos).
CREATE TABLE memories (
    id                TEXT PRIMARY KEY,
    scope             TEXT NOT NULL,
    project_id        TEXT NOT NULL DEFAULT '',
    agent_id          TEXT NOT NULL DEFAULT '',
    title             TEXT NOT NULL,
    content           TEXT NOT NULL,
    tags              TEXT NOT NULL DEFAULT '',
    pinned            INTEGER NOT NULL DEFAULT 0,
    shared            INTEGER NOT NULL DEFAULT 1,
    source_session_id TEXT NOT NULL DEFAULT '',
    created_by        TEXT NOT NULL DEFAULT '',
    created_by_name   TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);
CREATE INDEX memories_project ON memories(scope, project_id, pinned DESC, updated_at DESC);
CREATE INDEX memories_agent ON memories(scope, agent_id, pinned DESC, updated_at DESC);
CREATE INDEX memories_shared ON memories(scope, shared, pinned DESC, updated_at DESC);

-- Normalized git repository keys associated with a project memory so users with
-- separate project records pointing to the same repository automatically share memories.
CREATE TABLE memory_repos (
    memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    repo_key  TEXT NOT NULL,
    PRIMARY KEY (memory_id, repo_key)
);
CREATE INDEX memory_repos_key ON memory_repos(repo_key);

-- +goose Down
DROP INDEX memory_repos_key;
DROP TABLE memory_repos;
DROP INDEX memories_shared;
DROP INDEX memories_agent;
DROP INDEX memories_project;
DROP TABLE memories;
