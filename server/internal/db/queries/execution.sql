-- name: GetRun :one
SELECT * FROM runs WHERE id = ?;

-- name: CreateRun :exec
INSERT INTO runs (
    id, issue_id, bot_id, runner_id, attempt, state, tool, ade, model, effort, branch,
    base_branch
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateRun :exec
UPDATE runs
SET runner_id = ?,
    attempt = ?,
    state = ?,
    tool = ?,
    ade = ?,
    model = ?,
    effort = ?,
    branch = ?,
    base_branch = ?,
    terminal = ?,
    pr_number = ?,
    pr_url = ?,
    pr_state = ?,
    checks = ?,
    summary = ?,
    error = ?,
    started_at = ?,
    ended_at = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetRunEvent :one
SELECT * FROM run_events WHERE id = ?;

-- name: CreateRunEvent :exec
INSERT INTO run_events (
    id, run_id, n, type, body
) VALUES (?, ?, ?, ?, ?);

-- name: GetNotice :one
SELECT * FROM notices WHERE id = ?;

-- name: CreateNotice :exec
INSERT INTO notices (
    id, type, issue_id, run_id, body, in_terminal, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: UpdateNotice :exec
UPDATE notices
SET read_at = ?,
    resolved_at = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetRunner :one
SELECT * FROM runners WHERE id = ?;

-- name: CreateRunner :exec
INSERT INTO runners (
    id, name, tool, ades, version, last_seen_at
) VALUES (?, ?, ?, ?, ?, ?);

-- name: UpdateRunner :exec
UPDATE runners
SET name = ?,
    tool = ?,
    ades = ?,
    version = ?,
    last_seen_at = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetSetting :one
SELECT * FROM settings WHERE key = ?;

-- name: CreateSetting :exec
INSERT INTO settings (
    key, value
) VALUES (?, ?);

-- name: UpdateSetting :exec
UPDATE settings
SET value = ?,
    deleted_at = ?
WHERE key = ?;
