-- +goose Up
-- Runner protocol bookkeeping, not synced (like run_asks). A bot with scope
-- `deploy` merges by itself once its review is approved (SPEC §8.6): the run
-- goes back to running, "승인됨" is typed into its terminal, and its next
-- mt done goes on to finishing. The row survives a runner reconnect until the
-- approval has reached the terminal.
CREATE TABLE run_approvals (
    run_id TEXT PRIMARY KEY NOT NULL REFERENCES runs(id),
    approved_at TEXT NOT NULL,
    delivered_at TEXT
);

-- +goose Down
DROP TABLE run_approvals;
