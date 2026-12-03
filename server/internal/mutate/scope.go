package mutate

import (
	"database/sql"
	"errors"
	"fmt"

	"my-ticket/server/internal/access"
)

// The checks below answer with the same rejection as a missing row when the
// row is outside the account's scope, so nothing tells another account's
// row from one that does not exist (SPEC §13.4).

// projectRole is the account's role in a live project.
func (m *mutation) projectRole(project any) (access.Role, error) {
	id, _ := project.(string)
	return access.ProjectRole(m.ctx, m.tx, m.account, id)
}

// seeProject returns the account's role in a project it sees.
func (m *mutation) seeProject(project any) (access.Role, error) {
	role, err := m.projectRole(project)
	if err != nil {
		return role, err
	}
	if !role.Sees() {
		return role, rejected("row not found in projects")
	}
	return role, nil
}

// ownProject refuses a project change by anyone but the project's owner.
func (m *mutation) ownProject(project any, what string) error {
	role, err := m.seeProject(project)
	if err != nil {
		return err
	}
	if !role.Owns() {
		return rejected("only the project owner can " + what)
	}
	return nil
}

// seeIssue returns the project of a live issue the account sees, and the
// account's role there.
func (m *mutation) seeIssue(issue any) (string, access.Role, error) {
	id, _ := issue.(string)
	project, role, err := access.IssueRole(m.ctx, m.tx, m.account, id)
	if err != nil {
		return "", role, err
	}
	if !role.Sees() {
		return "", role, rejected("row not found in issues")
	}
	return project, role, nil
}

// seeRow returns the project of a row that hangs off an issue (comments,
// issue labels) when the account sees that issue.
func (m *mutation) seeRow(table, id string) (string, error) {
	var issue string
	err := m.tx.QueryRowContext(m.ctx, `SELECT issue_id FROM `+table+` WHERE id = ? AND deleted_at IS NULL`, id).Scan(&issue)
	if errors.Is(err, sql.ErrNoRows) {
		return "", rejected("row not found in " + table)
	}
	if err != nil {
		return "", fmt.Errorf("read %s issue: %w", table, err)
	}
	project, _, err := m.seeIssue(issue)
	if mutateNotFound(err) {
		return "", rejected("row not found in " + table)
	}
	return project, err
}

// seeLabel returns the project of a live label the account sees.
func (m *mutation) seeLabel(id any) (string, error) {
	var project sql.NullString
	err := m.tx.QueryRowContext(m.ctx, `SELECT project_id FROM labels WHERE id = ? AND deleted_at IS NULL`, id).Scan(&project)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read label project: %w", err)
	}
	if err == nil && project.Valid {
		role, err := m.projectRole(project.String)
		if err != nil {
			return "", err
		}
		if role.Sees() {
			return project.String, nil
		}
	}
	return "", rejected("row not found in labels")
}

// seeRun returns a live run whose issue the account sees.
func (m *mutation) seeRun(id string) (string, error) {
	run, err := m.getRun(id)
	if err != nil {
		return "", err
	}
	project, _, err := m.seeIssue(run.IssueID)
	if mutateNotFound(err) {
		return "", rejected("run not found")
	}
	return project, err
}

// people checks the assignee and reviewer an issue request names, in the
// issue's project (SPEC §6.2, §13.3): someone the account cannot see is
// missing; the assignee is a member or the account's own bot; the reviewer
// is a member or a member's bot.
func (m *mutation) people(project string, values map[string]any) error {
	if assignee, ok := values["assignee_id"].(string); ok {
		if err := m.seeActor(assignee); err != nil {
			return err
		}
		ok, err := access.Assignable(m.ctx, m.tx, m.account, project, assignee)
		if err != nil {
			return err
		}
		if !ok {
			return rejected("assignee must be a member or your bot")
		}
	}
	if reviewer, ok := values["reviewer_id"].(string); ok {
		if err := m.seeActor(reviewer); err != nil {
			return err
		}
		ok, err := access.Reviewable(m.ctx, m.tx, project, reviewer)
		if err != nil {
			return err
		}
		if !ok {
			return rejected("reviewer must be a member or a member's bot")
		}
	}
	return nil
}

func (m *mutation) seeActor(actor string) error {
	seen, err := access.SeesActor(m.ctx, m.tx, m.account, actor)
	if err != nil {
		return err
	}
	if !seen {
		return rejected("row not found in actors")
	}
	return nil
}

// ownRunner refuses a runner that is not the account's.
func (m *mutation) ownRunner(runner any) error {
	id, _ := runner.(string)
	mine, err := access.OwnsRunner(m.ctx, m.tx, m.account, id)
	if err != nil {
		return err
	}
	if !mine {
		return rejected("runner not found")
	}
	return nil
}

func mutateNotFound(err error) bool {
	r, ok := errors.AsType[rejected](err)
	return ok && (r == "row not found in issues" || r == "row not found in projects")
}
