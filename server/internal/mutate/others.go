package mutate

import (
	"database/sql"
	"errors"
	"fmt"

	"my-ticket/server/internal/access"
	"my-ticket/server/internal/db"
)

// A bot works on its owner's machine with broad rights, so only its owner's
// actions start it (SPEC §8.2 "봇 주인의 행동으로만", §13.5). issues.run_by
// keeps the account that allowed the start; the start rule reads it, so a
// later recheck (a blocker done, a runner back, a bot switched on) starts
// only what the bot's owner allowed.

// requester is the account a write acts for: the requester, or the owner of
// the bot a runner or agent write acts as.
func (m *mutation) requester() (string, error) {
	if m.account != "" {
		return m.account, nil
	}
	return access.Account(m.ctx, m.tx, m.actor)
}

// botOwner is the owner of the bot an actor is, or "" for a person.
func (m *mutation) botOwner(actor sql.NullString) (string, error) {
	if !actor.Valid {
		return "", nil
	}
	var owner sql.NullString
	err := m.tx.QueryRowContext(m.ctx, `SELECT owner_id FROM actors WHERE id = ? AND kind = 'bot'`, actor.String).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read bot owner: %w", err)
	}
	return owner.String, nil
}

// runBy sets or clears issues.run_by for an issue.create or issue.update
// (SPEC §8.2). The bot's owner allows a start by leaving their own bot on a
// todo issue: sending status todo (the "실행" button sends it again) or
// assigning their bot to a todo issue. Anyone else who changes what the bot
// reads or how it runs takes the allowance back. The owner's other edits
// leave it as it is.
func (m *mutation) runBy(values map[string]any, old *db.Issue) error {
	requester, err := m.requester()
	if err != nil {
		return err
	}
	var before db.Issue
	if old != nil {
		before = *old
	}
	assignee := patchedString(values, "assignee_id", before.AssigneeID)
	status := before.Status
	if value, ok := values["status"].(string); ok {
		status = value
	}
	if old == nil && status == "" {
		status = "backlog"
	}
	owner, err := m.botOwner(assignee)
	if err != nil {
		return err
	}
	sent := old == nil || values["status"] == "todo"
	if _, ok := values["assignee_id"].(string); ok {
		sent = true
	}
	if owner != "" && owner == requester && status == "todo" && sent {
		values["run_by"] = requester
		return nil
	}
	if old == nil || !old.RunBy.Valid {
		return nil
	}
	moved := assignee != old.AssigneeID
	if moved || (owner != requester && m.editsRun(values, old)) {
		values["run_by"] = nil
	}
	return nil
}

// editsRun reports whether an update changes what the bot reads or how it
// runs: the title, description and status it starts from, and the model
// and effort chosen for it (SPEC §8.2).
func (m *mutation) editsRun(values map[string]any, old *db.Issue) bool {
	for field, before := range map[string]sql.NullString{
		"title": stringValue(old.Title), "description": stringValue(old.Description), "status": stringValue(old.Status),
		"assign_model": old.AssignModel, "assign_effort": old.AssignEffort,
	} {
		if _, ok := values[field]; ok && patchedString(values, field, before) != before {
			return true
		}
	}
	return false
}

// othersRun guards an issue's open runs against an issue.update: nobody may
// change the assignee while finishing, only the bot's owner may change the
// assignee or shelve an issue with an open run (§8.2, §13.3), and an edit by
// someone else that takes back the start allowance cancels a run its runner
// has not taken yet (§8.2). A run the runner took goes on.
func (m *mutation) othersRun(old *db.Issue, values map[string]any) error {
	rows, err := m.tx.QueryContext(m.ctx, `SELECT r.id, r.state, r.state = 'queued' OR (r.state = 'starting' AND r.runner_id IS NULL), a.owner_id
		FROM runs r JOIN actors a ON a.id = r.bot_id WHERE r.issue_id = ? AND r.`+openRun+` ORDER BY r.id`, old.ID)
	if err != nil {
		return fmt.Errorf("read open runs: %w", err)
	}
	type open struct {
		id     string
		state  string
		waits  bool
		person sql.NullString
	}
	var runs []open
	for rows.Next() {
		var r open
		if err := rows.Scan(&r.id, &r.state, &r.waits, &r.person); err != nil {
			rows.Close()
			return fmt.Errorf("scan open run: %w", err)
		}
		runs = append(runs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate open runs: %w", err)
	}
	status, _ := values["status"].(string)
	reassigned := patchedString(values, "assignee_id", old.AssigneeID) != old.AssigneeID
	shelves := status != old.Status && (status == "backlog" || status == "canceled")
	edits := m.editsRun(values, old)
	for _, run := range runs {
		if reassigned && run.state == "finishing" {
			return rejected("cannot change the assignee while finishing")
		}
		if run.person.String == m.account {
			continue
		}
		if reassigned {
			return rejected("only the bot's owner can change the assignee during a run")
		}
		if shelves {
			return rejected("only the bot's owner can stop its run")
		}
		if edits && run.waits {
			if err := m.cancelNews(run.id); err != nil {
				return err
			}
			if err := m.changeRunState(run.id, "canceled"); err != nil {
				return err
			}
		}
	}
	return nil
}

// allowRun records that the requester, the bot's owner, started the next
// attempt of an issue (run.retry, issue.rework, approval; SPEC §8.2).
func (m *mutation) allowRun(issue string) error {
	requester, err := m.requester()
	if err != nil {
		return err
	}
	var runBy sql.NullString
	var owner sql.NullString
	if err := m.tx.QueryRowContext(m.ctx, `SELECT i.run_by, a.owner_id FROM issues i LEFT JOIN actors a ON a.id = i.assignee_id AND a.kind = 'bot'
		WHERE i.id = ?`, issue).Scan(&runBy, &owner); err != nil {
		return fmt.Errorf("read start allowance: %w", err)
	}
	if !owner.Valid || owner.String != requester || runBy.String == requester {
		return nil
	}
	if err := m.update("issues", issue, map[string]any{"run_by": requester}); err != nil {
		return err
	}
	return m.record("issues", issue, "put")
}

// botReviewer keeps the reviewer of a bot's issue with the bot's owner
// (SPEC §6.2): assigning a bot makes its owner the reviewer, and while it is
// assigned nobody else reviews, except the owner's own bot on a sub-issue it
// made. The reviewer approves, answers and asks for rework, all of which
// reach the bot's machine.
func (m *mutation) botReviewer(values map[string]any, old *db.Issue, named bool) error {
	assignee := patchedString(values, "assignee_id", sql.NullString{})
	if old != nil {
		assignee = patchedString(values, "assignee_id", old.AssigneeID)
	}
	if !assignee.Valid {
		return nil
	}
	var kind string
	var owner sql.NullString
	if err := m.tx.QueryRowContext(m.ctx, `SELECT kind, owner_id FROM actors WHERE id = ?`, assignee.String).Scan(&kind, &owner); err != nil {
		return fmt.Errorf("read assignee: %w", err)
	}
	if kind != "bot" || !owner.Valid {
		return nil
	}
	reviewer, _ := values["reviewer_id"].(string)
	if reviewer == "" && old != nil {
		reviewer = old.ReviewerID
	}
	account, err := access.Account(m.ctx, m.tx, reviewer)
	if err != nil {
		return err
	}
	if account == owner.String {
		return nil
	}
	if named {
		return rejected("the bot's owner reviews its issues")
	}
	values["reviewer_id"] = owner.String
	return nil
}
