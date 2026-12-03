package mutate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"my-ticket/server/internal/access"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/db"
)

// TransitionRun is for trusted runner handlers; only the queue admits queued runs.
func (s *Service) TransitionRun(ctx context.Context, id, state string) error {
	if state == "starting" {
		return rejected("only the queue can start a run")
	}
	return s.runWrite(ctx, func(m *mutation) error {
		if err := m.changeRunState(id, state); err != nil {
			return err
		}
		return m.promote()
	})
}

// AppendRunEvent records runner output without consuming a sync sequence number.
func (s *Service) AppendRunEvent(ctx context.Context, id, kind, body string) error {
	if strings.TrimSpace(kind) == "" || kind == "answer" {
		return rejected("invalid run event type")
	}
	return s.runWrite(ctx, func(m *mutation) error {
		if err := m.live("runs", id); err != nil {
			return err
		}
		return m.appendRunEvent(id, kind, body)
	})
}

func (m *mutation) getRun(id string) (db.Run, error) {
	run, err := m.q.GetRun(m.ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && run.DeletedAt.Valid) {
		return run, rejected("run not found")
	}
	if err != nil {
		return run, fmt.Errorf("read run: %w", err)
	}
	return run, nil
}

func terminal(state string) bool {
	return state == "succeeded" || state == "failed" || state == "canceled"
}

func active(state string) bool {
	return state == "starting" || state == "running" || state == "finishing"
}

func canTransition(from, to string) bool {
	if terminal(from) {
		return false
	}
	if to == "canceled" || (to == "failed" && from != "queued") {
		return true
	}
	switch from {
	case "queued":
		return to == "starting"
	case "starting", "waiting", "waiting_children":
		return to == "running"
	case "running":
		return to == "waiting" || to == "waiting_children" || to == "reviewing" || to == "finishing"
	case "reviewing":
		// A scope `deploy` bot goes back to work to merge by itself once approved.
		return to == "finishing" || to == "running"
	case "finishing":
		return to == "succeeded"
	}
	return false
}

func (m *mutation) changeRunState(id, state string) error {
	run, err := m.getRun(id)
	if err != nil {
		return err
	}
	if !canTransition(run.State, state) {
		return rejected("invalid run state transition")
	}
	if active(state) && !active(run.State) && !m.skipSlots {
		account, err := m.runAccount(id)
		if err != nil {
			return err
		}
		free, err := m.slots(account)
		if err != nil {
			return err
		}
		if free <= 0 {
			return rejected("no free run slot")
		}
	}
	if run.State == "running" && (state == "reviewing" || state == "finishing") {
		want, err := m.doneState(run.ID)
		if err != nil {
			return err
		}
		if state != want {
			return rejected("run state does not match the run settings")
		}
	}
	values := map[string]any{"state": state}
	var issueStatus string
	switch {
	case run.State == "starting" && state == "running":
		values["started_at"] = m.now
		issueStatus = "in_progress"
	case state == "reviewing":
		issueStatus = "in_review"
	case state == "succeeded":
		issueStatus = "done"
		if run.PrNumber.Valid {
			// A pull request run only succeeds once the pull request is merged.
			values["pr_state"] = "merged"
		}
	}
	if terminal(state) {
		values["ended_at"] = m.now
		if err := m.revokeRunTokens(id); err != nil {
			return err
		}
	}
	if err := m.update("runs", id, values); err != nil {
		return err
	}
	if err := m.record("runs", id, "put"); err != nil {
		return err
	}
	if err := m.runNotices(run, state); err != nil {
		return err
	}
	if state == "canceled" {
		if err := m.cancelChildren(run.IssueID); err != nil {
			return err
		}
		if !m.reworking && !m.keepChildren {
			if err := m.holdChildren(run.IssueID); err != nil {
				return err
			}
		}
	}
	if issueStatus != "" {
		m.actor = run.BotID
		return m.patchIssue(run.IssueID, map[string]any{"status": issueStatus})
	}
	return nil
}

// pullRequestIssue matches the runs r of issues i that merge into the base
// branch of a project p that merges on GitHub (SPEC §8.8): top-level issues,
// and sub-issues whose parent had no branch to grow from. A sub-issue that
// grew from its parent's branch still merges locally back into it.
const pullRequestIssue = `p.merge_via = 'github' AND COALESCE(p.github_repo, '') != '' AND NOT COALESCE((` + intoParent + `), FALSE)`

// doneState is where a run goes when its agent calls mt done: it waits for
// the reviewer unless the bot owner goes on without approval, or the
// reviewer already approved this run of a scope `deploy` bot, which has now
// merged by itself (SPEC §8.6). A sub-issue that a bot reviews always waits
// for that bot (SPEC §9). A pull request waits in review whatever the run
// settings: it is opened there, and merged when approved or when its checks
// let the runner merge it (SPEC §8.8).
func (m *mutation) doneState(run string) (string, error) {
	var approve, approved, botReviewed, pull bool
	if err := m.tx.QueryRowContext(m.ctx, `SELECT `+runSetting("approve", "1")+`, EXISTS (SELECT 1 FROM run_approvals ra WHERE ra.run_id = r.id),
		i.parent_id IS NOT NULL AND rv.kind = 'bot', `+pullRequestIssue+`
		FROM runs r JOIN issues i ON i.id = r.issue_id JOIN projects p ON p.id = i.project_id
		JOIN actors rv ON rv.id = i.reviewer_id JOIN actors a ON a.id = r.bot_id WHERE r.id = ?`, run).Scan(&approve, &approved, &botReviewed, &pull); err != nil {
		return "", fmt.Errorf("read run settings: %w", err)
	}
	if pull || botReviewed || (approve && !approved) {
		return "reviewing", nil
	}
	return "finishing", nil
}

// runNotices keeps the inbox in step with a run state change: an item lasts
// only while the run waits on a person for that reason.
func (m *mutation) runNotices(run db.Run, state string) error {
	if run.State == "waiting" || terminal(state) {
		if err := m.resolveNotices(`run_id = ? AND type = 'question'`, run.ID); err != nil {
			return err
		}
	}
	if run.State == "reviewing" || terminal(state) {
		if err := m.resolveNotices(`run_id = ? AND type = 'review'`, run.ID); err != nil {
			return err
		}
	}
	switch state {
	case "reviewing":
		// A project that merges pull requests by itself asks the person only
		// when the checks cannot decide (RunnerPullRequestStatus).
		if auto, err := m.autoMerge(run.ID); err != nil || auto {
			return err
		}
		return m.openNotice("review", run.ID, run.Summary.String, false, false)
	case "failed":
		return m.openNotice("failed", run.ID, run.Error.String, false, false)
	}
	return nil
}

func (m *mutation) cancelRuns(filter string, arg string) error {
	ids, err := m.ids(`SELECT id FROM runs WHERE `+openRun+` AND `+filter+` = ? ORDER BY id`, arg)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := m.changeRunState(id, "canceled"); err != nil {
			return err
		}
	}
	return nil
}

func (m *mutation) run(action string, args object) error {
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	project, err := m.seeRun(id)
	if err != nil {
		return err
	}
	switch action {
	case "cancel":
		if len(args) != 0 {
			return rejected("unexpected cancel arguments")
		}
		run, err := m.getRun(id)
		if err != nil {
			return err
		}
		var notifyOwner string
		if m.person() {
			// The bot's owner, or the project's owner (SPEC §13.3).
			owner, err := access.RunOwner(m.ctx, m.tx, id)
			if err != nil {
				return err
			}
			role, err := m.projectRole(project)
			if err != nil {
				return err
			}
			if owner != m.account && !role.Owns() {
				return rejected("only the bot's owner can cancel a run")
			}
			if owner != m.account {
				notifyOwner = owner
			}
		} else {
			issue, err := m.q.GetIssue(m.ctx, run.IssueID)
			if err != nil {
				return fmt.Errorf("read issue reviewer: %w", err)
			}
			if run.BotID != m.actor && issue.ReviewerID != m.actor {
				return rejected("only the human, assigned bot, or reviewer can cancel a run")
			}
		}
		// A sub-issue's reviewer bot hears about a person canceling it.
		if err := m.cancelNews(id); err != nil {
			return err
		}
		if err := m.changeRunState(id, "canceled"); err != nil {
			return err
		}
		if notifyOwner != "" {
			if err := m.notifyRunCanceled(notifyOwner, run.IssueID, run.ID, run.BotID); err != nil {
				return err
			}
		}
		return m.promote()
	case "retry":
		if len(args) != 0 {
			return rejected("unexpected retry arguments")
		}
		return m.retry(id)
	case "answer":
		values, err := args.fields(map[string]field{"body": nonempty})
		if err != nil {
			return err
		}
		if err := requireFields(values, "body"); err != nil {
			return err
		}
		run, err := m.getRun(id)
		if err != nil {
			return err
		}
		issue, err := m.q.GetIssue(m.ctx, run.IssueID)
		if err != nil {
			return fmt.Errorf("read issue reviewer: %w", err)
		}
		steps := false
		if !issue.DeletedAt.Valid && issue.ReviewerID != m.actor {
			if steps, err = m.stepsIn(issue); err != nil {
				return err
			}
		}
		if issue.DeletedAt.Valid || (issue.ReviewerID != m.actor && !steps) || run.State != "waiting" {
			return rejected("only the reviewer can answer a waiting run")
		}
		body := values["body"].(string)
		if err := m.answer(id, body); err != nil {
			return err
		}
		return m.reviewSteps(issue, m.actor, "", "", func(key string) string { return brief.NewsAnswered(key, body) })
	}
	return rejected("unknown run mutation")
}

func (m *mutation) appendRunEvent(run, kind, body string) error {
	_, err := m.appendRunEventID(run, kind, body)
	return err
}

func (m *mutation) appendRunEventID(run, kind, body string) (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("generate run event ID: %w", err)
	}
	_, err = m.tx.ExecContext(m.ctx, `INSERT INTO run_events (id, run_id, n, type, body)
		SELECT ?, ?, COALESCE(MAX(n), 0) + 1, ?, ? FROM run_events WHERE run_id = ?`, id.String(), run, kind, body, run)
	if err != nil {
		return "", fmt.Errorf("append run event: %w", err)
	}
	m.eventWritten = true
	return id.String(), nil
}
