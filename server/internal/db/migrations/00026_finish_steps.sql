-- +goose Up
-- Finish steps (SPEC §6.1, §6.4 0.4.0 step 1). The finish mode becomes one
-- switch, approve, and a step runs when its command is set. Each run keeps
-- doing what it did: a command the old mode never ran is dropped. One case
-- kept its deploy: in a review project that merges locally, a scope `deploy`
-- bot deploys after the approval, so the command stays for accounts with
-- such a bot. Devices replace their rows from the change log.
ALTER TABLE run_settings ADD COLUMN approve BOOLEAN NOT NULL DEFAULT TRUE CHECK (approve IN (0, 1));

UPDATE run_settings SET approve = (finish = 'review');

UPDATE run_settings SET deploy_cmd = NULL
WHERE deploy_cmd IS NOT NULL AND (finish = 'merge' OR (finish = 'review' AND NOT (
    EXISTS (SELECT 1 FROM projects p WHERE p.id = run_settings.project_id AND p.merge_via = 'local')
    AND EXISTS (SELECT 1 FROM bots b JOIN actors a ON a.id = b.actor_id
        WHERE a.owner_id = run_settings.account_id AND b.scope = 'deploy' AND b.enabled AND b.deleted_at IS NULL AND a.deleted_at IS NULL))));

ALTER TABLE run_settings DROP COLUMN finish;

INSERT INTO changes (entity, entity_id, op, row, account_id)
SELECT 'run_settings', id, CASE WHEN deleted_at IS NULL THEN 'put' ELSE 'delete' END,
    json_object('id', id, 'project_id', project_id, 'account_id', account_id, 'test_cmd', test_cmd, 'deploy_cmd', deploy_cmd,
        'push_after_merge', json(CASE WHEN push_after_merge THEN 'true' ELSE 'false' END), 'deleted_at', deleted_at,
        'approve', json(CASE WHEN approve THEN 'true' ELSE 'false' END)),
    account_id
FROM run_settings ORDER BY id;

-- The default branch as the runner last found it in this repository: which
-- branch it looked for, and whether it was there (SPEC §8.4).
ALTER TABLE project_repos ADD COLUMN branch_checked TEXT;
ALTER TABLE project_repos ADD COLUMN branch_found BOOLEAN CHECK (branch_found IN (0, 1));

-- +goose Down
ALTER TABLE project_repos DROP COLUMN branch_found;
ALTER TABLE project_repos DROP COLUMN branch_checked;
ALTER TABLE run_settings ADD COLUMN finish TEXT NOT NULL DEFAULT 'review' CHECK (finish IN ('review', 'merge', 'deploy'));
UPDATE run_settings SET finish = CASE WHEN approve THEN 'review' WHEN deploy_cmd IS NOT NULL THEN 'deploy' ELSE 'merge' END;
ALTER TABLE run_settings DROP COLUMN approve;
