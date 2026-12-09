package mutate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"my-ticket/server/internal/brief"
)

// ReasonStalled ends a run whose agent stopped again after the idle reminder.
const ReasonStalled = "완료 보고 없이 멈춤"

type rowsQuerier interface {
	querier
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// runSetting reads one of the run settings of the bot a in the project p:
// the bot owner's row, or the default when the owner has none (SPEC §6.1,
// §8.6). Nobody else's commands run on the owner's machine (SPEC §13.5).
func runSetting(column, fallback string) string {
	return "COALESCE((SELECT rs." + column + " FROM run_settings rs WHERE rs.project_id = p.id AND rs.account_id = a.owner_id AND rs.deleted_at IS NULL), " + fallback + ")"
}

// LoadBrief reads what the agent of a run is told (SPEC §8.7).
func LoadBrief(ctx context.Context, q rowsQuerier, run string) (brief.Brief, error) {
	var b brief.Brief
	var issueID, projectID, key string
	var parent, feedback, testCmd, deployCmd, branch, base, repo, mergeVia, githubRepo sql.NullString
	var number sql.NullInt64
	approve := true
	err := q.QueryRowContext(ctx, `SELECT r.attempt, r.feedback, i.id, i.number, i.title, i.description, i.status, i.parent_id,
		i.project_id, p.key, `+runSetting("approve", "1")+`, `+runSetting("test_cmd", "NULL")+`, `+runSetting("deploy_cmd", "NULL")+`,
		`+runSetting("push_after_merge", "0")+`, r.branch, r.base_branch, p.merge_via, p.github_repo, p.merge_method = 'squash', p.instructions,
		(SELECT pr.path FROM project_repos pr WHERE pr.project_id = i.project_id AND pr.runner_id = r.runner_id AND pr.deleted_at IS NULL),
		EXISTS (SELECT 1 FROM run_approvals ra WHERE ra.run_id = r.id), a.name, b.role, b.scope, b.instructions, `+intoParent+`
		FROM runs r JOIN issues i ON i.id = r.issue_id JOIN projects p ON p.id = i.project_id
		JOIN bots b ON b.actor_id = r.bot_id JOIN actors a ON a.id = r.bot_id
		WHERE r.id = ? AND r.deleted_at IS NULL`, run).Scan(&b.Attempt, &feedback, &issueID, &number, &b.Issue.Title, &b.Issue.Description,
		&b.Issue.Status, &parent, &projectID, &key, &approve, &testCmd, &deployCmd, &b.Push, &branch, &base, &mergeVia, &githubRepo, &b.Squash, &b.ProjectInstructions, &repo,
		&b.Approved, &b.Bot, &b.Role, &b.Scope, &b.Instructions, &b.IntoParent)
	if errors.Is(err, sql.ErrNoRows) {
		return b, rejected("run not found")
	}
	if err != nil {
		return b, fmt.Errorf("read run brief: %w", err)
	}
	if !number.Valid {
		return b, rejected("issue has no number")
	}
	b.Issue.Key = fmt.Sprintf("%s-%d", key, number.Int64)
	b.Feedback = feedback.String
	b.TestCmd, b.DeployCmd = strings.TrimSpace(testCmd.String), strings.TrimSpace(deployCmd.String)
	b.SkipApproval = !approve
	b.Finish = brief.FinishMode(b.SkipApproval, b.DeployCmd)
	b.Branch, b.Base, b.Repo = branch.String, base.String, repo.String
	// Whatever goes into the base branch goes through a pull request; only a
	// sub-issue merging back into its parent's branch stays local.
	if mergeVia.String == "github" && githubRepo.String != "" && !b.IntoParent {
		b.PullRequest, b.GithubRepo = true, githubRepo.String
	}
	var prev brief.Attempt
	var summary, reason sql.NullString
	err = q.QueryRowContext(ctx, `SELECT attempt, state, summary, error FROM runs WHERE issue_id = ? AND attempt < ?
		AND deleted_at IS NULL ORDER BY attempt DESC LIMIT 1`, issueID, b.Attempt).Scan(&prev.Attempt, &prev.State, &summary, &reason)
	if err == nil {
		prev.Summary, prev.Error = summary.String, reason.String
		b.Previous = &prev
	} else if !errors.Is(err, sql.ErrNoRows) {
		return b, fmt.Errorf("read previous attempt: %w", err)
	}

	if err := bylines(ctx, q, issueID, &b.Issue); err != nil {
		return b, err
	}
	b.Comments = []brief.Comment{}
	rows, err := q.QueryContext(ctx, `SELECT a.name, COALESCE(a.login, ''), a.kind = 'bot', c.body FROM comments c JOIN actors a ON a.id = c.author_id
		WHERE c.issue_id = ? AND c.deleted_at IS NULL ORDER BY c.created_at, c.id`, issueID)
	if err != nil {
		return b, fmt.Errorf("read run comments: %w", err)
	}
	for rows.Next() {
		var c brief.Comment
		if err := rows.Scan(&c.Author, &c.Login, &c.Bot, &c.Body); err != nil {
			rows.Close()
			return b, fmt.Errorf("scan run comment: %w", err)
		}
		b.Comments = append(b.Comments, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return b, fmt.Errorf("iterate run comments: %w", err)
	}

	b.Siblings = []brief.Issue{}
	if !parent.Valid {
		// Only a top-level issue has sub-issues (SPEC §9).
		if b.Children, err = briefIssues(ctx, q, `i.parent_id = ?`, issueID); err != nil {
			return b, err
		}
		return b, childRuns(ctx, q, issueID, b.Children)
	}
	b.Children = []brief.Issue{}
	issues, err := briefIssues(ctx, q, `i.id = ?`, parent.String)
	if err != nil {
		return b, err
	}
	if len(issues) == 1 {
		b.Parent = &issues[0]
		if err := bylines(ctx, q, parent.String, b.Parent); err != nil {
			return b, err
		}
	}
	siblings, err := briefIssues(ctx, q, `i.parent_id = ? AND i.id != ?`, parent.String, issueID)
	if err != nil {
		return b, err
	}
	b.Siblings = siblings
	return b, nil
}

// bylines reads who wrote an issue and who else changed its description
// (SPEC §8.7): the description activities say who, not what.
func bylines(ctx context.Context, q rowsQuerier, issue string, into *brief.Issue) error {
	var author brief.Person
	if err := q.QueryRowContext(ctx, `SELECT a.name, COALESCE(a.login, ''), a.kind = 'bot' FROM issues i JOIN actors a ON a.id = i.created_by
		WHERE i.id = ?`, issue).Scan(&author.Name, &author.Login, &author.Bot); err != nil {
		return fmt.Errorf("read issue author: %w", err)
	}
	into.Author = &author
	rows, err := q.QueryContext(ctx, `SELECT a.name, COALESCE(a.login, ''), a.kind = 'bot' FROM activities v JOIN actors a ON a.id = v.actor_id
		JOIN issues i ON i.id = v.issue_id WHERE v.issue_id = ? AND v.type = 'description' AND v.actor_id <> i.created_by
		GROUP BY a.id ORDER BY MAX(v.created_at), a.id`, issue)
	if err != nil {
		return fmt.Errorf("read description editors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var editor brief.Person
		if err := rows.Scan(&editor.Name, &editor.Login, &editor.Bot); err != nil {
			return fmt.Errorf("scan description editor: %w", err)
		}
		into.Editors = append(into.Editors, editor)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate description editors: %w", err)
	}
	return nil
}

// childRuns adds each sub-issue's latest run to the list briefIssues made
// for parent, in the same order: what the news would have said.
func childRuns(ctx context.Context, q rowsQuerier, parent string, children []brief.Issue) error {
	rows, err := q.QueryContext(ctx, `SELECT r.id, r.state, COALESCE(r.summary, ''), COALESCE(r.error, '') FROM issues i
		LEFT JOIN runs r ON r.id = (SELECT id FROM runs WHERE issue_id = i.id AND deleted_at IS NULL ORDER BY attempt DESC LIMIT 1)
		WHERE i.deleted_at IS NULL AND i.parent_id = ? ORDER BY i.number, i.created_at, i.id`, parent)
	if err != nil {
		return fmt.Errorf("read sub-issue runs: %w", err)
	}
	type latest struct {
		id  sql.NullString
		run brief.IssueRun
	}
	var list []latest
	for rows.Next() {
		var l latest
		var state sql.NullString
		if err := rows.Scan(&l.id, &state, &l.run.Summary, &l.run.Error); err != nil {
			rows.Close()
			return fmt.Errorf("scan sub-issue run: %w", err)
		}
		l.run.State = state.String
		list = append(list, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate sub-issue runs: %w", err)
	}
	if len(list) != len(children) {
		return fmt.Errorf("read sub-issue runs: %d runs for %d sub-issues", len(list), len(children))
	}
	for i, l := range list {
		if !l.id.Valid {
			continue
		}
		if l.run.State == "waiting" {
			var question sql.NullString
			// The asks still waiting for an answer, one per line.
			if err := q.QueryRowContext(ctx, `SELECT group_concat(e.body, char(10)) FROM run_asks a JOIN run_events e ON e.id = a.event_id
				WHERE a.run_id = ? AND a.answer_id IS NULL`, l.id.String).Scan(&question); err != nil {
				return fmt.Errorf("read sub-issue question: %w", err)
			}
			l.run.Question = question.String
		}
		run := l.run
		children[i].Run = &run
	}
	return nil
}

func briefIssues(ctx context.Context, q rowsQuerier, filter string, args ...any) ([]brief.Issue, error) {
	rows, err := q.QueryContext(ctx, `SELECT p.key, i.number, i.title, i.status, i.description FROM issues i
		JOIN projects p ON p.id = i.project_id WHERE i.deleted_at IS NULL AND `+filter+` ORDER BY i.number, i.created_at, i.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read related issues: %w", err)
	}
	defer rows.Close()
	issues := []brief.Issue{}
	for rows.Next() {
		var i brief.Issue
		var key string
		var number sql.NullInt64
		if err := rows.Scan(&key, &number, &i.Title, &i.Status, &i.Description); err != nil {
			return nil, fmt.Errorf("scan related issue: %w", err)
		}
		i.Key = key + "-…"
		if number.Valid {
			i.Key = fmt.Sprintf("%s-%d", key, number.Int64)
		}
		issues = append(issues, i)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate related issues: %w", err)
	}
	return issues, nil
}

// agentRun loads the run a run token acts on. Writes made by the agent are the bot's.
func (m *mutation) agentRun(id string) (string, error) {
	run, err := m.getRun(id)
	if err != nil {
		return "", err
	}
	if terminal(run.State) {
		return "", rejected("run has ended")
	}
	m.actor = run.BotID
	return run.State, nil
}

// AgentLog appends a thought or action from `mt log`.
func (s *Service) AgentLog(ctx context.Context, run, kind, body string) error {
	if kind != "thought" && kind != "action" {
		return rejected("log type must be thought or action")
	}
	if strings.TrimSpace(body) == "" {
		return rejected("log text is required")
	}
	return s.runWrite(ctx, func(m *mutation) error {
		if _, err := m.agentRun(run); err != nil {
			return err
		}
		return m.appendRunEvent(run, kind, body)
	})
}

// AgentAsk records a question from `mt ask` and parks the run until a
// person's answer reaches the terminal.
func (s *Service) AgentAsk(ctx context.Context, run, body string) error {
	if strings.TrimSpace(body) == "" {
		return rejected("question is required")
	}
	return s.runWrite(ctx, func(m *mutation) error {
		state, err := m.agentRun(run)
		if err != nil {
			return err
		}
		if state == "waiting_children" {
			// The agent is evidently at work again.
			if err := m.resume(run); err != nil {
				return err
			}
			state = "running"
		}
		if state != "running" && state != "waiting" {
			return rejected("run is not running")
		}
		if err := m.ask(run, state, body); err != nil {
			return err
		}
		return m.promote()
	})
}

// ask parks a running or waiting run on a question for its reviewer.
func (m *mutation) ask(run, state, body string) error {
	if state == "running" {
		if err := m.changeRunState(run, "waiting"); err != nil {
			return err
		}
	}
	event, err := m.appendRunEventID(run, "question", body)
	if err != nil {
		return err
	}
	if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO run_asks (event_id, run_id) VALUES (?, ?)`, event, run); err != nil {
		return fmt.Errorf("record ask: %w", err)
	}
	return m.openNotice("question", run, body, false, true)
}

// AgentDone ends the agent's part (`mt done`). The CLI has already refused
// uncommitted changes; the server cannot see the worktree.
func (s *Service) AgentDone(ctx context.Context, run, summary string) (string, error) {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return "", rejected("summary is required")
	}
	var next string
	err := s.runWrite(ctx, func(m *mutation) error {
		state, err := m.agentRun(run)
		if err != nil {
			return err
		}
		if state == "waiting_children" {
			// The agent is evidently at work again.
			if err := m.resume(run); err != nil {
				return err
			}
			state = "running"
		}
		if state != "running" {
			return rejected("run is " + state + ", not running")
		}
		if err := m.childrenNotDone(run); err != nil {
			return err
		}
		if next, err = m.doneState(run); err != nil {
			return err
		}
		if err := m.update("runs", run, map[string]any{"summary": summary}); err != nil {
			return err
		}
		if err := m.appendRunEvent(run, "result", summary); err != nil {
			return err
		}
		if err := m.changeRunState(run, next); err != nil {
			return err
		}
		return m.promote()
	})
	return next, err
}

// AgentFail ends the run with the agent's reason (`mt fail`).
func (s *Service) AgentFail(ctx context.Context, run, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return rejected("reason is required")
	}
	return s.runWrite(ctx, func(m *mutation) error {
		if _, err := m.agentRun(run); err != nil {
			return err
		}
		if err := m.appendRunEvent(run, "error", reason); err != nil {
			return err
		}
		if err := m.fail(run, reason); err != nil {
			return err
		}
		return m.promote()
	})
}

// openAsks counts asks whose answer has not reached the terminal yet.
func (m *mutation) openAsks(run string) (int, error) {
	var n int
	if err := m.tx.QueryRowContext(m.ctx, `SELECT COUNT(*) FROM run_asks WHERE run_id = ? AND delivered_at IS NULL`, run).Scan(&n); err != nil {
		return 0, fmt.Errorf("count open asks: %w", err)
	}
	return n, nil
}

// answer marks every ask that has not reached the terminal with this answer.
// A newer answer replaces one that could not be delivered.
func (m *mutation) answer(run, body string) error {
	open, err := m.openAsks(run)
	if err != nil {
		return err
	}
	if open == 0 {
		// A terminal dialog cannot take typed text; a person answers it in the terminal.
		return rejected("run is not waiting for an answer")
	}
	event, err := m.appendRunEventID(run, "answer", body)
	if err != nil {
		return err
	}
	if _, err := m.tx.ExecContext(m.ctx, `UPDATE run_asks SET answer_id = ? WHERE run_id = ? AND delivered_at IS NULL`, event, run); err != nil {
		return fmt.Errorf("record answer: %w", err)
	}
	// The person has done their part; delivery problems show in the run history.
	return m.resolveNotices(`run_id = ? AND type = 'question' AND NOT in_terminal`, run)
}

// Answer is an answer waiting to be typed into a run's terminal.
type Answer struct {
	Run   string
	Event string
	Body  string
}

// PendingAnswers lists answers that have not reached the terminals of a runner's runs.
func PendingAnswers(ctx context.Context, q rowsQuerier, runner string) ([]Answer, error) {
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT a.run_id, a.answer_id, e.body FROM run_asks a
		JOIN runs r ON r.id = a.run_id JOIN run_events e ON e.id = a.answer_id
		WHERE r.runner_id = ? AND r.state = 'waiting' AND r.deleted_at IS NULL AND a.delivered_at IS NULL
		ORDER BY e.n`, runner)
	if err != nil {
		return nil, fmt.Errorf("read pending answers: %w", err)
	}
	defer rows.Close()
	var out []Answer
	for rows.Next() {
		var a Answer
		if err := rows.Scan(&a.Run, &a.Event, &a.Body); err != nil {
			return nil, fmt.Errorf("scan pending answer: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending answers: %w", err)
	}
	return out, nil
}

// AnswerDelivered closes the asks an answer covered once the runner typed it
// into the terminal, and the run goes back to running.
func (s *Service) AnswerDelivered(ctx context.Context, runner, run, event string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run not found")
		}
		if _, err := m.tx.ExecContext(m.ctx, `UPDATE run_asks SET delivered_at = ? WHERE run_id = ? AND answer_id = ? AND delivered_at IS NULL`,
			m.now, run, event); err != nil {
			return fmt.Errorf("record delivered answer: %w", err)
		}
		// New input from a person earns the agent a fresh reminder.
		if _, err := m.tx.ExecContext(m.ctx, `DELETE FROM run_nudges WHERE run_id = ?`, run); err != nil {
			return fmt.Errorf("reset idle reminder: %w", err)
		}
		if current.State != "waiting" {
			return nil
		}
		open, err := m.openAsks(run)
		if err != nil || open > 0 {
			return err
		}
		if err := m.resume(run); err != nil {
			return err
		}
		return m.promote()
	})
}

// resume returns a waiting run to running. Its agent is already at work in a
// live terminal, so this does not wait for a free run slot.
func (m *mutation) resume(run string) error {
	m.skipSlots = true
	defer func() { m.skipSlots = false }()
	return m.changeRunState(run, "running")
}

// Idle outcomes for RunIdle.
const (
	IdleIgnored = "ignored"
	IdleNudge   = "nudge"
	IdleFailed  = "failed"
	// IdleChildren: an orchestrator ended its turn and waits for its sub-issues.
	IdleChildren = "waiting_children"
)

// RunIdle handles an agent that stopped while its run is running: the first
// time it is reminded, the next time the run fails (SPEC §8.3). An
// orchestrator with open sub-issues waits for them instead (SPEC §9). Runs
// waiting for an answer, under review or finishing are left alone.
func (s *Service) RunIdle(ctx context.Context, runner, run string) (string, error) {
	outcome := IdleIgnored
	err := s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run not found")
		}
		if current.State != "running" {
			return nil
		}
		if waits, err := m.waitsForChildren(run); err != nil {
			return err
		} else if waits {
			outcome = IdleChildren
			if err := m.changeRunState(run, "waiting_children"); err != nil {
				return err
			}
			return m.promote()
		}
		res, err := m.tx.ExecContext(m.ctx, `INSERT INTO run_nudges (run_id, sent_at) VALUES (?, ?) ON CONFLICT (run_id) DO NOTHING`, run, m.now)
		if err != nil {
			return fmt.Errorf("record idle reminder: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("record idle reminder: %w", err)
		} else if n == 1 {
			outcome = IdleNudge
			return nil
		}
		outcome = IdleFailed
		if err := m.fail(run, ReasonStalled); err != nil {
			return err
		}
		return m.promote()
	})
	return outcome, err
}

// AgentBrief reads the brief of a run that has not ended, for `mt context`.
func (s *Service) AgentBrief(ctx context.Context, run string) (brief.Brief, error) {
	var b brief.Brief
	err := s.runWrite(ctx, func(m *mutation) error {
		if _, err := m.agentRun(run); err != nil {
			return err
		}
		var err error
		b, err = LoadBrief(m.ctx, m.tx, run)
		return err
	})
	return b, err
}

// RunnerError records a runner problem with an open run in its history.
func (s *Service) RunnerError(ctx context.Context, runner, run, message string) error {
	return s.runnerEvent(ctx, runner, run, "error", message)
}

// RunnerOutput records what the runner's finish steps (test, merge, push,
// deploy) printed in the run's history.
func (s *Service) RunnerOutput(ctx context.Context, runner, run, body string) error {
	if strings.TrimSpace(body) == "" {
		return rejected("output is required")
	}
	return s.runnerEvent(ctx, runner, run, "action", body)
}

func (s *Service) runnerEvent(ctx context.Context, runner, run, kind, message string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run not found")
		}
		if terminal(current.State) && !(kind == "action" && current.State == "canceled") {
			return nil
		}
		return m.appendRunEvent(run, kind, message)
	})
}
