-- +goose Up
-- A bot runs on one runner (SPEC §3). Bots that predate this go to the runner
-- registered first (runner IDs are server-made UUIDv7, so the smallest is the
-- oldest). Without a live runner they wait unattached until one is registered.
-- Devices that synced before read the change from the change log.
ALTER TABLE bots ADD COLUMN runner_id TEXT REFERENCES runners(id);

UPDATE bots SET runner_id = (SELECT id FROM runners WHERE deleted_at IS NULL ORDER BY id LIMIT 1)
WHERE deleted_at IS NULL;

INSERT INTO changes (entity, entity_id, op, row)
SELECT 'bots', actor_id, 'put', json_object('actor_id', actor_id, 'ade', ade, 'model', model, 'effort', effort, 'role', role,
    'scope', scope, 'instructions', instructions, 'enabled', json(CASE WHEN enabled THEN 'true' ELSE 'false' END),
    'deleted_at', deleted_at, 'runner_id', runner_id)
FROM bots WHERE runner_id IS NOT NULL ORDER BY actor_id;

-- +goose Down
ALTER TABLE bots DROP COLUMN runner_id;
