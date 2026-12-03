-- +goose Up
-- Owners (SPEC §6.1, §6.4 0.2.0 steps 3, 5, 6, 8 and 9). Everything a 0.1.0
-- database holds belongs to the first account. Changed rows go to the change
-- log so devices that synced before read them.
--
-- New rows need canonical UUIDv7 IDs (mutations refuse any other kind), so
-- `uuid7` below is spelled out where it is used: 48 bits of milliseconds,
-- version 7, 12 random bits, the RFC 4122 variant and 62 random bits.

CREATE TEMP TABLE migration_now AS SELECT strftime('%Y-%m-%dT%H:%M:%fZ', 'now') AS at,
    CAST(unixepoch('subsec') * 1000 AS INTEGER) AS ms,
    (SELECT actor_id FROM accounts WHERE admin) AS first_account;

-- Step 3: projects and their one owner row.
ALTER TABLE projects ADD COLUMN owner_id TEXT REFERENCES actors(id);
UPDATE projects SET owner_id = (SELECT first_account FROM migration_now);

CREATE TABLE project_members (
    id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects(id),
    actor_id TEXT NOT NULL REFERENCES actors(id),
    role TEXT NOT NULL CHECK (role IN ('owner', 'member')),
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    deleted_at TEXT,
    UNIQUE (project_id, actor_id)
);
CREATE INDEX project_members_actor ON project_members(actor_id) WHERE deleted_at IS NULL;

INSERT INTO project_members (id, project_id, actor_id, role, created_at)
SELECT printf('%08x-%04x-7%03x-%04x-%012x', (n.ms >> 16) & 0xffffffff, n.ms & 0xffff, random() & 0xfff,
        (random() & 0x3fff) | 0x8000, random() & 0xffffffffffff), p.id, p.owner_id, 'owner', n.at
FROM projects p, migration_now n ORDER BY p.id;

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'projects', id, CASE WHEN deleted_at IS NULL THEN 'put' ELSE 'delete' END,
    json_object('id', id, 'name', name, 'key', key, 'color', color, 'default_branch', default_branch, 'finish', finish,
        'test_cmd', test_cmd, 'deploy_cmd', deploy_cmd, 'push_after_merge', json(CASE WHEN push_after_merge THEN 'true' ELSE 'false' END),
        'github_repo', github_repo, 'merge_via', merge_via, 'merge_method', merge_method, 'next_number', next_number,
        'archived_at', archived_at, 'deleted_at', deleted_at, 'owner_id', owner_id)
FROM projects ORDER BY id;

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'project_members', id, 'put',
    json_object('id', id, 'project_id', project_id, 'actor_id', actor_id, 'role', role, 'created_at', created_at, 'deleted_at', deleted_at)
FROM project_members ORDER BY id;

-- Step 5: the inbox is the first account's.
ALTER TABLE notices ADD COLUMN account_id TEXT REFERENCES actors(id);
UPDATE notices SET account_id = (SELECT first_account FROM migration_now);
CREATE INDEX notices_account ON notices(account_id) WHERE resolved_at IS NULL AND deleted_at IS NULL;

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'notices', id, CASE WHEN deleted_at IS NULL THEN 'put' ELSE 'delete' END,
    json_object('id', id, 'type', type, 'issue_id', issue_id, 'run_id', run_id, 'read_at', read_at, 'resolved_at', resolved_at,
        'deleted_at', deleted_at, 'body', body, 'in_terminal', json(CASE WHEN in_terminal THEN 'true' ELSE 'false' END),
        'created_at', created_at, 'account_id', account_id)
FROM notices ORDER BY id;

-- Step 6: settings are found by id like every synced row, one set per account.
CREATE TABLE settings_by_account (
    id TEXT PRIMARY KEY NOT NULL,
    account_id TEXT NOT NULL REFERENCES actors(id),
    key TEXT NOT NULL,
    value TEXT NOT NULL CHECK (json_valid(value)),
    deleted_at TEXT,
    UNIQUE (account_id, key)
);
INSERT INTO settings_by_account (id, account_id, key, value, deleted_at)
SELECT printf('%08x-%04x-7%03x-%04x-%012x', (n.ms >> 16) & 0xffffffff, n.ms & 0xffff, random() & 0xfff,
        (random() & 0x3fff) | 0x8000, random() & 0xffffffffffff), n.first_account, s.key, s.value, s.deleted_at
FROM settings s, migration_now n ORDER BY s.key;

-- Devices kept the old rows under their key; this deletes them there.
INSERT INTO changes (entity, entity_id, op, row)
SELECT 'settings', s.key, 'delete',
    json_object('id', s.key, 'account_id', n.first_account, 'key', s.key, 'value', json(s.value), 'deleted_at', n.at)
FROM settings s, migration_now n ORDER BY s.key;

DROP TABLE settings;
ALTER TABLE settings_by_account RENAME TO settings;

-- Accounts made by invitation before this had no max_running of their own.
INSERT INTO settings (id, account_id, key, value)
SELECT printf('%08x-%04x-7%03x-%04x-%012x', (n.ms >> 16) & 0xffffffff, n.ms & 0xffff, random() & 0xfff,
        (random() & 0x3fff) | 0x8000, random() & 0xffffffffffff), a.actor_id, 'max_running', '2'
FROM accounts a, migration_now n
WHERE NOT EXISTS (SELECT 1 FROM settings s WHERE s.account_id = a.actor_id AND s.key = 'max_running')
ORDER BY a.actor_id;

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'settings', id, CASE WHEN deleted_at IS NULL THEN 'put' ELSE 'delete' END,
    json_object('id', id, 'account_id', account_id, 'key', key, 'value', json(value), 'deleted_at', deleted_at)
FROM settings ORDER BY id;

-- A browser has one push endpoint, shared by the accounts signed in on it.
-- Rows written after 00020 without an account were the first account's.
CREATE TABLE push_subscriptions_by_account (
    id TEXT PRIMARY KEY NOT NULL,
    hash BLOB NOT NULL,
    endpoint TEXT NOT NULL,
    p256dh TEXT NOT NULL,
    auth TEXT NOT NULL,
    created_at TEXT NOT NULL,
    account_id TEXT NOT NULL REFERENCES actors(id),
    UNIQUE (account_id, hash)
);
INSERT INTO push_subscriptions_by_account (id, hash, endpoint, p256dh, auth, created_at, account_id)
SELECT p.id, p.hash, p.endpoint, p.p256dh, p.auth, p.created_at, COALESCE(p.account_id, n.first_account)
FROM push_subscriptions p, migration_now n;
DROP TABLE push_subscriptions;
ALTER TABLE push_subscriptions_by_account RENAME TO push_subscriptions;

-- Step 9: labels belong to a project. A label is copied into every project
-- whose issues carry it, and those issues move to the copy. A label no issue
-- carries is copied into every project of the first account; with no project
-- it is only deleted. The old rows are deleted.
ALTER TABLE labels ADD COLUMN project_id TEXT REFERENCES projects(id);

CREATE TEMP TABLE label_copies (
    old_id TEXT NOT NULL,
    project_id TEXT NOT NULL,
    new_id TEXT,
    PRIMARY KEY (old_id, project_id)
);
INSERT INTO label_copies (old_id, project_id)
SELECT DISTINCT l.id, i.project_id FROM labels l
JOIN issue_labels il ON il.label_id = l.id AND il.deleted_at IS NULL
JOIN issues i ON i.id = il.issue_id
WHERE l.deleted_at IS NULL;
INSERT INTO label_copies (old_id, project_id)
SELECT l.id, p.id FROM labels l, projects p, migration_now n
WHERE l.deleted_at IS NULL AND p.deleted_at IS NULL AND p.owner_id = n.first_account
AND NOT EXISTS (SELECT 1 FROM issue_labels il WHERE il.label_id = l.id AND il.deleted_at IS NULL);
-- random() stays outside the subquery: SQLite runs an uncorrelated subquery once.
UPDATE label_copies SET new_id = printf('%08x-%04x-7%03x-%04x-%012x', ((SELECT ms FROM migration_now) >> 16) & 0xffffffff,
    (SELECT ms FROM migration_now) & 0xffff, random() & 0xfff, (random() & 0x3fff) | 0x8000, random() & 0xffffffffffff);

CREATE TEMP TABLE old_labels AS SELECT id FROM labels WHERE deleted_at IS NULL;

INSERT INTO labels (id, name, color, project_id)
SELECT c.new_id, l.name, l.color, c.project_id FROM label_copies c JOIN labels l ON l.id = c.old_id ORDER BY c.new_id;

CREATE TEMP TABLE moved_issue_labels AS
SELECT il.id, c.new_id FROM issue_labels il JOIN issues i ON i.id = il.issue_id
JOIN label_copies c ON c.old_id = il.label_id AND c.project_id = i.project_id
WHERE il.deleted_at IS NULL;
UPDATE issue_labels SET label_id = (SELECT m.new_id FROM moved_issue_labels m WHERE m.id = issue_labels.id)
WHERE id IN (SELECT id FROM moved_issue_labels);

UPDATE labels SET deleted_at = (SELECT at FROM migration_now) WHERE id IN (SELECT id FROM old_labels);

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'labels', l.id, CASE WHEN l.deleted_at IS NULL THEN 'put' ELSE 'delete' END,
    json_object('id', l.id, 'name', l.name, 'color', l.color, 'deleted_at', l.deleted_at, 'project_id', l.project_id)
FROM labels l WHERE l.id IN (SELECT id FROM old_labels) OR l.id IN (SELECT new_id FROM label_copies)
ORDER BY l.deleted_at IS NULL, l.id;

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'issue_labels', il.id, 'put', json_object('id', il.id, 'issue_id', il.issue_id, 'label_id', il.label_id, 'deleted_at', il.deleted_at)
FROM issue_labels il WHERE il.id IN (SELECT id FROM moved_issue_labels) ORDER BY il.id;

DROP TABLE moved_issue_labels;
DROP TABLE old_labels;
DROP TABLE label_copies;
DROP TABLE migration_now;

-- +goose Down
-- Labels stay copied per project; only the column goes.
ALTER TABLE labels DROP COLUMN project_id;

CREATE TABLE push_subscriptions_one (
    id TEXT PRIMARY KEY NOT NULL,
    hash BLOB NOT NULL UNIQUE,
    endpoint TEXT NOT NULL,
    p256dh TEXT NOT NULL,
    auth TEXT NOT NULL,
    created_at TEXT NOT NULL,
    account_id TEXT REFERENCES actors(id)
);
INSERT OR IGNORE INTO push_subscriptions_one (id, hash, endpoint, p256dh, auth, created_at, account_id)
SELECT id, hash, endpoint, p256dh, auth, created_at, account_id FROM push_subscriptions ORDER BY account_id <> (SELECT actor_id FROM accounts WHERE admin), id;
DROP TABLE push_subscriptions;
ALTER TABLE push_subscriptions_one RENAME TO push_subscriptions;

CREATE TABLE settings_by_key (
    key TEXT PRIMARY KEY NOT NULL,
    value TEXT NOT NULL CHECK (json_valid(value)),
    deleted_at TEXT
);
INSERT INTO settings_by_key (key, value, deleted_at)
SELECT key, value, deleted_at FROM settings WHERE account_id = (SELECT actor_id FROM accounts WHERE admin);
DROP TABLE settings;
ALTER TABLE settings_by_key RENAME TO settings;

DROP INDEX notices_account;
ALTER TABLE notices DROP COLUMN account_id;
DROP TABLE project_members;
ALTER TABLE projects DROP COLUMN owner_id;
