-- +goose Up
-- Keep enough information to delete volumes even if their node is offline.
CREATE TABLE IF NOT EXISTS retired_sandboxes (
    sandbox_id TEXT NOT NULL,
    node_id TEXT NOT NULL,
    PRIMARY KEY (node_id, sandbox_id)
);

INSERT INTO retired_sandboxes (sandbox_id, node_id)
SELECT COALESCE(NULLIF(s.driver_id, ''), a.id), COALESCE(NULLIF(s.node_id, ''), 'local')
FROM agents a JOIN sandboxes s ON s.agent_id = a.id
WHERE a.kind = 'app'
ON CONFLICT DO NOTHING;

DELETE FROM audit_log WHERE action LIKE 'app.%' OR agent_id IN (SELECT id FROM agents WHERE kind = 'app');
DELETE FROM memories WHERE scope = 'agent' AND agent_id IN (SELECT id FROM agents WHERE kind = 'app');
DELETE FROM agents WHERE kind = 'app';
DROP INDEX agents_owner_app_name;
DROP INDEX agents_created_by_agent;
ALTER TABLE agents DROP COLUMN created_by_agent_id;
ALTER TABLE agents DROP COLUMN kind;

-- +goose Down
-- Retain pending volume cleanup for a subsequent upgrade.
ALTER TABLE agents ADD COLUMN kind TEXT NOT NULL DEFAULT 'agent' CHECK (kind IN ('agent', 'app'));
ALTER TABLE agents ADD COLUMN created_by_agent_id TEXT NOT NULL DEFAULT '';
CREATE INDEX agents_created_by_agent ON agents(created_by_agent_id);
CREATE UNIQUE INDEX agents_owner_app_name ON agents(owner_id, name) WHERE kind = 'app';
