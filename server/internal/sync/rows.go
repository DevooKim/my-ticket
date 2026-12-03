package sync

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"my-ticket/server/internal/db"
)

func tables() []string {
	return []string{"actors", "bots", "projects", "project_repos", "issues", "labels", "issue_labels", "relations", "comments", "attachments", "activities", "runs", "notices", "runners", "settings"}
}

func rowQuery(entity string) (query, key string, err error) {
	for _, table := range tables() {
		if table != entity {
			continue
		}
		switch entity {
		case "runners":
			return "SELECT id, name, tool, ades, models, models_at, version, last_seen_at, deleted_at, owner_id FROM runners", "id", nil
		case "bots":
			return "SELECT * FROM bots", "actor_id", nil
		case "settings":
			return "SELECT * FROM settings", "key", nil
		default:
			return "SELECT * FROM " + table, "id", nil
		}
	}
	return "", "", fmt.Errorf("not a synchronized entity: %q", entity)
}

// Querier is the read side shared by *sql.DB and *sql.Tx.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func readRows(ctx context.Context, tx *sql.Tx, entity string, id *string) ([]json.RawMessage, error) {
	query, key, err := rowQuery(entity)
	if err != nil {
		return nil, err
	}
	var args []any
	if id != nil {
		query += " WHERE " + key + " = ?"
		args = append(args, *id)
	}
	rows, err := queryRows(ctx, tx, entity, query, args...)
	if err != nil {
		return nil, err
	}
	result := make([]json.RawMessage, 0, len(rows))
	for _, row := range rows {
		data, err := json.Marshal(row)
		if err != nil {
			return nil, fmt.Errorf("encode %s: %w", entity, err)
		}
		result = append(result, data)
	}
	return result, nil
}

// queryRows runs query and returns each row as a column map, with the same value
// conversions as the rows written to the change log, so a row read here encodes
// exactly like its sync counterpart.
func queryRows(ctx context.Context, q Querier, entity, query string, args ...any) ([]map[string]any, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", entity, err)
	}
	defer rows.Close()
	columns, err := rows.ColumnTypes()
	if err != nil {
		return nil, fmt.Errorf("read %s columns: %w", entity, err)
	}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	result := []map[string]any{}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, fmt.Errorf("scan %s: %w", entity, err)
		}
		row := make(map[string]any, len(columns))
		for i, col := range columns {
			value := values[i]
			if entity == "settings" && col.Name() == "value" {
				value = json.RawMessage(value.(string))
			} else if col.DatabaseTypeName() == "BOOLEAN" {
				if n, ok := value.(int64); ok {
					value = n != 0
				}
			}
			row[col.Name()] = value
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate %s: %w", entity, err)
	}
	return result, nil
}

// Record takes the post-write image in the caller's transaction.
func Record(ctx context.Context, tx *sql.Tx, entity, id, op, mutationID, actorID string) (int64, error) {
	rows, err := readRows(ctx, tx, entity, &id)
	if err != nil {
		return 0, err
	}
	if len(rows) != 1 {
		return 0, fmt.Errorf("record %s %s: %w", entity, id, sql.ErrNoRows)
	}
	seq, err := db.New(tx).CreateChange(ctx, db.CreateChangeParams{
		Entity: entity, EntityID: id, Op: op, Row: string(rows[0]),
		MutationID: sql.NullString{String: mutationID, Valid: mutationID != ""},
		ActorID:    sql.NullString{String: actorID, Valid: actorID != ""},
	})
	if err != nil {
		return 0, fmt.Errorf("append %s change: %w", entity, err)
	}
	return seq, nil
}
