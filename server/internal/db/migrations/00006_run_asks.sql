-- +goose Up
-- Runner protocol bookkeeping. Clients never read these, so they are not synced.
-- An ask stays open until its answer reaches the terminal; only then may the
-- run leave `waiting`. A terminal dialog has no row, so the terminal itself
-- ends that wait.
CREATE TABLE run_asks (
    event_id TEXT PRIMARY KEY NOT NULL REFERENCES run_events(id),
    run_id TEXT NOT NULL REFERENCES runs(id),
    answer_id TEXT REFERENCES run_events(id),
    delivered_at TEXT
);
CREATE INDEX run_asks_open ON run_asks(run_id) WHERE delivered_at IS NULL;

-- The idle reminder goes out once; the next idle without mt done fails the run.
CREATE TABLE run_nudges (
    run_id TEXT PRIMARY KEY NOT NULL REFERENCES runs(id),
    sent_at TEXT NOT NULL
);

-- +goose Down
DROP TABLE run_nudges;
DROP INDEX run_asks_open;
DROP TABLE run_asks;
