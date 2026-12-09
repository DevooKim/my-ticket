package mutate

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"my-ticket/server/internal/ade"
)

func (m *mutation) bot(action string, args object) error {
	if !m.person() {
		return rejected("only the human can manage bots")
	}
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	if action != "create" {
		// An account manages its own bots only (SPEC §13.3).
		var owner sql.NullString
		err := m.tx.QueryRowContext(m.ctx, `SELECT owner_id FROM actors WHERE id = ? AND kind = 'bot' AND deleted_at IS NULL`, id).Scan(&owner)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read bot owner: %w", err)
		}
		if owner.String != m.account {
			return rejected("bot not found")
		}
	}
	if action == "delete" {
		if len(args) != 0 {
			return rejected("unexpected delete arguments")
		}
		if err := m.deleteBot(id); err != nil {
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
		"role": nonempty, "scope": nonempty, "instructions": text, "enabled": boolean, "runner_id": idField, "run_mode": optionalText,
	})
	if err != nil {
		return err
	}
	for _, key := range []string{"model", "effort", "run_mode"} {
		if value, ok := values[key].(string); ok && strings.TrimSpace(value) == "" {
			values[key] = nil
		}
	}
	if err := m.checkRunMode(action, id, values); err != nil {
		return err
	}
	if err := m.placeBot(action, id, values); err != nil {
		return err
	}
	name, rename := values["name"]
	delete(values, "name")
	if rename {
		// Bot names are one per owner: mt and MCP find a bot by name among the account's bots (SPEC §6.2).
		var taken bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM actors WHERE kind = 'bot' AND owner_id = ? AND name = ?
			AND id <> ? AND deleted_at IS NULL)`, m.account, name, id).Scan(&taken); err != nil {
			return fmt.Errorf("check bot name: %w", err)
		}
		if taken {
			return rejected("bot name is already in use")
		}
	}
	if action == "create" {
		if !rename {
			return rejected("missing name")
		}
		if err := requireFields(values, "ade", "role", "scope"); err != nil {
			return err
		}
		if err := m.insert("actors", map[string]any{"id": id, "kind": "bot", "name": name, "owner_id": m.account}); err != nil {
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
		if _, moved := values["runner_id"]; moved {
			if err := m.keepFamiliesTogether(id); err != nil {
				return err
			}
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

// placeBot settles which runner a bot runs on (SPEC §3) and checks that the
// runner has its ADE. A new bot without a runner goes to the runner
// registered first, like the bots the migration placed; with no runner at all
// it waits for one (CreateRunner).
func (m *mutation) placeBot(action, id string, values map[string]any) error {
	runnerValue, moving := values["runner_id"]
	adeValue, changingADE := values["ade"]
	if action == "create" && !moving {
		first, err := m.ids(`SELECT id FROM runners WHERE deleted_at IS NULL AND owner_id = ? ORDER BY id LIMIT 1`, m.account)
		if err != nil {
			return err
		}
		if len(first) == 0 {
			return nil
		}
		runnerValue, moving = first[0], true
		values["runner_id"] = first[0]
	}
	if !moving && !changingADE {
		return nil
	}
	runnerID, _ := runnerValue.(string)
	ade, _ := adeValue.(string)
	if action == "update" {
		bot, err := m.q.GetBot(m.ctx, id)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && bot.DeletedAt.Valid) {
			return rejected("bot not found")
		}
		if err != nil {
			return fmt.Errorf("read bot: %w", err)
		}
		if moving && runnerID != bot.RunnerID.String {
			// A run finishes in the worktree on the machine it started on.
			open, err := m.ids(`SELECT id FROM runs WHERE bot_id = ? AND `+openRun+` LIMIT 1`, id)
			if err != nil {
				return err
			}
			if len(open) > 0 {
				return rejected("cannot move a bot with an open run")
			}
		}
		if !moving {
			runnerID = bot.RunnerID.String
		}
		if !changingADE {
			ade = bot.Ade
		}
	}
	if runnerID == "" {
		return nil
	}
	// A bot runs on its owner's runner only (SPEC §8.4).
	var name, reported string
	var seen sql.NullString
	err := m.tx.QueryRowContext(m.ctx, `SELECT name, ades, last_seen_at FROM runners WHERE id = ? AND owner_id = ? AND deleted_at IS NULL`, runnerID, m.account).
		Scan(&name, &reported, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return rejected("runner not found")
	}
	if err != nil {
		return fmt.Errorf("read bot runner: %w", err)
	}
	var ades []string
	if json.Unmarshal([]byte(reported), &ades) != nil {
		ades = nil
	}
	// A runner that never reported may still be set up; the run fails later if the ADE is missing.
	if seen.Valid && len(ades) > 0 && !slices.Contains(ades, ade) {
		return rejected(fmt.Sprintf("runner has no ADE: %s is not on %s", ade, name))
	}
	return nil
}

// keepFamiliesTogether rejects moving a bot away from the runner of the
// parent or sub-issues of the open issues it is assigned to (SPEC §9).
func (m *mutation) keepFamiliesTogether(bot string) error {
	rows, err := m.tx.QueryContext(m.ctx, `SELECT c.assignee_id, p.assignee_id FROM issues c JOIN issues p ON p.id = c.parent_id
		WHERE (c.assignee_id = ? OR p.assignee_id = ?) AND c.assignee_id IS NOT NULL AND p.assignee_id IS NOT NULL
		AND c.deleted_at IS NULL AND p.deleted_at IS NULL AND c.status NOT IN ('done', 'canceled') AND p.status NOT IN ('done', 'canceled')
		ORDER BY c.id`, bot, bot)
	if err != nil {
		return fmt.Errorf("read the bot's issue families: %w", err)
	}
	var pairs [][2]string
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			rows.Close()
			return fmt.Errorf("scan issue family: %w", err)
		}
		pairs = append(pairs, pair)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate issue families: %w", err)
	}
	for _, pair := range pairs {
		if err := m.sameRunner(pair[0], pair[1]); err != nil {
			return err
		}
	}
	return nil
}

// deleteBot removes a bot, cancels its open runs, and hands its unfinished
// issues back to the bot's owner (SPEC §6.2, §8.4).
func (m *mutation) deleteBot(id string) error {
	var owner sql.NullString
	if err := m.tx.QueryRowContext(m.ctx, `SELECT owner_id FROM actors WHERE id = ?`, id).Scan(&owner); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read bot owner: %w", err)
	}
	if err := m.updateBot(id, map[string]any{"deleted_at": m.now}); err != nil {
		return err
	}
	if err := m.delete("actors", id, nil); err != nil {
		return err
	}
	if err := m.record("bots", id, "delete"); err != nil {
		return err
	}
	if err := m.cancelRuns("bot_id", id); err != nil {
		return err
	}
	if !owner.Valid || owner.String == "" {
		return nil
	}
	issues, err := m.ids(`SELECT id FROM issues WHERE assignee_id = ? AND deleted_at IS NULL AND status NOT IN ('done', 'canceled') ORDER BY id`, id)
	if err != nil {
		return err
	}
	prevActor, prevAccount := m.actor, m.account
	defer func() { m.actor, m.account = prevActor, prevAccount }()
	actor, account := prevActor, prevAccount
	if actor == "" {
		actor = owner.String
	}
	if account == "" {
		account = owner.String
	}
	for _, issueID := range issues {
		m.actor, m.account = actor, account
		if err := m.patchIssue(issueID, map[string]any{"assignee_id": owner.String, "run_by": nil}); err != nil {
			return err
		}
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

// checkRunMode keeps a bot's run mode one its ADE offers (MY-110). Changing the
// ADE without naming a mode drops the old one, which another ADE may not have.
func (m *mutation) checkRunMode(action, id string, values map[string]any) error {
	newADE, changingADE := values["ade"].(string)
	named := false
	var mode string
	if value, ok := values["run_mode"]; ok {
		named = true
		mode, _ = value.(string)
	}
	if !changingADE && !named {
		return nil
	}
	name, stored := newADE, ""
	if action == "update" {
		bot, err := m.q.GetBot(m.ctx, id)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && bot.DeletedAt.Valid) {
			return rejected("bot not found")
		}
		if err != nil {
			return fmt.Errorf("read bot: %w", err)
		}
		if !changingADE {
			name = bot.Ade
		}
		stored = bot.RunMode.String
	}
	if !named {
		mode = stored
		if changingADE {
			values["run_mode"], mode = nil, ""
		}
	}
	if !ade.ValidMode(name, mode) {
		return rejected("run mode is not offered by the ADE")
	}
	return nil
}
