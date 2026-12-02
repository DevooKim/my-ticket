-- +goose Up
ALTER TABLE api_tokens ADD COLUMN actor_id TEXT REFERENCES actors(id);

-- +goose Down
ALTER TABLE api_tokens DROP COLUMN actor_id;
