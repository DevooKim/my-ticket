-- +goose Up
-- Sending a push needs the endpoint and keys themselves, so they are stored as
-- the browser gave them (SPEC §6.1). The table is never synced and no response
-- carries these columns. A dead subscription is deleted, not marked.
DROP TABLE push_subscriptions;
CREATE TABLE push_subscriptions (
    id TEXT PRIMARY KEY NOT NULL,
    hash BLOB NOT NULL UNIQUE,
    endpoint TEXT NOT NULL,
    p256dh TEXT NOT NULL,
    auth TEXT NOT NULL,
    created_at TEXT NOT NULL
);

-- +goose Down
DROP TABLE push_subscriptions;
CREATE TABLE push_subscriptions (
    id TEXT PRIMARY KEY NOT NULL,
    hash BLOB NOT NULL UNIQUE,
    deleted_at TEXT
);
