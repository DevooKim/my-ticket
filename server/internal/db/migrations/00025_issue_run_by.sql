-- +goose Up
-- Who allowed a bot to start on an issue (SPEC §6.1, §6.4 0.3.0 step 3,
-- §8.2 rule 6). Before 0.3.0 every write was the bot owner's own, so each
-- live issue with a bot assigned is filled with that bot's owner: a todo
-- issue starts as it did, and a queued retry or rework of an issue in
-- progress still reaches its runner. Devices learn of the column from the
-- change log.
ALTER TABLE issues ADD COLUMN run_by TEXT REFERENCES actors(id);

UPDATE issues SET run_by = (SELECT a.owner_id FROM actors a WHERE a.id = issues.assignee_id AND a.kind = 'bot')
WHERE deleted_at IS NULL AND assignee_id IN (SELECT id FROM actors WHERE kind = 'bot' AND owner_id IS NOT NULL);

INSERT INTO changes (entity, entity_id, op, row, project_id)
SELECT 'issues', id, 'put',
    json_object('id', id, 'project_id', project_id, 'number', number, 'title', title, 'description', description,
        'status', status, 'priority', priority, 'assignee_id', assignee_id, 'assign_model', assign_model,
        'assign_effort', assign_effort, 'reviewer_id', reviewer_id, 'parent_id', parent_id, 'created_by', created_by,
        'created_at', created_at, 'completed_at', completed_at, 'deleted_at', deleted_at, 'run_by', run_by),
    project_id
FROM issues WHERE run_by IS NOT NULL ORDER BY rowid;

-- +goose Down
ALTER TABLE issues DROP COLUMN run_by;
