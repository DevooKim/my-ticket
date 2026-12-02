package mutate

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"my-ticket/server/internal/db"
)

// latestRun is the newest attempt of an issue.
func (m *mutation) latestRun(issue string) (db.Run, error) {
	var id string
	err := m.tx.QueryRowContext(m.ctx, `SELECT id FROM runs WHERE issue_id = ? AND deleted_at IS NULL
		ORDER BY attempt DESC, created_at DESC LIMIT 1`, issue).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Run{}, rejected("issue has no run")
	}
	if err != nil {
		return db.Run{}, fmt.Errorf("read latest run: %w", err)
	}
	return m.getRun(id)
}

// reviewer loads an issue and refuses anyone but its reviewer (SPEC §8.6).
func (m *mutation) reviewer(issue, what string) (db.Issue, error) {
	row, err := m.q.GetIssue(m.ctx, issue)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.DeletedAt.Valid) {
		return row, rejected("row not found in issues")
	}
	if err != nil {
		return row, fmt.Errorf("read issue: %w", err)
	}
	if row.ReviewerID != m.actor {
		return row, rejected("only the reviewer can " + what)
	}
	return row, nil
}

// review handles issue.approve and issue.rework on an issue whose run waits in `reviewing`.
func (m *mutation) review(action string, args object) error {
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	var feedback string
	switch action {
	case "approve":
		if len(args) != 0 {
			return rejected("unexpected approve arguments")
		}
	case "rework":
		values, err := args.fields(map[string]field{"body": nonempty})
		if err != nil {
			return err
		}
		if err := requireFields(values, "body"); err != nil {
			return err
		}
		feedback = strings.TrimSpace(values["body"].(string))
	default:
		return rejected("unknown issue mutation")
	}
	issue, err := m.reviewer(id, action)
	if err != nil {
		return err
	}
	run, err := m.latestRun(id)
	if err != nil {
		return err
	}
	if run.State != "reviewing" {
		return rejected("issue is not waiting for review")
	}
	if action == "approve" {
		// The runner merges (SPEC §8.6). The merge is not an agent, so it does
		// not wait for a free run slot.
		m.skipSlots = true
		defer func() { m.skipSlots = false }()
		return m.changeRunState(run.ID, "finishing")
	}
	// The next attempt takes over the live terminal (or starts a new one
	// with the summary and the feedback), on the same branch and worktree.
	if err := m.changeRunState(run.ID, "canceled"); err != nil {
		return err
	}
	if issue.Status != "in_progress" {
		if err := m.patchIssue(id, map[string]any{"status": "in_progress"}); err != nil {
			return err
		}
	}
	queued, err := m.requeue(id, feedback)
	if err != nil {
		return err
	}
	if !queued {
		return rejected("issue cannot start a run")
	}
	return nil
}

// retry starts the next attempt after a failed run (재실행).
func (m *mutation) retry(id string) error {
	run, err := m.getRun(id)
	if err != nil {
		return err
	}
	issue, err := m.reviewer(run.IssueID, "retry")
	if err != nil {
		return err
	}
	latest, err := m.latestRun(run.IssueID)
	if err != nil {
		return err
	}
	if run.State != "failed" || latest.ID != run.ID {
		return rejected("only the latest failed run can be retried")
	}
	switch issue.Status {
	case "todo", "in_progress":
	case "in_review":
		// A failed merge leaves the issue in review; the new attempt works on it again.
		if err := m.patchIssue(issue.ID, map[string]any{"status": "in_progress"}); err != nil {
			return err
		}
	default:
		return rejected("issue is not open")
	}
	queued, err := m.requeue(issue.ID, nil)
	if err != nil {
		return err
	}
	if !queued {
		return rejected("issue cannot start a run")
	}
	return nil
}
