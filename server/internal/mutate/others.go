package mutate

import (
	"database/sql"
	"fmt"

	"my-ticket/server/internal/access"
	"my-ticket/server/internal/db"
)

// A bot works on its owner's machine with broad rights, so only its owner's
// actions start it (SPEC §8.2, §13.5). Until issues.run_by (MY-91) records
// who allowed a start, these checks keep other members from starting or
// stopping someone else's bot.

// othersRun guards an issue's open runs against an issue.update from someone
// other than the bot's owner: only the bot's owner and the project's owner
// stop a run by changing the assignee or shelving the issue (§13.3), and an
// edit of what the bot reads cancels a run its runner has not taken yet.
func (m *mutation) othersRun(old *db.Issue, values map[string]any) error {
	rows, err := m.tx.QueryContext(m.ctx, `SELECT r.id, r.state = 'queued' OR (r.state = 'starting' AND r.runner_id IS NULL), a.owner_id
		FROM runs r JOIN actors a ON a.id = r.bot_id WHERE r.issue_id = ? AND r.`+openRun+` ORDER BY r.id`, old.ID)
	if err != nil {
		return fmt.Errorf("read open runs: %w", err)
	}
	type open struct {
		id     string
		waits  bool
		person sql.NullString
	}
	var runs []open
	for rows.Next() {
		var r open
		if err := rows.Scan(&r.id, &r.waits, &r.person); err != nil {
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
	stops := patchedString(values, "assignee_id", old.AssigneeID) != old.AssigneeID ||
		(status != old.Status && (status == "backlog" || status == "canceled"))
	edits := false
	for field, before := range map[string]string{"title": old.Title, "description": old.Description, "status": old.Status} {
		if value, ok := values[field].(string); ok && value != before {
			edits = true
		}
	}
	for _, run := range runs {
		if run.person.String == m.account {
			continue
		}
		if stops {
			role, err := m.projectRole(old.ProjectID)
			if err != nil {
				return err
			}
			if !role.Owns() {
				return rejected("only the bot's owner can stop its run")
			}
			continue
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

// starter is the account whose bots a write may start: the requester, or
// the owner of the bot a runner or agent write acts as.
func (m *mutation) starter() (string, error) {
	if m.account != "" {
		return m.account, nil
	}
	return access.Account(m.ctx, m.tx, m.actor)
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
