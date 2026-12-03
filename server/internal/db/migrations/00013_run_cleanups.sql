-- +goose Up
-- Runner protocol bookkeeping, not synced (like run_approvals). A canceled
-- run's terminal is removed at once; a failed run's stays readable until its
-- issue is closed or tried again (SPEC §8.6). The server asks the runner to
-- remove it until the runner confirms, across reconnects.
CREATE TABLE run_cleanups (
    run_id TEXT PRIMARY KEY NOT NULL REFERENCES runs(id),
    removed_at TEXT NOT NULL
);

-- +goose Down
DROP TABLE run_cleanups;
