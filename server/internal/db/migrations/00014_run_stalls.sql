-- +goose Up
-- Runner protocol bookkeeping, not synced (like run_news). An orchestrator
-- waiting for sub-issues that nobody runs hears which ones they are (SPEC §9).
-- report is what it was told, news_id the news that told it, asked_at when
-- the person was asked after it stopped again on the same report.
CREATE TABLE run_stalls (
    run_id TEXT PRIMARY KEY NOT NULL REFERENCES runs(id),
    report TEXT NOT NULL,
    news_id TEXT NOT NULL,
    asked_at TEXT
);

-- +goose Down
DROP TABLE run_stalls;
