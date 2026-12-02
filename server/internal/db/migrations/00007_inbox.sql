-- +goose Up
-- Inbox items carry their own text because run events are not synced.
-- in_terminal marks a question that is a dialog in the terminal: only a
-- person at the terminal can answer it, so the inbox offers the attach command.
ALTER TABLE notices ADD COLUMN body TEXT NOT NULL DEFAULT '';
ALTER TABLE notices ADD COLUMN in_terminal BOOLEAN NOT NULL DEFAULT FALSE CHECK (in_terminal IN (0, 1));
ALTER TABLE notices ADD COLUMN created_at TEXT;
CREATE UNIQUE INDEX notices_open ON notices(run_id, type, in_terminal) WHERE resolved_at IS NULL AND deleted_at IS NULL;

-- The change request that started this attempt (issue.rework).
ALTER TABLE runs ADD COLUMN feedback TEXT;

-- +goose Down
ALTER TABLE runs DROP COLUMN feedback;
DROP INDEX notices_open;
ALTER TABLE notices DROP COLUMN created_at;
ALTER TABLE notices DROP COLUMN in_terminal;
ALTER TABLE notices DROP COLUMN body;
