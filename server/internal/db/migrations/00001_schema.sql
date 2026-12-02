-- +goose Up
CREATE TABLE actors (
    id TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('human', 'bot')),
    name TEXT NOT NULL,
    deleted_at TEXT
);

CREATE TABLE bots (
    actor_id TEXT PRIMARY KEY NOT NULL REFERENCES actors(id),
    ade TEXT NOT NULL,
    model TEXT,
    effort TEXT,
    role TEXT NOT NULL CHECK (role IN ('worker', 'orchestrator')),
    scope TEXT NOT NULL CHECK (scope IN ('commit', 'deploy')),
    instructions TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT TRUE CHECK (enabled IN (0, 1)),
    deleted_at TEXT
);

CREATE TABLE projects (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    key TEXT NOT NULL UNIQUE CHECK (length(key) BETWEEN 2 AND 5 AND key NOT GLOB '*[^A-Z]*'),
    color TEXT NOT NULL,
    default_branch TEXT NOT NULL DEFAULT 'main',
    finish TEXT NOT NULL DEFAULT 'review' CHECK (finish IN ('review', 'merge', 'deploy')),
    test_cmd TEXT,
    deploy_cmd TEXT,
    push_after_merge BOOLEAN NOT NULL DEFAULT FALSE CHECK (push_after_merge IN (0, 1)),
    github_repo TEXT,
    merge_via TEXT NOT NULL DEFAULT 'local' CHECK (merge_via IN ('local', 'github')),
    merge_method TEXT NOT NULL DEFAULT 'merge' CHECK (merge_method IN ('merge', 'squash')),
    next_number INTEGER NOT NULL DEFAULT 1 CHECK (next_number > 0),
    archived_at TEXT,
    deleted_at TEXT
);

CREATE TABLE runners (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    tool TEXT NOT NULL,
    ades TEXT NOT NULL,
    version TEXT NOT NULL,
    last_seen_at TEXT,
    deleted_at TEXT
);

CREATE TABLE project_repos (
    id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects(id),
    runner_id TEXT NOT NULL REFERENCES runners(id),
    path TEXT NOT NULL,
    deleted_at TEXT,
    UNIQUE (project_id, runner_id)
);

CREATE TABLE issues (
    id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects(id),
    number INTEGER CHECK (number > 0),
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'backlog' CHECK (status IN ('backlog', 'todo', 'in_progress', 'in_review', 'done', 'canceled')),
    priority INTEGER NOT NULL DEFAULT 0 CHECK (priority IN (0, 1, 2, 3, 4)),
    assignee_id TEXT REFERENCES actors(id),
    assign_model TEXT,
    assign_effort TEXT,
    reviewer_id TEXT NOT NULL REFERENCES actors(id),
    parent_id TEXT REFERENCES issues(id),
    created_by TEXT NOT NULL REFERENCES actors(id),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    completed_at TEXT,
    deleted_at TEXT,
    UNIQUE (project_id, number)
);

CREATE TABLE labels (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL,
    color TEXT NOT NULL,
    deleted_at TEXT
);

CREATE TABLE issue_labels (
    id TEXT PRIMARY KEY NOT NULL,
    issue_id TEXT NOT NULL REFERENCES issues(id),
    label_id TEXT NOT NULL REFERENCES labels(id),
    deleted_at TEXT,
    UNIQUE (issue_id, label_id)
);

CREATE TABLE relations (
    id TEXT PRIMARY KEY NOT NULL,
    issue_id TEXT NOT NULL REFERENCES issues(id),
    other_id TEXT NOT NULL REFERENCES issues(id),
    type TEXT NOT NULL CHECK (type IN ('blocks', 'related')),
    deleted_at TEXT
);

CREATE TABLE comments (
    id TEXT PRIMARY KEY NOT NULL,
    issue_id TEXT NOT NULL REFERENCES issues(id),
    author_id TEXT NOT NULL REFERENCES actors(id),
    body TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    edited_at TEXT,
    deleted_at TEXT
);

CREATE TABLE attachments (
    id TEXT PRIMARY KEY NOT NULL,
    issue_id TEXT NOT NULL REFERENCES issues(id),
    comment_id TEXT REFERENCES comments(id),
    filename TEXT NOT NULL,
    mime TEXT NOT NULL,
    size INTEGER NOT NULL,
    width INTEGER,
    height INTEGER,
    deleted_at TEXT
);

CREATE TABLE activities (
    id TEXT PRIMARY KEY NOT NULL,
    issue_id TEXT NOT NULL REFERENCES issues(id),
    actor_id TEXT NOT NULL REFERENCES actors(id),
    type TEXT NOT NULL,
    from_value TEXT,
    to_value TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE TABLE runs (
    id TEXT PRIMARY KEY NOT NULL,
    issue_id TEXT NOT NULL REFERENCES issues(id),
    bot_id TEXT NOT NULL REFERENCES bots(actor_id),
    runner_id TEXT REFERENCES runners(id),
    attempt INTEGER NOT NULL DEFAULT 1 CHECK (attempt > 0),
    state TEXT NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'starting', 'running', 'waiting', 'waiting_children', 'reviewing', 'finishing', 'succeeded', 'failed', 'canceled')),
    tool TEXT,
    ade TEXT NOT NULL,
    model TEXT,
    effort TEXT,
    branch TEXT,
    base_branch TEXT,
    terminal TEXT,
    pr_number INTEGER,
    pr_url TEXT,
    pr_state TEXT,
    checks TEXT,
    summary TEXT,
    error TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    started_at TEXT,
    ended_at TEXT,
    deleted_at TEXT
);

CREATE TABLE run_events (
    id TEXT PRIMARY KEY NOT NULL,
    run_id TEXT NOT NULL REFERENCES runs(id),
    n INTEGER NOT NULL,
    type TEXT NOT NULL,
    body TEXT NOT NULL,
    UNIQUE (run_id, n)
);

CREATE TABLE notices (
    id TEXT PRIMARY KEY NOT NULL,
    type TEXT NOT NULL CHECK (type IN ('review', 'question', 'failed')),
    issue_id TEXT NOT NULL REFERENCES issues(id),
    run_id TEXT REFERENCES runs(id),
    read_at TEXT,
    resolved_at TEXT,
    deleted_at TEXT
);

CREATE TABLE settings (
    key TEXT PRIMARY KEY NOT NULL,
    value TEXT NOT NULL CHECK (json_valid(value)),
    deleted_at TEXT
);

CREATE TABLE api_tokens (
    id TEXT PRIMARY KEY NOT NULL,
    hash BLOB NOT NULL UNIQUE,
    deleted_at TEXT
);

CREATE TABLE sessions (
    id TEXT PRIMARY KEY NOT NULL,
    hash BLOB NOT NULL UNIQUE,
    expires_at TEXT NOT NULL,
    deleted_at TEXT
);

CREATE TABLE push_subscriptions (
    id TEXT PRIMARY KEY NOT NULL,
    hash BLOB NOT NULL UNIQUE,
    deleted_at TEXT
);

CREATE TABLE changes (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    entity TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    op TEXT NOT NULL CHECK (op IN ('put', 'delete')),
    row TEXT NOT NULL CHECK (json_valid(row)),
    mutation_id TEXT,
    actor_id TEXT REFERENCES actors(id),
    at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

CREATE TABLE mutations (
    id TEXT PRIMARY KEY NOT NULL,
    result TEXT NOT NULL CHECK (json_valid(result))
);

-- +goose Down
DROP TABLE mutations;
DROP TABLE changes;
DROP TABLE push_subscriptions;
DROP TABLE sessions;
DROP TABLE api_tokens;
DROP TABLE settings;
DROP TABLE notices;
DROP TABLE run_events;
DROP TABLE runs;
DROP TABLE activities;
DROP TABLE attachments;
DROP TABLE comments;
DROP TABLE relations;
DROP TABLE issue_labels;
DROP TABLE labels;
DROP TABLE issues;
DROP TABLE project_repos;
DROP TABLE runners;
DROP TABLE projects;
DROP TABLE bots;
DROP TABLE actors;
