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
		if source == target {
			return rejected("relation must connect two issues")
		}
		for _, issue := range []string{source, target} {
			if err := m.live("issues", issue); err != nil {
				return err
			}
		}
		if err := m.q.CreateRelation(m.ctx, db.CreateRelationParams{ID: id, IssueID: source, OtherID: target, Type: kind}); err != nil {
			return fmt.Errorf("insert relation: %w", err)
		}
		if err := m.record("relations", id, "put"); err != nil {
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
