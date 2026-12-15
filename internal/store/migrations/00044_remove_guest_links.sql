-- +goose Up
DROP TABLE IF EXISTS session_guest_requests;
DROP TABLE IF EXISTS session_guest_links;

-- +goose Down
SELECT 1;
