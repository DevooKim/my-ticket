package mutate

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type object map[string]json.RawMessage

type field int

const (
	text field = iota + 1
	nonempty
	optionalText
	idField
	optionalID
	boolean
	integer
)

func fieldValue(name string, raw json.RawMessage, kind field) (any, error) {
	invalid := rejected("invalid " + name)
	if string(raw) == "null" {
		if kind == optionalText || kind == optionalID {
			return nil, nil
		}
		return nil, invalid
	}
	switch kind {
	case text, nonempty, optionalText, idField, optionalID:
		var value string
		if json.Unmarshal(raw, &value) != nil || (kind == nonempty && strings.TrimSpace(value) == "") ||
			((kind == idField || kind == optionalID) && !isID(value)) {
			return nil, invalid
		}
		return value, nil
	case boolean:
		var value bool
		if json.Unmarshal(raw, &value) == nil {
			return value, nil
		}
	case integer:
		var value int64
		if json.Unmarshal(raw, &value) == nil {
			return value, nil
		}
	}
	return nil, invalid
}

func (o object) fields(allowed map[string]field) (map[string]any, error) {
	values := make(map[string]any, len(o))
	for _, name := range sortedKeys(o) {
		kind, ok := allowed[name]
		if !ok {
			return nil, rejected("unexpected field: " + name)
		}
		value, err := fieldValue(name, o[name], kind)
		if err != nil {
			return nil, err
		}
		values[name] = value
	}
	return values, nil
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func (o object) takeID(name string) (string, error) {
	value, err := fieldValue(name, o[name], idField)
	if err != nil {
		return "", err
	}
	delete(o, name)
	return value.(string), nil
}

func requireFields(values map[string]any, names ...string) error {
	for _, name := range names {
		if _, ok := values[name]; !ok {
			return rejected("missing " + name)
		}
	}
	return nil
}

func (m *mutation) live(table string, value any) error {
	if value == nil {
		return nil
	}
	var found int
	err := m.tx.QueryRowContext(m.ctx, "SELECT 1 FROM "+table+" WHERE id = ? AND deleted_at IS NULL", value).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return rejected("row not found in " + table)
	}
	if err != nil {
		return fmt.Errorf("look up %s: %w", table, err)
	}
	return nil
}

// Only server-owned identifiers reach these statements; user values are bound.
func (m *mutation) insert(table string, values map[string]any) error {
	columns := sortedKeys(values)
	args := make([]any, 0, len(columns))
	for _, col := range columns {
		args = append(args, values[col])
	}
	_, err := m.tx.ExecContext(m.ctx, "INSERT INTO "+table+" ("+strings.Join(columns, ", ")+") VALUES ("+
		strings.Repeat("?, ", len(columns)-1)+"?)", args...)
	if err != nil {
		return fmt.Errorf("insert %s: %w", table, err)
	}
	return nil
}

func (m *mutation) update(table, id string, values map[string]any) error {
	return m.updateKey(table, "id", id, values)
}

func (m *mutation) updateKey(table, key, id string, values map[string]any) error {
	if len(values) == 0 {
		return nil
	}
	columns := sortedKeys(values)
	args := make([]any, 0, len(columns)+1)
	for i, col := range columns {
		args = append(args, values[col])
		columns[i] = col + " = ?"
	}
	result, err := m.tx.ExecContext(m.ctx, "UPDATE "+table+" SET "+strings.Join(columns, ", ")+" WHERE "+key+" = ? AND deleted_at IS NULL", append(args, id)...)
	if err != nil {
		return fmt.Errorf("update %s: %w", table, err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated %s: %w", table, err)
	}
	if count == 0 {
		return rejected("row not found in " + table)
	}
	return nil
}
