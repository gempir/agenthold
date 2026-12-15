-- +goose Up
ALTER TABLE schedules ADD COLUMN steps_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE webhooks ADD COLUMN steps_json TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE webhooks DROP COLUMN steps_json;
ALTER TABLE schedules DROP COLUMN steps_json;
