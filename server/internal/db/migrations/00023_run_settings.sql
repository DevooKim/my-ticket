-- +goose Up
-- Run settings (SPEC §6.1, §6.4 0.3.0 step 1). What the runner does after a
-- bot finishes is set by each member for their own runners, so the four
-- columns move from the project to a row of its owner, and devices learn of
-- both rows from the change log. Deleted projects get no row: nothing runs
-- in them.
CREATE TEMP TABLE run_settings_now AS SELECT CAST(unixepoch('subsec') * 1000 AS INTEGER) AS ms;

CREATE TABLE run_settings (
    id TEXT PRIMARY KEY NOT NULL,
    project_id TEXT NOT NULL REFERENCES projects(id),
    account_id TEXT NOT NULL REFERENCES actors(id),
    finish TEXT NOT NULL DEFAULT 'review' CHECK (finish IN ('review', 'merge', 'deploy')),
    test_cmd TEXT,
    deploy_cmd TEXT,
    push_after_merge BOOLEAN NOT NULL DEFAULT FALSE CHECK (push_after_merge IN (0, 1)),
    deleted_at TEXT,
    UNIQUE (project_id, account_id)
);

INSERT INTO run_settings (id, project_id, account_id, finish, test_cmd, deploy_cmd, push_after_merge)
SELECT printf('%08x-%04x-7%03x-%04x-%012x', (n.ms >> 16) & 0xffffffff, n.ms & 0xffff, random() & 0xfff,
        (random() & 0x3fff) | 0x8000, random() & 0xffffffffffff), p.id, p.owner_id, p.finish, p.test_cmd, p.deploy_cmd, p.push_after_merge
FROM projects p, run_settings_now n WHERE p.deleted_at IS NULL AND p.owner_id IS NOT NULL ORDER BY p.id;

INSERT INTO changes (entity, entity_id, op, row, account_id)
SELECT 'run_settings', id, 'put',
    json_object('id', id, 'project_id', project_id, 'account_id', account_id, 'finish', finish, 'test_cmd', test_cmd,
        'deploy_cmd', deploy_cmd, 'push_after_merge', json(CASE WHEN push_after_merge THEN 'true' ELSE 'false' END), 'deleted_at', deleted_at),
    account_id
FROM run_settings ORDER BY id;

ALTER TABLE projects DROP COLUMN finish;
ALTER TABLE projects DROP COLUMN test_cmd;
ALTER TABLE projects DROP COLUMN deploy_cmd;
ALTER TABLE projects DROP COLUMN push_after_merge;

-- Devices replace their project rows with ones that no longer carry the moved columns.
INSERT INTO changes (entity, entity_id, op, row, project_id)
SELECT 'projects', id, CASE WHEN deleted_at IS NULL THEN 'put' ELSE 'delete' END,
    json_object('id', id, 'name', name, 'key', key, 'color', color, 'default_branch', default_branch,
        'github_repo', github_repo, 'merge_via', merge_via, 'merge_method', merge_method, 'next_number', next_number,
        'archived_at', archived_at, 'deleted_at', deleted_at, 'owner_id', owner_id),
    id
FROM projects ORDER BY id;

DROP TABLE run_settings_now;

-- +goose Down
ALTER TABLE projects ADD COLUMN finish TEXT NOT NULL DEFAULT 'review' CHECK (finish IN ('review', 'merge', 'deploy'));
ALTER TABLE projects ADD COLUMN test_cmd TEXT;
ALTER TABLE projects ADD COLUMN deploy_cmd TEXT;
ALTER TABLE projects ADD COLUMN push_after_merge BOOLEAN NOT NULL DEFAULT FALSE CHECK (push_after_merge IN (0, 1));
UPDATE projects SET (finish, test_cmd, deploy_cmd, push_after_merge) = (
    SELECT rs.finish, rs.test_cmd, rs.deploy_cmd, rs.push_after_merge FROM run_settings rs
    WHERE rs.project_id = projects.id AND rs.account_id = projects.owner_id AND rs.deleted_at IS NULL)
WHERE EXISTS (SELECT 1 FROM run_settings rs WHERE rs.project_id = projects.id AND rs.account_id = projects.owner_id AND rs.deleted_at IS NULL);
DROP TABLE run_settings;
