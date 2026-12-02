-- name: GetChange :one
SELECT * FROM changes WHERE seq = ?;

-- name: CreateChange :one
INSERT INTO changes (
    entity, entity_id, op, row, mutation_id, actor_id
) VALUES (?, ?, ?, ?, ?, ?)
RETURNING seq;

-- name: GetMutation :one
SELECT * FROM mutations WHERE id = ?;

-- name: CreateMutation :exec
INSERT INTO mutations (
    id, result
) VALUES (?, ?);
