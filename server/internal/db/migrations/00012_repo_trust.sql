-- +goose Up
-- ADE trust registration for a project repository (SPEC §8.4). trust_request
-- is the pending request the runner has not answered yet; trust holds the
-- runner's last answer, a JSON list of {ade, result, reason}.
ALTER TABLE project_repos ADD COLUMN trust_request TEXT;
ALTER TABLE project_repos ADD COLUMN trust TEXT;
ALTER TABLE project_repos ADD COLUMN trust_at TEXT;

-- +goose Down
ALTER TABLE project_repos DROP COLUMN trust_at;
ALTER TABLE project_repos DROP COLUMN trust;
ALTER TABLE project_repos DROP COLUMN trust_request;
