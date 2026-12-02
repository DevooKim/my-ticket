package mutate

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"

	"my-ticket/server/internal/db"
)

const openRun = `deleted_at IS NULL AND state NOT IN ('succeeded', 'failed', 'canceled')`
const activeRun = `deleted_at IS NULL AND state IN ('starting', 'running', 'finishing')`
const startableIssue = `i.deleted_at IS NULL AND i.status = 'todo'
	AND b.deleted_at IS NULL AND b.enabled AND a.deleted_at IS NULL AND a.kind = 'bot'
	AND p.deleted_at IS NULL
	AND NOT EXISTS (
		SELECT 1 FROM relations rel JOIN issues blocker ON blocker.id = rel.issue_id
		WHERE rel.other_id = i.id AND rel.type = 'blocks' AND rel.deleted_at IS NULL
		AND blocker.deleted_at IS NULL AND blocker.status <> 'done'
	)`
const issueBotJoin = `JOIN bots b ON b.actor_id = i.assignee_id
	JOIN actors a ON a.id = b.actor_id JOIN projects p ON p.id = i.project_id`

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

func (m *mutation) schedule(filter string, args ...any) error {
	ids, err := m.ids(`SELECT i.id FROM issues i `+issueBotJoin+` WHERE `+startableIssue+`
		AND NOT EXISTS (SELECT 1 FROM runs WHERE issue_id = i.id AND `+openRun+`)
		AND (`+filter+`) ORDER BY i.created_at, i.id`, args...)
	if err != nil {
		return err
	}
	for _, issue := range ids {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("generate run ID: %w", err)
		}
		_, err = m.tx.ExecContext(m.ctx, `INSERT INTO runs (id, issue_id, bot_id, attempt, ade, model, effort, created_at)
			SELECT ?, i.id, b.actor_id, 1 + COALESCE((SELECT MAX(attempt) FROM runs WHERE issue_id = i.id), 0),
			b.ade, COALESCE(NULLIF(b.model, ''), NULLIF(i.assign_model, '')),
			COALESCE(NULLIF(b.effort, ''), NULLIF(i.assign_effort, '')), ?
			FROM issues i JOIN bots b ON b.actor_id = i.assignee_id WHERE i.id = ?`, id.String(), m.now, issue)
		if err != nil {
			return fmt.Errorf("queue run: %w", err)
		}
		if err := m.record("runs", id.String(), "put"); err != nil {
			return err
		}
	}
	return m.promote()
}

func (m *mutation) scheduleDependents(blocker string) error {
	return m.schedule(`i.id IN (SELECT other_id FROM relations WHERE issue_id = ? AND type = 'blocks' AND deleted_at IS NULL)`, blocker)
}

func (m *mutation) slots() (int64, error) {
	var free int64
	err := m.tx.QueryRowContext(m.ctx, `SELECT COALESCE((SELECT CAST(value AS INTEGER) FROM settings
		WHERE key = 'max_running' AND deleted_at IS NULL), 2) - COUNT(*) FROM runs WHERE `+activeRun).Scan(&free)
	if err != nil {
		return 0, fmt.Errorf("count free run slots: %w", err)
	}
	return free, nil
}

func (m *mutation) promote() error {
	free, err := m.slots()
	if err != nil || free <= 0 {
		return err
	}
	ids, err := m.ids(`SELECT r.id FROM runs r JOIN issues i ON i.id = r.issue_id `+issueBotJoin+`
		WHERE r.state = 'queued' AND r.deleted_at IS NULL AND r.bot_id = i.assignee_id AND `+startableIssue+`
		ORDER BY r.created_at, r.id LIMIT ?`, free)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := m.changeRunState(id, "starting"); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ResumeQueue(ctx context.Context) error {
	return s.runWrite(ctx, func(m *mutation) error { return m.promote() })
}

func (s *Service) runWrite(ctx context.Context, apply func(*mutation) error) error {
	return s.store.Write(ctx, func(tx *sql.Tx) (bool, error) {
		m := mutation{ctx: ctx, tx: tx, q: db.New(tx), now: time.Now().UTC().Format(db.TimestampLayout)}
		if err := apply(&m); err != nil {
			return false, err
		}
		return m.seq != 0 || m.eventWritten, nil
	})
}
