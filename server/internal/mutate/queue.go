package mutate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"my-ticket/server/internal/access"
)

const openRun = `deleted_at IS NULL AND state NOT IN ('succeeded', 'failed', 'canceled')`
const startableIssue = `i.status = 'todo' AND ` + runnableIssue

// runnableIssue is the start rule without the status: a rework or retry run
// may wait in the queue while its issue is in progress.
const runnableIssue = `i.deleted_at IS NULL
	AND b.deleted_at IS NULL AND b.enabled AND a.deleted_at IS NULL AND a.kind = 'bot'
	AND p.deleted_at IS NULL
	AND (b.runner_id IS NULL OR EXISTS (SELECT 1 FROM runners rn WHERE rn.id = b.runner_id AND rn.owner_id = a.owner_id))
	AND NOT EXISTS (
		SELECT 1 FROM relations rel JOIN issues blocker ON blocker.id = rel.issue_id
		WHERE rel.other_id = i.id AND rel.type = 'blocks' AND rel.deleted_at IS NULL
		AND blocker.deleted_at IS NULL AND blocker.status <> 'done'
	)`
const issueBotJoin = `JOIN bots b ON b.actor_id = i.assignee_id
	JOIN actors a ON a.id = b.actor_id JOIN projects p ON p.id = i.project_id`

// startableRun matches a queued or starting run r of issue i that may still
// start: promote picks from these, and a runner only gets one that still is.
const startableRun = `r.bot_id = i.assignee_id AND i.status IN ('todo', 'in_progress') AND ` + runnableIssue

func (m *mutation) ids(query string, args ...any) ([]string, error) {
	rows, err := m.tx.QueryContext(m.ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query affected IDs: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan affected ID: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read affected IDs: %w", err)
	}
	return ids, nil
}

// lastFailed matches issues whose latest attempt failed. They wait for a
// retry instead of starting again on their own (SPEC §2.2, §8.2).
const lastFailed = `EXISTS (SELECT 1 FROM runs lr WHERE lr.issue_id = i.id AND lr.deleted_at IS NULL AND lr.state = 'failed'
	AND lr.attempt = (SELECT MAX(attempt) FROM runs WHERE issue_id = i.id AND deleted_at IS NULL))`

func (m *mutation) schedule(filter string, args ...any) error {
	// Only the bots of whoever made this write start (SPEC §8.2), until
	// issues.run_by keeps who allowed each start (MY-91).
	starter, err := m.starter()
	if err != nil {
		return err
	}
	if starter != "" {
		filter = "(" + filter + ") AND a.owner_id = ?"
		args = append(args, starter)
	}
	ids, err := m.ids(`SELECT i.id FROM issues i `+issueBotJoin+` WHERE `+startableIssue+`
		AND NOT EXISTS (SELECT 1 FROM runs WHERE issue_id = i.id AND `+openRun+`) AND NOT `+lastFailed+`
		AND (`+filter+`) ORDER BY i.created_at, i.id`, args...)
	if err != nil {
		return err
	}
	for _, issue := range ids {
		if err := m.queueRun(issue, nil); err != nil {
			return err
		}
	}
	return m.promote()
}

// requeue queues the next attempt of an issue for a rework or a retry. It
// skips the status and last-failure checks of schedule, and reports false
// when the issue still cannot run (no enabled bot, open blockers, open run).
func (m *mutation) requeue(issue string, feedback any) (bool, error) {
	ids, err := m.ids(`SELECT i.id FROM issues i `+issueBotJoin+` WHERE `+runnableIssue+`
		AND NOT EXISTS (SELECT 1 FROM runs WHERE issue_id = i.id AND `+openRun+`) AND i.id = ?`, issue)
	if err != nil || len(ids) == 0 {
		return false, err
	}
	if err := m.queueRun(issue, feedback); err != nil {
		return false, err
	}
	return true, m.promote()
}

func (m *mutation) queueRun(issue string, feedback any) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate run ID: %w", err)
	}
	_, err = m.tx.ExecContext(m.ctx, `INSERT INTO runs (id, issue_id, bot_id, attempt, ade, model, effort, feedback, created_at)
		SELECT ?, i.id, b.actor_id, 1 + COALESCE((SELECT MAX(attempt) FROM runs WHERE issue_id = i.id), 0),
		b.ade, COALESCE(NULLIF(b.model, ''), NULLIF(i.assign_model, '')),
		COALESCE(NULLIF(b.effort, ''), NULLIF(i.assign_effort, '')), ?, ?
		FROM issues i JOIN bots b ON b.actor_id = i.assignee_id WHERE i.id = ?`, id.String(), feedback, m.now, issue)
	if err != nil {
		return fmt.Errorf("queue run: %w", err)
	}
	if err := m.record("runs", id.String(), "put"); err != nil {
		return err
	}
	// The new attempt works in the worktree and branch an earlier one left.
	if _, err := m.tx.ExecContext(m.ctx, `DELETE FROM run_leftovers WHERE run_id IN (SELECT id FROM runs WHERE issue_id = ?)`, issue); err != nil {
		return fmt.Errorf("drop earlier leftovers: %w", err)
	}
	// A new attempt answers any earlier failure of the issue.
	return m.resolveNotices(`issue_id = ? AND type = 'failed'`, issue)
}

func (m *mutation) scheduleDependents(blocker string) error {
	return m.schedule(`i.id IN (SELECT other_id FROM relations WHERE issue_id = ? AND type = 'blocks' AND deleted_at IS NULL)`, blocker)
}

// slots is how many more runs the account's bots may have going: its own
// max_running less its active runs (SPEC §8.2). Accounts never share slots.
func (m *mutation) slots(account string) (int64, error) {
	var free int64
	err := m.tx.QueryRowContext(m.ctx, `SELECT COALESCE((SELECT CAST(value AS INTEGER) FROM settings
		WHERE account_id = ?1 AND key = 'max_running' AND deleted_at IS NULL), 2) - (SELECT COUNT(*) FROM runs r
		JOIN actors a ON a.id = r.bot_id WHERE a.owner_id = ?1 AND r.deleted_at IS NULL AND r.state IN ('starting', 'running', 'finishing'))`,
		account).Scan(&free)
	if err != nil {
		return 0, fmt.Errorf("count free run slots: %w", err)
	}
	return free, nil
}

// runAccount is the account whose bot made a run.
func (m *mutation) runAccount(run string) (string, error) {
	return access.RunOwner(m.ctx, m.tx, run)
}

// reachable matches a run of issue i whose bot b can start now: its runner
// is connected, or the runner has no repository path for the project, which
// fails the run at dispatch whether or not the runner is there (SPEC §8.4).
const reachable = `(b.runner_id IN (SELECT value FROM json_each(?)) OR (b.runner_id IS NOT NULL AND NOT EXISTS (
	SELECT 1 FROM project_repos pr WHERE pr.project_id = i.project_id AND pr.runner_id = b.runner_id AND pr.deleted_at IS NULL)))`

// online is the JSON list of connected runners for reachable, or false when
// the service has no presence and every runner counts as connected.
func (m *mutation) online() (string, bool, error) {
	if m.presence == nil {
		return "", false, nil
	}
	ids := m.presence.Connected()
	if ids == nil {
		ids = []string{}
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return "", false, fmt.Errorf("encode connected runners: %w", err)
	}
	return string(data), true, nil
}

// promote starts queued runs while slots are free (SPEC §8.2). A run whose
// bot's runner is away waits in the queue without a slot, so the runs of
// other runners go first; one that reached starting before its runner took
// it goes back to the queue. A run the runner took keeps its slot until the
// runner's next hello settles it.
func (m *mutation) promote() error {
	online, known, err := m.online()
	if err != nil {
		return err
	}
	filter, args := "", []any{}
	if known {
		filter, args = ` AND `+reachable, []any{online}
		away, err := m.ids(`SELECT r.id FROM runs r JOIN issues i ON i.id = r.issue_id JOIN bots b ON b.actor_id = r.bot_id
			WHERE r.state = 'starting' AND r.runner_id IS NULL AND r.deleted_at IS NULL AND NOT `+reachable, online)
		if err != nil {
			return err
		}
		for _, id := range away {
			if err := m.update("runs", id, map[string]any{"state": "queued"}); err != nil {
				return err
			}
			if err := m.record("runs", id, "put"); err != nil {
				return err
			}
		}
	}
	// Each account's queue goes in the order its runs were made.
	accounts, err := m.ids(`SELECT DISTINCT a.owner_id FROM runs r JOIN actors a ON a.id = r.bot_id
		WHERE r.state = 'queued' AND r.deleted_at IS NULL AND a.owner_id IS NOT NULL ORDER BY a.owner_id`)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		free, err := m.slots(account)
		if err != nil {
			return err
		}
		if free <= 0 {
			continue
		}
		ids, err := m.ids(`SELECT r.id FROM runs r JOIN issues i ON i.id = r.issue_id `+issueBotJoin+`
			WHERE r.state = 'queued' AND r.deleted_at IS NULL AND a.owner_id = ? AND `+startableRun+filter+`
			ORDER BY r.created_at, r.id LIMIT ?`, append(append([]any{account}, args...), free)...)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := m.changeRunState(id, "starting"); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) ResumeQueue(ctx context.Context) error {
	return s.runWrite(ctx, func(m *mutation) error { return m.promote() })
}

func (s *Service) runWrite(ctx context.Context, apply func(*mutation) error) error {
	return s.store.Write(ctx, func(tx *sql.Tx) (bool, error) {
		m := s.mutation(ctx, tx)
		if err := apply(&m); err != nil {
			return false, err
		}
		return m.seq != 0 || m.eventWritten, nil
	})
}
