-- +goose Up
-- The user's own AGENTS.md templates for the workspaces of project threads
-- and for threads outside any project; empty = the built-in default.
ALTER TABLE users ADD COLUMN project_guide TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN home_guide TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE users DROP COLUMN home_guide;
ALTER TABLE users DROP COLUMN project_guide;
