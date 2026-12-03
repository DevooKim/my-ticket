-- +goose Up
-- Accounts (SPEC §6.1, §6.4 0.2.0 steps 1, 2, 4 and 7). The one person of a
-- 0.1.0 database becomes the first account and the admin; it has no login yet
-- and no password until the server adopts MT_PASSWORD_HASH at startup.
-- Password and link hashes live in tables that are never synced, because the
-- change log keeps whole rows forever.
ALTER TABLE actors ADD COLUMN login TEXT;
-- The owner of a bot. Disabling an account must stop its bots' tokens, and a
-- new runner takes only its owner's runnerless bots.
ALTER TABLE actors ADD COLUMN owner_id TEXT REFERENCES actors(id);
CREATE UNIQUE INDEX actors_login ON actors(login) WHERE login IS NOT NULL;

CREATE TABLE accounts (
    actor_id TEXT PRIMARY KEY NOT NULL REFERENCES actors(id),
    password_hash TEXT,
    admin BOOLEAN NOT NULL DEFAULT 0,
    disabled_at TEXT,
    resync_seq INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE UNIQUE INDEX accounts_one_admin ON accounts(admin) WHERE admin;

CREATE TABLE account_links (
    id TEXT PRIMARY KEY NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('invite', 'reset')),
    hash BLOB NOT NULL UNIQUE,
    account_id TEXT REFERENCES actors(id),
    created_by TEXT NOT NULL REFERENCES actors(id),
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    used_at TEXT,
    deleted_at TEXT
);

ALTER TABLE sessions ADD COLUMN account_id TEXT REFERENCES actors(id);
ALTER TABLE runners ADD COLUMN owner_id TEXT REFERENCES actors(id);
ALTER TABLE push_subscriptions ADD COLUMN account_id TEXT REFERENCES actors(id);

INSERT INTO accounts (actor_id, admin)
SELECT id, 1 FROM actors WHERE id = '01938240-6c00-7000-8000-000000000001';

-- Browsers stay logged in and subscribed across the upgrade.
UPDATE sessions SET account_id = '01938240-6c00-7000-8000-000000000001';
UPDATE push_subscriptions SET account_id = '01938240-6c00-7000-8000-000000000001';
UPDATE actors SET owner_id = '01938240-6c00-7000-8000-000000000001' WHERE kind = 'bot';
UPDATE runners SET owner_id = '01938240-6c00-7000-8000-000000000001';

-- Devices that synced before read the owners from the change log.
INSERT INTO changes (entity, entity_id, op, row)
SELECT 'actors', id, CASE WHEN deleted_at IS NULL THEN 'put' ELSE 'delete' END,
    json_object('id', id, 'kind', kind, 'name', name, 'deleted_at', deleted_at, 'login', login, 'owner_id', owner_id)
FROM actors WHERE kind = 'bot' ORDER BY id;

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'runners', id, CASE WHEN deleted_at IS NULL THEN 'put' ELSE 'delete' END,
    json_object('id', id, 'name', name, 'tool', tool, 'ades', ades, 'models', models, 'models_at', models_at,
        'version', version, 'last_seen_at', last_seen_at, 'deleted_at', deleted_at, 'owner_id', owner_id)
FROM runners ORDER BY id;

-- +goose Down
ALTER TABLE push_subscriptions DROP COLUMN account_id;
ALTER TABLE runners DROP COLUMN owner_id;
ALTER TABLE sessions DROP COLUMN account_id;
DROP TABLE account_links;
DROP TABLE accounts;
DROP INDEX actors_login;
ALTER TABLE actors DROP COLUMN owner_id;
ALTER TABLE actors DROP COLUMN login;
