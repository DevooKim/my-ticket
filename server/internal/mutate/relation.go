package mutate

import (
	"database/sql"
	"errors"
	"fmt"

	"my-ticket/server/internal/db"
)

func (m *mutation) relation(action string, args object) error {
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	var target, kind string
	switch action {
	case "create":
		values, err := args.fields(map[string]field{"issue_id": idField, "other_id": idField, "type": nonempty})
		if err != nil {
			return err
		}
		if err := requireFields(values, "issue_id", "other_id", "type"); err != nil {
			return err
		}
		source := values["issue_id"].(string)
		target, kind = values["other_id"].(string), values["type"].(string)
		if err := m.addRelation(id, source, target, kind); err != nil {
			return err
		}
	case "delete":
		relation, err := m.q.GetRelation(m.ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return rejected("relation not found")
		}
		if err != nil {
			return fmt.Errorf("read relation: %w", err)
		}
		target, kind = relation.OtherID, relation.Type
		// Both ends must be in the account's view (SPEC §13.3).
		for _, issue := range []string{relation.IssueID, relation.OtherID} {
			if _, _, err := m.seeIssue(issue); err != nil {
				return rejected("relation not found")
			}
		}
		if err := m.delete("relations", id, args); err != nil {
			return err
		}
	default:
		return rejected("unknown relation mutation")
	}
	if kind == "blocks" {
		return m.schedule("i.id = ?", target)
	}
	return nil
}

// addRelation validates and inserts a relation; callers reschedule runs afterwards.
func (m *mutation) addRelation(id, source, target, kind string) error {
	if kind != "blocks" && kind != "related" {
		return rejected("relation type must be blocks or related")
	}
	if source == target {
		return rejected("an issue cannot be related to itself")
	}
	for _, issue := range []string{source, target} {
		if _, _, err := m.seeIssue(issue); err != nil {
			return err
		}
	}
	var duplicate bool
	// A related pair has no direction, so either order counts as the same relation.
	err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS(SELECT 1 FROM relations WHERE deleted_at IS NULL AND type = ?1
		AND ((issue_id = ?2 AND other_id = ?3) OR (?1 = 'related' AND issue_id = ?3 AND other_id = ?2)))`,
		kind, source, target).Scan(&duplicate)
	if err != nil {
		return fmt.Errorf("check duplicate relation: %w", err)
	}
	if duplicate {
		return rejected("relation already exists")
	}
	if kind == "blocks" {
		var cycle bool
		// The new edge source -> target closes a loop when target already reaches source through live blocks.
		err := m.tx.QueryRowContext(m.ctx, `WITH RECURSIVE reach(id) AS (
			SELECT ?1 UNION
			SELECT r.other_id FROM relations r JOIN reach ON r.issue_id = reach.id
			JOIN issues i ON i.id = r.other_id AND i.deleted_at IS NULL
			WHERE r.type = 'blocks' AND r.deleted_at IS NULL
		) SELECT EXISTS(SELECT 1 FROM reach WHERE id = ?2)`, target, source).Scan(&cycle)
		if err != nil {
			return fmt.Errorf("check blocking cycle: %w", err)
		}
		if cycle {
			return rejected("blocking relation would create a cycle")
		}
	}
	if err := m.q.CreateRelation(m.ctx, db.CreateRelationParams{ID: id, IssueID: source, OtherID: target, Type: kind}); err != nil {
		return fmt.Errorf("insert relation: %w", err)
	}
	return m.record("relations", id, "put")
}
