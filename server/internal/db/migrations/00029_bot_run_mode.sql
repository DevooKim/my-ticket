-- +goose Up
-- How freely a bot's agent runs (MY-110): one of the modes its ADE offers, or NULL for the ADE's default.
ALTER TABLE bots ADD COLUMN run_mode TEXT;

-- +goose Down
ALTER TABLE bots DROP COLUMN run_mode;
