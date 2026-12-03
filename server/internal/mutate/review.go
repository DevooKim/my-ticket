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
	if _, _, err := m.seeIssue(issue); err != nil {
		return db.Issue{}, err
	}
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
// sub-issue: the issue has a parent and its reviewer is a bot of the
// person's (SPEC §9). Approving merges on that owner's machine.
func (m *mutation) stepsIn(issue db.Issue) (bool, error) {
	if !issue.ParentID.Valid || !m.person() {
		return false, nil
	}
	var owner bool
	err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM actors r WHERE r.id = ? AND r.kind = 'bot' AND r.owner_id = ?)`,
		issue.ReviewerID, m.account).Scan(&owner)
	if err != nil {
		return false, fmt.Errorf("check acting person: %w", err)
	}
	return owner, nil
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
	if action == "approve" && !access.IsPerson(who, m.account) {
		// A bot's approval only merges a sub-issue back into the parent's
		// branch; anything that would reach the base branch is the person's.
		var child bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT `+intoParent+` FROM runs r JOIN issues i ON i.id = r.issue_id
			WHERE r.id = ?`, run.ID).Scan(&child); err != nil {
			return fmt.Errorf("read run base: %w", err)
		}
		if !child {
			return rejected("only the human can approve a merge into the base branch")
		}
	}
	// The reviewer is the bot's owner: what follows is theirs (SPEC §8.2).
	if err := m.allowRun(id); err != nil {
		return err
	}
	if action == "approve" {
		var pull bool
		var number sql.NullInt64
		if err := m.tx.QueryRowContext(m.ctx, `SELECT `+pullRequestIssue+`, r.pr_number FROM runs r JOIN issues i ON i.id = r.issue_id
			JOIN projects p ON p.id = i.project_id WHERE r.id = ?`, run.ID).Scan(&pull, &number); err != nil {
			return fmt.Errorf("read issue merge mode: %w", err)
		}
		if pull {
			// The runner merges the pull request with gh, whatever the bot's
			// scope is (SPEC §8.8). Approving works whatever the checks say.
			if !number.Valid {
				return rejected("pull request is not open yet")
			}
			m.skipSlots = true
			defer func() { m.skipSlots = false }()
			return m.changeRunState(run.ID, "finishing")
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
	m.reworking = true
	err = m.changeRunState(run.ID, "canceled")
	m.reworking = false
	if err != nil {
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
	if err := m.allowRun(issue.ID); err != nil {
		return err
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
			return rejected("run not found")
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

// ReasonPRClosed fails a run whose pull request was closed without a merge.
const ReasonPRClosed = "PR을 머지하지 않고 닫음"

// Checks as the runner reports them, and how they read in the run history.
var checkEvents = map[string]string{"pending": "CI 실행 중", "passing": "CI 통과", "failing": "CI 실패"}

// WatchedPullRequest is an open pull request a runner checks on GitHub.
type WatchedPullRequest struct {
	Run    string
	Repo   string
	Number int64
}

// WatchedPullRequests lists the open pull requests of runs that wait in
// review on a runner. Nothing else needs checking (SPEC §8.8).
func WatchedPullRequests(ctx context.Context, q rowsQuerier, runner string) ([]WatchedPullRequest, error) {
	rows, err := q.QueryContext(ctx, `SELECT r.id, p.github_repo, r.pr_number FROM runs r JOIN issues i ON i.id = r.issue_id
		JOIN projects p ON p.id = i.project_id
		WHERE r.runner_id = ? AND r.state = 'reviewing' AND r.pr_number IS NOT NULL AND COALESCE(r.pr_state, 'open') = 'open'
		AND r.deleted_at IS NULL AND `+pullRequestIssue+` ORDER BY r.created_at, r.id`, runner)
	if err != nil {
		return nil, fmt.Errorf("read watched pull requests: %w", err)
	}
	defer rows.Close()
	var out []WatchedPullRequest
	for rows.Next() {
		var w WatchedPullRequest
		if err := rows.Scan(&w.Run, &w.Repo, &w.Number); err != nil {
			return nil, fmt.Errorf("scan watched pull request: %w", err)
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate watched pull requests: %w", err)
	}
	return out, nil
}

// autoMerge reports whether a run's pull request is merged by the runner once
// its checks pass: the project's finish mode is `merge` or `deploy` (SPEC §8.8).
func (m *mutation) autoMerge(run string) (bool, error) {
	var auto bool
	if err := m.tx.QueryRowContext(m.ctx, `SELECT `+runSetting("finish", "'review'")+` != 'review' AND `+pullRequestIssue+` FROM runs r JOIN issues i ON i.id = r.issue_id
		JOIN projects p ON p.id = i.project_id JOIN actors a ON a.id = r.bot_id WHERE r.id = ?`, run).Scan(&auto); err != nil {
		return false, fmt.Errorf("read pull request finish mode: %w", err)
	}
	return auto, nil
}

// RunnerPullRequestStatus applies what the runner read from GitHub about the
// pull request of a run waiting in review, and returns the run's state:
//   - merged there: the run finishes, which cleans up and completes the issue;
//   - closed without a merge: the run fails;
//   - open: the state and checks are kept, and in a project that merges by
//     itself the passing checks finish the run. When those projects cannot
//     merge by themselves (failing checks, or no checks at all) the run asks
//     the person like a review project does.
func (s *Service) RunnerPullRequestStatus(ctx context.Context, runner, run string, number int64, state, checks string) (string, error) {
	var result string
	err := s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run not found")
		}
		result = current.State
		if current.State != "reviewing" || !current.PrNumber.Valid || current.PrNumber.Int64 != number {
			return nil
		}
		if state != "open" && state != "merged" && state != "closed" {
			return rejected("invalid pull request state")
		}
		switch checks {
		case "", "none", "pending", "passing", "failing":
		default:
			return rejected("invalid pull request checks")
		}
		values := map[string]any{}
		if state != current.PrState.String {
			values["pr_state"] = state
		}
		if checks != "" && checks != current.Checks.String {
			values["checks"] = checks
		}
		if len(values) > 0 {
			if err := m.update("runs", run, values); err != nil {
				return err
			}
			if err := m.record("runs", run, "put"); err != nil {
				return err
			}
		}
		if text, ok := checkEvents[checks]; ok && checks != current.Checks.String {
			if err := m.appendRunEvent(run, "action", fmt.Sprintf("PR #%d %s", number, text)); err != nil {
				return err
			}
		}
		switch state {
		case "merged":
			if err := m.appendRunEvent(run, "action", fmt.Sprintf("PR #%d 머지됨", number)); err != nil {
				return err
			}
			m.skipSlots = true
			defer func() { m.skipSlots = false }()
			result = "finishing"
			return m.changeRunState(run, "finishing")
		case "closed":
			if err := m.appendRunEvent(run, "error", ReasonPRClosed); err != nil {
				return err
			}
			if err := m.fail(run, ReasonPRClosed); err != nil {
				return err
			}
			if err := m.promote(); err != nil {
				return err
			}
			result = "failed"
			return nil
		}
		auto, err := m.autoMerge(run)
		if err != nil || !auto {
			return err
		}
		switch checks {
		case "passing":
			m.skipSlots = true
			defer func() { m.skipSlots = false }()
			result = "finishing"
			return m.changeRunState(run, "finishing")
		case "failing", "none":
			if checks == current.Checks.String {
				return nil
			}
			return m.openNotice("review", run, current.Summary.String, false, false)
		}
		return nil
	})
	return result, err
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
			return rejected("run not found")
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
