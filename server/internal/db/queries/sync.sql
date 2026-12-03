-- name: GetChange :one
SELECT * FROM changes WHERE seq = ?;

-- name: LatestSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS INTEGER) FROM changes;

-- name: ListChanges :many
SELECT * FROM changes WHERE seq > sqlc.arg(since) ORDER BY seq LIMIT sqlc.arg(page_size);

-- name: CreateChange :one
INSERT INTO changes (
    entity, entity_id, op, row, mutation_id, actor_id, project_id, account_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING seq;

-- name: GetMutation :one
SELECT * FROM mutations WHERE id = ?;

-- name: CreateMutation :exec
INSERT INTO mutations (
    id, result
) VALUES (?, ?);
