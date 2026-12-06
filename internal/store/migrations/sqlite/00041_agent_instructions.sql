-- +goose Up
ALTER TABLE agents ADD COLUMN instructions TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE agents DROP COLUMN instructions;
