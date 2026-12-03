-- +goose Up
-- Runner protocol bookkeeping, not synced (like run_cleanups). A succeeded
-- run whose worktree or branch cleanup failed after the merge stays here
-- until the runner confirms the cleanup it is asked for again (SPEC §8.6).
CREATE TABLE run_leftovers (
    run_id TEXT PRIMARY KEY NOT NULL REFERENCES runs(id),
    reason TEXT NOT NULL,
    created_at TEXT NOT NULL
);

-- +goose Down
DROP TABLE run_leftovers;
