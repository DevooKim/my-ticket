-- name: GetActor :one
SELECT * FROM actors WHERE id = ?;

-- name: CreateActor :exec
INSERT INTO actors (
    id, kind, name
) VALUES (?, ?, ?);

-- name: UpdateActor :exec
UPDATE actors
SET kind = ?,
    name = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetBot :one
SELECT * FROM bots WHERE actor_id = ?;

-- name: CreateBot :exec
INSERT INTO bots (
    actor_id, ade, model, effort, role, scope, instructions, enabled
) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateBot :exec
UPDATE bots
SET ade = ?,
    model = ?,
    effort = ?,
    role = ?,
    scope = ?,
    instructions = ?,
    enabled = ?,
    deleted_at = ?
WHERE actor_id = ?;

-- name: GetProject :one
SELECT * FROM projects WHERE id = ?;

-- name: CreateProject :exec
INSERT INTO projects (
    id, name, key, color, default_branch, finish, test_cmd, deploy_cmd, push_after_merge,
    github_repo, merge_via, merge_method
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateProject :exec
UPDATE projects
SET name = ?,
    key = ?,
    color = ?,
    default_branch = ?,
    finish = ?,
    test_cmd = ?,
    deploy_cmd = ?,
    push_after_merge = ?,
    github_repo = ?,
    merge_via = ?,
    merge_method = ?,
    next_number = ?,
    archived_at = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetProjectRepo :one
SELECT * FROM project_repos WHERE id = ?;

-- name: CreateProjectRepo :exec
INSERT INTO project_repos (
    id, project_id, runner_id, path
) VALUES (?, ?, ?, ?);

-- name: UpdateProjectRepo :exec
UPDATE project_repos
SET path = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetIssue :one
SELECT * FROM issues WHERE id = ?;

-- name: CreateIssue :exec
INSERT INTO issues (
    id, project_id, number, title, description, status, priority, assignee_id, assign_model,
    assign_effort, reviewer_id, parent_id, created_by
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateIssue :exec
UPDATE issues
SET project_id = ?,
    number = ?,
    title = ?,
    description = ?,
    status = ?,
    priority = ?,
    assignee_id = ?,
    assign_model = ?,
    assign_effort = ?,
    reviewer_id = ?,
    parent_id = ?,
    completed_at = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetLabel :one
SELECT * FROM labels WHERE id = ?;

-- name: CreateLabel :exec
INSERT INTO labels (
    id, name, color
) VALUES (?, ?, ?);

-- name: UpdateLabel :exec
UPDATE labels
SET name = ?,
    color = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetIssueLabel :one
SELECT * FROM issue_labels WHERE id = ?;

-- name: CreateIssueLabel :exec
INSERT INTO issue_labels (
    id, issue_id, label_id
) VALUES (?, ?, ?);

-- name: UpdateIssueLabel :exec
UPDATE issue_labels
SET deleted_at = ?
WHERE id = ?;

-- name: GetRelation :one
SELECT * FROM relations WHERE id = ?;

-- name: CreateRelation :exec
INSERT INTO relations (
    id, issue_id, other_id, type
) VALUES (?, ?, ?, ?);

-- name: UpdateRelation :exec
UPDATE relations
SET type = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetComment :one
SELECT * FROM comments WHERE id = ?;

-- name: CreateComment :exec
INSERT INTO comments (
    id, issue_id, author_id, body
) VALUES (?, ?, ?, ?);

-- name: UpdateComment :exec
UPDATE comments
SET body = ?,
    edited_at = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetAttachment :one
SELECT * FROM attachments WHERE id = ?;

-- name: CreateAttachment :exec
INSERT INTO attachments (
    id, issue_id, comment_id, filename, mime, size, width, height
) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateAttachment :exec
UPDATE attachments
SET comment_id = ?,
    filename = ?,
    mime = ?,
    size = ?,
    width = ?,
    height = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetActivity :one
SELECT * FROM activities WHERE id = ?;

-- name: CreateActivity :exec
INSERT INTO activities (
    id, issue_id, actor_id, type, from_value, to_value
) VALUES (?, ?, ?, ?, ?, ?);
