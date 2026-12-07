-- +goose Up
DROP TABLE IF EXISTS slack_code_channels;
DROP TABLE IF EXISTS slack_channel_agents;
DROP TABLE IF EXISTS slack_threads;
DROP TABLE IF EXISTS slack_link_codes;
DROP TABLE IF EXISTS slack_users;
DROP TABLE IF EXISTS slack_installation;

-- +goose Down
SELECT 1;
