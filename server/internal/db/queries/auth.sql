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

-- name: UpsertPushSubscription :exec
INSERT INTO push_subscriptions (
    id, hash, endpoint, p256dh, auth, created_at, account_id
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(account_id, hash) DO UPDATE SET p256dh = excluded.p256dh, auth = excluded.auth;

-- name: ListPushSubscriptions :many
SELECT * FROM push_subscriptions WHERE account_id = ? ORDER BY id;

-- name: DeletePushSubscription :exec
DELETE FROM push_subscriptions WHERE account_id = ? AND hash = ?;

-- name: DeleteExpiredPushSubscription :exec
DELETE FROM push_subscriptions WHERE hash = ?;
