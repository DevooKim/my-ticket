package mutate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/github"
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
// The person may also step in on a sub-issue that a bot reviews (SPEC §9).
func (m *mutation) reviewer(issue, what string) (db.Issue, error) {
	row, err := m.q.GetIssue(m.ctx, issue)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.DeletedAt.Valid) {
		return row, rejected("row not found in issues")
	}
	if err != nil {
		return row, fmt.Errorf("read issue: %w", err)
	}
	if row.ReviewerID != m.actor {
		steps, err := m.stepsIn(row)
		if err != nil {
			return row, err
		}
		if !steps {
			return row, rejected("only the reviewer can " + what)
		}
	}
	return row, nil
}

// stepsIn reports whether the acting person may do the reviewer's part of a
// sub-issue: the issue has a parent and its reviewer is a bot.
func (m *mutation) stepsIn(issue db.Issue) (bool, error) {
	if !issue.ParentID.Valid {
		return false, nil
	}
	var person bool
	err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM actors a, actors r WHERE a.id = ? AND a.kind = 'human'
		AND r.id = ? AND r.kind = 'bot')`, m.actor, issue.ReviewerID).Scan(&person)
	if err != nil {
		return false, fmt.Errorf("check acting person: %w", err)
	}
	return person, nil
}

// reviewSteps writes what a review did on a sub-issue into its parent's
// timeline, and tells the bot that reviews it when a person did it instead
// (a bot would otherwise act on a stale picture). who is the actor before
// any state change swapped it for the run's bot.
func (m *mutation) reviewSteps(issue db.Issue, who, kind, note string, news func(key string) string) error {
	if !issue.ParentID.Valid {
		return nil
	}
	if kind != "" {
		if err := m.parentActivity(issue, who, kind, note); err != nil {
			return err
		}
	}
	if who == issue.ReviewerID || news == nil {
		return nil
	}
	return m.newsToReviewer(issue.ID, news)
}

// parentActivity records on the parent issue that one of its sub-issues was
// approved, sent back or retried: the child's ID goes in to_value.
func (m *mutation) parentActivity(child db.Issue, who, kind, note string) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate activity id: %w", err)
	}
	params := db.CreateActivityParams{ID: id.String(), IssueID: child.ParentID.String, ActorID: who, Type: kind,
		ToValue: sql.NullString{String: child.ID, Valid: true}}
	if note != "" {
		params.FromValue = sql.NullString{String: note, Valid: true}
	}
	if err := m.q.CreateActivity(m.ctx, params); err != nil {
		return fmt.Errorf("write parent activity: %w", err)
	}
	return m.record("activities", id.String(), "put")
}

// newsToReviewer queues text for the open parent run of the bot that
// reviews a sub-issue. Nobody is told when that run does not exist.
func (m *mutation) newsToReviewer(issue string, news func(key string) string) error {
	key, target, err := m.reviewingRun(issue)
	if err != nil || target == "" {
		return err
	}
	return m.queueNews(target, news(key))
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
	// changeRunState below swaps the actor for the run's bot.
	who := m.actor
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
		var pull bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT `+pullRequestIssue+` FROM issues i JOIN projects p ON p.id = i.project_id WHERE i.id = ?`, id).Scan(&pull); err != nil {
			return fmt.Errorf("read issue merge mode: %w", err)
		}
		if pull {
			// The pull request is merged on GitHub (SPEC §8.8).
			return rejected("pull request must be merged on GitHub")
		}
		if err := m.reviewSteps(issue, who, "child_approve", "", brief.NewsApproved); err != nil {
			return err
		}
		// The agent or the runner merges at once, without waiting for a free
		// run slot: the agent is already in its terminal, and the runner's
		// merge is not an agent.
		m.skipSlots = true
		defer func() { m.skipSlots = false }()
		var scope string
		var child bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT b.scope, `+intoParent+` FROM runs r JOIN issues i ON i.id = r.issue_id
			JOIN bots b ON b.actor_id = r.bot_id WHERE r.id = ?`, run.ID).Scan(&scope, &child); err != nil {
			return fmt.Errorf("read bot scope: %w", err)
		}
		// A sub-issue's branch only goes back into its parent's branch,
		// which the runner does for every scope.
		if scope != "deploy" || child {
			return m.changeRunState(run.ID, "finishing")
		}
		// A scope `deploy` bot merges by itself (SPEC §8.6). The runner types
		// "승인됨" into its terminal, or starts a new one when it is gone.
		if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO run_approvals (run_id, approved_at) VALUES (?, ?)`, run.ID, m.now); err != nil {
			return fmt.Errorf("record approval: %w", err)
		}
		return m.changeRunState(run.ID, "running")
	}
	if err := m.reviewSteps(issue, who, "child_rework", feedback, func(key string) string { return brief.NewsReworked(key, feedback) }); err != nil {
		return err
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
	who := m.actor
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
	return m.reviewSteps(issue, who, "", "", brief.NewsRetried)
}

// PendingApprovals lists approved runs of a runner whose "승인됨" has not
// reached the bot's terminal yet.
func PendingApprovals(ctx context.Context, q rowsQuerier, runner string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.run_id FROM run_approvals a JOIN runs r ON r.id = a.run_id
		WHERE r.runner_id = ? AND r.state = 'running' AND r.deleted_at IS NULL AND a.delivered_at IS NULL
		ORDER BY a.approved_at, a.run_id`, runner)
	if err != nil {
		return nil, fmt.Errorf("read pending approvals: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var run string
		if err := rows.Scan(&run); err != nil {
			return nil, fmt.Errorf("scan pending approval: %w", err)
		}
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending approvals: %w", err)
	}
	return out, nil
}

// ApprovalDelivered records that "승인됨" reached the bot, in the terminal it
// had or in a new one the runner started.
func (s *Service) ApprovalDelivered(ctx context.Context, runner, run, terminalAddress string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run belongs to another runner")
		}
		if _, err := m.tx.ExecContext(m.ctx, `UPDATE run_approvals SET delivered_at = ? WHERE run_id = ? AND delivered_at IS NULL`, m.now, run); err != nil {
			return fmt.Errorf("record delivered approval: %w", err)
		}
		// New input from a person earns the agent a fresh reminder.
		if _, err := m.tx.ExecContext(m.ctx, `DELETE FROM run_nudges WHERE run_id = ?`, run); err != nil {
			return fmt.Errorf("reset idle reminder: %w", err)
		}
		if terminal(current.State) || terminalAddress == "" || terminalAddress == current.Terminal.String {
			return nil
		}
		if err := m.update("runs", run, map[string]any{"terminal": terminalAddress}); err != nil {
			return err
		}
		return m.record("runs", run, "put")
	})
}

// PullRequestWork is a run waiting for its pull request, with the summary
// that becomes the pull request text.
type PullRequestWork struct {
	Run     string
	Summary string
}

// PendingPullRequests lists runs of a runner that wait in review for their
// pull request to be opened or found (SPEC §8.8).
func PendingPullRequests(ctx context.Context, q rowsQuerier, runner string) ([]PullRequestWork, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.id, COALESCE(r.summary, '') FROM runs r JOIN issues i ON i.id = r.issue_id
		JOIN projects p ON p.id = i.project_id
		WHERE r.runner_id = ? AND r.state = 'reviewing' AND r.pr_number IS NULL AND r.deleted_at IS NULL AND `+pullRequestIssue+`
		ORDER BY r.created_at, r.id`, runner)
	if err != nil {
		return nil, fmt.Errorf("read pending pull requests: %w", err)
	}
	defer rows.Close()
	var out []PullRequestWork
	for rows.Next() {
		var w PullRequestWork
		if err := rows.Scan(&w.Run, &w.Summary); err != nil {
			return nil, fmt.Errorf("scan pending pull request: %w", err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending pull requests: %w", err)
	}
	return out, nil
}

// RunnerPullRequest records the pull request a runner opened or found for a
// run, and says so in the run's history.
func (s *Service) RunnerPullRequest(ctx context.Context, runner, run string, number int64, url, state, note string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run belongs to another runner")
		}
		if terminal(current.State) {
			return nil
		}
		var repo sql.NullString
		if err := m.tx.QueryRowContext(m.ctx, `SELECT p.github_repo FROM runs r JOIN issues i ON i.id = r.issue_id
			JOIN projects p ON p.id = i.project_id WHERE r.id = ?`, run).Scan(&repo); err != nil {
			return fmt.Errorf("read project repository: %w", err)
		}
		if !github.ValidURL(url, repo.String, int(number)) || (state != "open" && state != "merged" && state != "closed") {
			return rejected("invalid pull request")
		}
		if err := m.update("runs", run, map[string]any{"pr_number": number, "pr_url": url, "pr_state": state}); err != nil {
			return err
		}
		if err := m.record("runs", run, "put"); err != nil {
			return err
		}
		if strings.TrimSpace(note) == "" {
			return nil
		}
		return m.appendRunEvent(run, "action", note)
	})
}
