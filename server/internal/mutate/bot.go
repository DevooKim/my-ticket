package mutate

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

func (m *mutation) bot(action string, args object) error {
	if m.actor != SeedActorID {
		return rejected("only the human can manage bots")
	}
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	if action == "delete" {
		if len(args) != 0 {
			return rejected("unexpected delete arguments")
		}
		if err := m.updateBot(id, map[string]any{"deleted_at": m.now}); err != nil {
			return err
		}
		if err := m.delete("actors", id, args); err != nil {
			return err
		}
		if err := m.record("bots", id, "delete"); err != nil {
			return err
		}
		if err := m.cancelRuns("bot_id", id); err != nil {
			return err
		}
		return m.promote()
	}
	var fields object
	switch action {
	case "create":
		fields = args
	case "update":
		if len(args) != 1 || json.Unmarshal(args["patch"], &fields) != nil || len(fields) == 0 {
			return rejected("patch must be a nonempty object")
		}
	default:
		return rejected("unknown bot mutation")
	}
	values, err := fields.fields(map[string]field{
		"name": nonempty, "ade": nonempty, "model": optionalText, "effort": optionalText,
		"role": nonempty, "scope": nonempty, "instructions": text, "enabled": boolean,
	})
	if err != nil {
		return err
	}
	for _, key := range []string{"model", "effort"} {
		if value, ok := values[key].(string); ok && strings.TrimSpace(value) == "" {
			values[key] = nil
		}
	}
	name, rename := values["name"]
	delete(values, "name")
	if action == "create" {
		if !rename {
			return rejected("missing name")
		}
		if err := requireFields(values, "ade", "role", "scope"); err != nil {
			return err
		}
		if err := m.insert("actors", map[string]any{"id": id, "kind": "bot", "name": name}); err != nil {
			return err
		}
		values["actor_id"] = id
		if err := m.insert("bots", values); err != nil {
			return err
		}
	} else {
		if err := m.updateBot(id, values); err != nil {
			return err
		}
		if rename {
			if err := m.update("actors", id, map[string]any{"name": name}); err != nil {
				return err
			}
		}
	}
	if rename {
		if err := m.record("actors", id, "put"); err != nil {
			return err
		}
	}
	if err := m.record("bots", id, "put"); err != nil {
		return err
	}
	if values["enabled"] == true {
		return m.schedule("i.assignee_id = ?", id)
	}
	return nil
}

func (m *mutation) updateBot(id string, values map[string]any) error {
	bot, err := m.q.GetBot(m.ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && bot.DeletedAt.Valid) {
		return rejected("bot not found")
	}
	if err != nil {
		return fmt.Errorf("read bot: %w", err)
	}
	return m.updateKey("bots", "actor_id", id, values)
}
