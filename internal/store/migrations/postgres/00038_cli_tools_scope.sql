-- +goose Up
-- Add owner_id scope ('' = org-wide, user_id = personal) with per-scope unique slugs,
-- and per-user enable/disable preferences for tools.
ALTER TABLE cli_tools ADD COLUMN owner_id TEXT NOT NULL DEFAULT '';
ALTER TABLE cli_tools DROP CONSTRAINT cli_tools_slug_key;
ALTER TABLE cli_tools ADD CONSTRAINT cli_tools_owner_slug_key UNIQUE (owner_id, slug);
CREATE INDEX cli_tools_owner ON cli_tools(owner_id);

CREATE TABLE user_cli_preferences (
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    cli_tool_id TEXT NOT NULL REFERENCES cli_tools(id) ON DELETE CASCADE,
    enabled     BIGINT NOT NULL DEFAULT 1,
    updated_at  BIGINT NOT NULL,
    PRIMARY KEY (user_id, cli_tool_id)
);

-- +goose Down
DROP TABLE user_cli_preferences;
DROP INDEX cli_tools_owner;
ALTER TABLE cli_tools DROP CONSTRAINT cli_tools_owner_slug_key;
ALTER TABLE cli_tools ADD CONSTRAINT cli_tools_slug_key UNIQUE (slug);
ALTER TABLE cli_tools DROP COLUMN owner_id;
