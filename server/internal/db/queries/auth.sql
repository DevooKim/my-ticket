-- name: GetAPIToken :one
SELECT * FROM api_tokens WHERE id = ?;

-- name: CreateAPIToken :exec
INSERT INTO api_tokens (
    id, hash
) VALUES (?, ?);

-- name: UpdateAPIToken :exec
UPDATE api_tokens
SET deleted_at = ?
WHERE id = ?;

-- name: GetSession :one
SELECT * FROM sessions WHERE id = ?;

-- name: CreateSession :exec
INSERT INTO sessions (
    id, hash, expires_at
) VALUES (?, ?, ?);

-- name: UpdateSession :exec
UPDATE sessions
SET expires_at = ?,
    deleted_at = ?
WHERE id = ?;

-- name: GetPushSubscription :one
SELECT * FROM push_subscriptions WHERE id = ?;

-- name: CreatePushSubscription :exec
INSERT INTO push_subscriptions (
    id, hash
) VALUES (?, ?);

-- name: UpdatePushSubscription :exec
UPDATE push_subscriptions
SET deleted_at = ?
WHERE id = ?;
