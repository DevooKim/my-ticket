package mutate

import (
	"context"
	"fmt"
	"strings"
)

// Cleanup is an ended run whose terminal the runner should remove.
type Cleanup struct {
	Run   string
	Issue string
}

// PendingCleanups lists a runner's ended runs whose terminals are no longer
// worth reading (SPEC §8.6): a canceled run's at once, unless a rework took
// the terminal over, and a failed run's once its issue is closed or tried
// again. A succeeded run's terminals go with the finish steps.
func PendingCleanups(ctx context.Context, q rowsQuerier, runner string) ([]Cleanup, error) {
	rows, err := q.QueryContext(ctx, `SELECT o.id, p.key || '-' || i.number FROM runs o
		JOIN issues i ON i.id = o.issue_id JOIN projects p ON p.id = i.project_id
		WHERE o.runner_id = ? AND o.deleted_at IS NULL AND COALESCE(o.terminal, '') != '' AND i.number IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM run_cleanups c WHERE c.run_id = o.id)
		AND ((o.state = 'canceled' AND NOT (`+handover+`))
			OR (o.state = 'failed' AND (i.deleted_at IS NOT NULL OR i.status IN ('done', 'canceled')
				OR EXISTS (SELECT 1 FROM runs n WHERE n.issue_id = o.issue_id AND n.attempt > o.attempt AND n.deleted_at IS NULL))))
		ORDER BY o.created_at, o.id`, runner)
	if err != nil {
		return nil, fmt.Errorf("read pending cleanups: %w", err)
	}
	defer rows.Close()
	var out []Cleanup
	for rows.Next() {
		var c Cleanup
		if err := rows.Scan(&c.Run, &c.Issue); err != nil {
			return nil, fmt.Errorf("scan pending cleanup: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending cleanups: %w", err)
	}
	return out, nil
}

// TerminalRemoved records that the runner removed an ended run's terminal.
func (s *Service) TerminalRemoved(ctx context.Context, runner, run string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run belongs to another runner")
		}
		if !terminal(current.State) {
			return rejected("run has not ended")
		}
		if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO run_cleanups (run_id, removed_at) VALUES (?, ?) ON CONFLICT (run_id) DO NOTHING`,
			run, m.now); err != nil {
			return fmt.Errorf("record removed terminal: %w", err)
		}
		return nil
	})
}

// Leftover messages in the run history (SPEC §10.6).
const (
	leftoverRetry   = " · 다시 시도합니다"
	leftoverCleaned = "워크트리와 브랜치 정리됨"
)

// leftover records a succeeded run whose worktree or branch cleanup failed
// after the merge. The run stays succeeded; the runner is asked again.
func (m *mutation) leftover(run, reason string) error {
	if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO run_leftovers (run_id, reason, created_at) VALUES (?, ?, ?)
		ON CONFLICT (run_id) DO NOTHING`, run, reason, m.now); err != nil {
		return fmt.Errorf("record leftover cleanup: %w", err)
	}
	return m.appendRunEvent(run, "error", reason+leftoverRetry)
}

// PendingLeftovers lists a runner's succeeded runs whose worktree and branch
// cleanup is still owed. A later attempt of the issue drops it.
func PendingLeftovers(ctx context.Context, q rowsQuerier, runner string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT o.id FROM run_leftovers l JOIN runs o ON o.id = l.run_id
		WHERE o.runner_id = ? AND o.state = 'succeeded' AND o.deleted_at IS NULL ORDER BY o.created_at, o.id`, runner)
	if err != nil {
		return nil, fmt.Errorf("read pending leftovers: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var run string
		if err := rows.Scan(&run); err != nil {
			return nil, fmt.Errorf("scan pending leftover: %w", err)
		}
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending leftovers: %w", err)
	}
	return out, nil
}

// LeftoverCleaned records the runner's answer to a cleanup asked again: the
// worktree and branch are gone, or body says why they stay.
func (s *Service) LeftoverCleaned(ctx context.Context, runner, run, body string) error {
	return s.runWrite(ctx, func(m *mutation) error {
		current, err := m.getRun(run)
		if err != nil {
			return err
		}
		if current.RunnerID.String != runner {
			return rejected("run belongs to another runner")
		}
		result, err := m.tx.ExecContext(m.ctx, `DELETE FROM run_leftovers WHERE run_id = ?`, run)
		if err != nil {
			return fmt.Errorf("clear leftover cleanup: %w", err)
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			// Answered already, or a later attempt took the worktree over.
			return err
		}
		body = strings.TrimSpace(body)
		if body == "" {
			body = leftoverCleaned
		}
		return m.appendRunEvent(run, "action", body)
	})
}
