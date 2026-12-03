-- +goose Up
ALTER TABLE api_tokens ADD COLUMN client_name TEXT;

-- +goose Down
ALTER TABLE api_tokens DROP COLUMN client_name;
