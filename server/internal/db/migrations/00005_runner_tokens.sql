-- +goose Up
ALTER TABLE runners ADD COLUMN token_hash BLOB;
CREATE UNIQUE INDEX runners_token_hash ON runners(token_hash) WHERE token_hash IS NOT NULL;
ALTER TABLE api_tokens ADD COLUMN run_id TEXT REFERENCES runs(id);
CREATE INDEX api_tokens_run ON api_tokens(run_id) WHERE run_id IS NOT NULL;

-- +goose Down
DROP INDEX api_tokens_run;
ALTER TABLE api_tokens DROP COLUMN run_id;
DROP INDEX runners_token_hash;
ALTER TABLE runners DROP COLUMN token_hash;
