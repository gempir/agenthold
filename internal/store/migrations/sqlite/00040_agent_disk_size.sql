-- +goose Up
ALTER TABLE agents ADD COLUMN disk_gb INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE agents DROP COLUMN disk_gb;
