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
)

// Sub-issues that a bot made are reviewed by that bot (SPEC §9). Their news
// goes to its terminal instead of the inbox, through run_news: the runner
// types each line in, and the delivery wakes a run waiting for its children.

// openChild matches sub-issues of `parent` that are not closed yet.
const openChild = `c.deleted_at IS NULL AND c.status NOT IN ('done', 'canceled')`

// intoParent matches a run r of issue i whose branch grew from the branch of
// i's parent issue; it goes back there and nowhere else.
const intoParent = `i.parent_id IS NOT NULL AND r.base_branch IN (SELECT pr.branch FROM runs pr
	WHERE pr.issue_id = i.parent_id AND pr.branch IS NOT NULL AND pr.deleted_at IS NULL)`

// reviewingRun finds the open run of a sub-issue's reviewer bot on the parent
// issue, the terminal that hears the sub-issue's news. A person, or a bot with
// no open run there, gets "" and no news.
func (m *mutation) reviewingRun(issue string) (key, run string, err error) {
	var number sql.NullInt64
	var project string
	err = m.tx.QueryRowContext(m.ctx, `SELECT p.key, i.number, COALESCE((SELECT r.id FROM runs r
			WHERE r.issue_id = i.parent_id AND r.bot_id = i.reviewer_id AND r.deleted_at IS NULL
			AND r.state NOT IN ('succeeded', 'failed', 'canceled') ORDER BY r.attempt DESC LIMIT 1), '')
		FROM issues i JOIN projects p ON p.id = i.project_id JOIN actors a ON a.id = i.reviewer_id
		WHERE i.id = ? AND i.parent_id IS NOT NULL AND a.kind = 'bot'`, issue).Scan(&project, &number, &run)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("read reviewing run: %w", err)
	}
	return fmt.Sprintf("%s-%d", project, number.Int64), run, nil
}

// queueNews leaves text for a run's terminal.
func (m *mutation) queueNews(run, text string) error {
	_, err := m.queueNewsID(run, text)
	return err
}

func (m *mutation) queueNewsID(run, text string) (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("generate news ID: %w", err)
	}
	if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO run_news (id, run_id, body, created_at) VALUES (?, ?, ?, ?)`,
		id.String(), run, text, m.now); err != nil {
		return "", fmt.Errorf("queue news: %w", err)
	}
	// Committed bookkeeping must wake the hub even without a synced change.
	m.eventWritten = true
	return id.String(), nil
}

// childNews tells a sub-issue's reviewer bot what an inbox item would have
// told a person: a review request, a failure or a question.
func (m *mutation) childNews(kind, issue, run, body string, inTerminal bool) error {
	key, target, err := m.reviewingRun(issue)
	if err != nil || target == "" {
		return err
	}
	var text string
	switch {
	case kind == "review":
		var branch sql.NullString
		if err := m.tx.QueryRowContext(m.ctx, `SELECT branch FROM runs WHERE id = ?`, run).Scan(&branch); err != nil {
			return fmt.Errorf("read sub-issue branch: %w", err)
		}
		text = brief.NewsReview(key, branch.String, body)
	case kind == "failed":
		text = brief.NewsFailed(key, body)
	case inTerminal:
		text = brief.NewsDialog(key, body)
	default:
		text = brief.NewsQuestion(key, body)
	}
	return m.queueNews(target, text)
}

// cancelNews tells the bot that reviews a sub-issue when someone other than
// that bot ends the sub-issue's run: the person would otherwise change its
// plan unseen.
func (m *mutation) cancelNews(run string) error {
	current, err := m.getRun(run)
	if err != nil {
		return err
	}
	issue, err := m.q.GetIssue(m.ctx, current.IssueID)
	if err != nil {
		return fmt.Errorf("read canceled run's issue: %w", err)
	}
	if terminal(current.State) {
		return nil
	}
	steps, err := m.stepsIn(issue)
	if err != nil || !steps {
		return err
	}
	return m.newsToReviewer(issue.ID, brief.NewsCanceled)
}

// reassignNews tells the bot that reviews a sub-issue when a person changed
// its assignee, noting a new run only when one was actually scheduled.
func (m *mutation) reassignNews(issue db.Issue, assignee any, started bool) error {
	steps, err := m.stepsIn(issue)
	if err != nil || !steps {
		return err
	}
	name := "담당자 없음"
	if id, ok := assignee.(string); ok && id != "" {
		if err := m.tx.QueryRowContext(m.ctx, `SELECT name FROM actors WHERE id = ?`, id).Scan(&name); err != nil {
			return fmt.Errorf("read new assignee: %w", err)
		}
	}
	return m.newsToReviewer(issue.ID, func(key string) string { return brief.NewsReassigned(key, name, started) })
}

// childClosed wakes the reviewer bot when the last open sibling of a
// bot-reviewed sub-issue is done or canceled: nothing else would, since a
// merge finishes after the bot already ended its turn.
func (m *mutation) childClosed(issue string) error {
	_, target, err := m.reviewingRun(issue)
	if err != nil || target == "" {
		return err
	}
	var open bool
	if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM issues c JOIN issues i ON c.parent_id = i.parent_id
		WHERE i.id = ? AND `+openChild+`)`, issue).Scan(&open); err != nil {
		return fmt.Errorf("check open sub-issues: %w", err)
	}
	if open {
		return nil
	}
	return m.queueNews(target, brief.NewsAllDone)
}

// openChildren lists the keys of an issue's sub-issues that are not closed.
func (m *mutation) openChildren(issue string) ([]string, error) {
	return m.ids(`SELECT p.key || '-' || COALESCE(c.number, '…') FROM issues c JOIN projects p ON p.id = c.project_id
		WHERE c.parent_id = ? AND `+openChild+` ORDER BY c.number, c.id`, issue)
}

// waitsForChildren reports whether a run belongs to an orchestrator whose
// issue still has open sub-issues.
func (m *mutation) waitsForChildren(run string) (bool, error) {
	var waits bool
	err := m.tx.QueryRowContext(m.ctx, `SELECT b.role = 'orchestrator' AND EXISTS (SELECT 1 FROM issues c
		WHERE c.parent_id = r.issue_id AND `+openChild+`)
		FROM runs r JOIN bots b ON b.actor_id = r.bot_id WHERE r.id = ?`, run).Scan(&waits)
	if err != nil {
		return false, fmt.Errorf("check waiting for sub-issues: %w", err)
	}
	return waits, nil
}

// cancelChildren ends the open runs of an issue's sub-issues along with the
// issue's own run (SPEC §9).
func (m *mutation) cancelChildren(issue string) error {
	ids, err := m.ids(`SELECT r.id FROM runs r JOIN issues c ON c.id = r.issue_id WHERE c.parent_id = ?
		AND r.deleted_at IS NULL AND r.state NOT IN ('succeeded', 'failed', 'canceled') ORDER BY r.id`, issue)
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

// holdChildren moves an issue's sub-issues that wait to start (`todo`) to
// the backlog when the issue's run is canceled (SPEC §9). Without that run
// nobody reviews them, yet they would start on the next edit or once their
// blocker is done. A person moves them back to start them.
func (m *mutation) holdChildren(issue string) error {
	ids, err := m.ids(`SELECT id FROM issues WHERE parent_id = ? AND deleted_at IS NULL AND status = 'todo'
		ORDER BY number, id`, issue)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := m.patchIssue(id, map[string]any{"status": "backlog"}); err != nil {
			return err
		}
	}
	return nil
}

// News is a line waiting to be typed into a run's terminal.
type News struct {
	ID   string
	Run  string
	Body string
}

// PendingNews lists news for a runner's runs that are at work or waiting for
// their children. A run waiting for a person's answer hears it afterwards.
func PendingNews(ctx context.Context, q rowsQuerier, runner string) ([]News, error) {
	rows, err := q.QueryContext(ctx, `SELECT n.id, n.run_id, n.body FROM run_news n JOIN runs r ON r.id = n.run_id
		WHERE r.runner_id = ? AND r.deleted_at IS NULL AND r.state IN ('running', 'waiting_children') AND n.delivered_at IS NULL
		ORDER BY n.created_at, n.id`, runner)
	if err != nil {
		return nil, fmt.Errorf("read pending news: %w", err)
	}
	defer rows.Close()
	var out []News
	for rows.Next() {
		var n News
		if err := rows.Scan(&n.ID, &n.Run, &n.Body); err != nil {
			return nil, fmt.Errorf("scan pending news: %w", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending news: %w", err)
	}
	return out, nil
}

// IsNews reports whether a delivered event is news rather than an answer.
func IsNews(ctx context.Context, q querier, id string) (bool, error) {
	var found bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM run_news WHERE id = ?)`, id).Scan(&found); err != nil {
		return false, fmt.Errorf("check news: %w", err)
	}
	return found, nil
}

// NewsDelivered records that news reached the terminal. A run waiting for
// its children goes back to running: its agent is reading the news.
func (s *Service) NewsDelivered(ctx context.Context, runner, run, id string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run not found")
		}
		if _, err := m.tx.ExecContext(m.ctx, `UPDATE run_news SET delivered_at = ? WHERE id = ? AND run_id = ? AND delivered_at IS NULL`,
			m.now, id, run); err != nil {
			return fmt.Errorf("record delivered news: %w", err)
		}
		// New input earns the agent a fresh reminder.
		if _, err := m.tx.ExecContext(m.ctx, `DELETE FROM run_nudges WHERE run_id = ?`, run); err != nil {
			return fmt.Errorf("reset idle reminder: %w", err)
		}
		m.eventWritten = true
		if current.State != "waiting_children" {
			return nil
		}
		return m.resume(run)
	})
}

// childrenNotDone refuses an orchestrator's mt done while sub-issues are open.
func (m *mutation) childrenNotDone(run string) error {
	var issue, role string
	if err := m.tx.QueryRowContext(m.ctx, `SELECT r.issue_id, b.role FROM runs r JOIN bots b ON b.actor_id = r.bot_id
		WHERE r.id = ?`, run).Scan(&issue, &role); err != nil {
		return fmt.Errorf("read run role: %w", err)
	}
	if role != "orchestrator" {
		return nil
	}
	open, err := m.openChildren(issue)
	if err != nil || len(open) == 0 {
		return err
	}
	return rejected("sub-issues are not done: " + strings.Join(open, ", "))
}
