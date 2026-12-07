-- +goose Up
-- The harnesses installed on an agent. A thread picks any of them; the agent's
-- own harness column is only the default for new threads.
CREATE TABLE agent_harnesses (
    agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    harness    TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    PRIMARY KEY (agent_id, harness)
);
INSERT INTO agent_harnesses (agent_id, harness, created_at)
SELECT id, harness, created_at FROM agents WHERE kind = 'agent' AND harness != '';

-- +goose Down
DROP TABLE agent_harnesses;
