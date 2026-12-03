-- +goose Up
-- Cancel notice (SPEC §6.1, §11): notifies a bot's owner when another account
-- cancels its run.
CREATE TABLE notices_v3 (
    id TEXT PRIMARY KEY NOT NULL,
    type TEXT NOT NULL CHECK (type IN ('review', 'question', 'failed', 'assigned', 'mention', 'added', 'canceled')),
    issue_id TEXT REFERENCES issues(id),
    run_id TEXT REFERENCES runs(id),
    read_at TEXT,
    resolved_at TEXT,
    deleted_at TEXT,
    body TEXT NOT NULL DEFAULT '',
    in_terminal BOOLEAN NOT NULL DEFAULT FALSE CHECK (in_terminal IN (0, 1)),
    created_at TEXT,
    account_id TEXT REFERENCES actors(id),
    actor_id TEXT REFERENCES actors(id),
    project_id TEXT REFERENCES projects(id)
);

INSERT INTO notices_v3 (id, type, issue_id, run_id, read_at, resolved_at, deleted_at, body, in_terminal, created_at, account_id, actor_id, project_id)
SELECT id, type, issue_id, run_id, read_at, resolved_at, deleted_at, body, in_terminal, created_at, account_id, actor_id, project_id
FROM notices;

DROP TABLE notices;
ALTER TABLE notices_v3 RENAME TO notices;

CREATE UNIQUE INDEX notices_open ON notices(run_id, type, in_terminal) WHERE resolved_at IS NULL AND deleted_at IS NULL;
CREATE INDEX notices_account ON notices(account_id) WHERE resolved_at IS NULL AND deleted_at IS NULL;

-- +goose Down
CREATE TABLE notices_v2 (
    id TEXT PRIMARY KEY NOT NULL,
    type TEXT NOT NULL CHECK (type IN ('review', 'question', 'failed', 'assigned', 'mention', 'added')),
    issue_id TEXT REFERENCES issues(id),
    run_id TEXT REFERENCES runs(id),
    read_at TEXT,
    resolved_at TEXT,
    deleted_at TEXT,
    body TEXT NOT NULL DEFAULT '',
    in_terminal BOOLEAN NOT NULL DEFAULT FALSE CHECK (in_terminal IN (0, 1)),
    created_at TEXT,
    account_id TEXT REFERENCES actors(id),
    actor_id TEXT REFERENCES actors(id),
    project_id TEXT REFERENCES projects(id)
);

INSERT INTO notices_v2 (id, type, issue_id, run_id, read_at, resolved_at, deleted_at, body, in_terminal, created_at, account_id, actor_id, project_id)
SELECT id, type, issue_id, run_id, read_at, resolved_at, deleted_at, body, in_terminal, created_at, account_id, actor_id, project_id
FROM notices
WHERE type != 'canceled';

DROP TABLE notices;
ALTER TABLE notices_v2 RENAME TO notices;

CREATE UNIQUE INDEX notices_open ON notices(run_id, type, in_terminal) WHERE resolved_at IS NULL AND deleted_at IS NULL;
CREATE INDEX notices_account ON notices(account_id) WHERE resolved_at IS NULL AND deleted_at IS NULL;
