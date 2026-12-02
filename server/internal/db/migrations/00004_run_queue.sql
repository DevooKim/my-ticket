-- +goose Up
CREATE UNIQUE INDEX runs_one_open_per_issue ON runs(issue_id)
WHERE deleted_at IS NULL AND state NOT IN ('succeeded', 'failed', 'canceled');
CREATE INDEX runs_ready ON runs(state, created_at, id) WHERE deleted_at IS NULL;
CREATE INDEX relations_blocking ON relations(other_id, issue_id) WHERE deleted_at IS NULL AND type = 'blocks';

-- +goose Down
DROP INDEX relations_blocking;
DROP INDEX runs_ready;
DROP INDEX runs_one_open_per_issue;
