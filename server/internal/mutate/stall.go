package mutate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"my-ticket/server/internal/brief"
)

// An orchestrator waiting for its sub-issues wakes only on their news. When
// none of them moves by itself, no news comes (SPEC §9): it is told which
// ones are stuck and why, and when it stops again on the same picture the
// person gets a question.

// CheckStalls looks at every run waiting for its sub-issues; q reads which.
func (s *Service) CheckStalls(ctx context.Context, q rowsQuerier) error {
	ids, err := func() ([]string, error) {
		rows, err := q.QueryContext(ctx, `SELECT id FROM runs WHERE state = 'waiting_children' AND deleted_at IS NULL ORDER BY id`)
		if err != nil {
			return nil, fmt.Errorf("read waiting runs: %w", err)
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, fmt.Errorf("scan waiting run: %w", err)
			}
			ids = append(ids, id)
		}
		return ids, rows.Err()
	}()
	if err != nil {
		return err
	}
	var failed []error
	for _, id := range ids {
		// One run that cannot be checked must not hold up the others.
		if err := s.runWrite(ctx, func(m *mutation) error { return m.checkStall(id) }); err != nil && !IsRejected(err) {
			failed = append(failed, fmt.Errorf("check stall of run %s: %w", id, err))
		}
	}
	return errors.Join(failed...)
}

// stuckChild is an open sub-issue and, when it does not move by itself, why.
type stuckChild struct {
	key, reason, hint string
}

// stuckChildren lists why each open sub-issue of an issue waits on someone.
// moving is set when one of them moves by itself: its news will come.
func (m *mutation) stuckChildren(issue string) (stuck []stuckChild, open int, moving bool, err error) {
	rows, err := m.tx.QueryContext(m.ctx, `SELECT p.key || '-' || COALESCE(c.number, '…'), c.status, rv.kind,
		COALESCE(a.kind, ''), COALESCE(b.enabled AND b.deleted_at IS NULL AND a.deleted_at IS NULL, 0),
		COALESCE(c.run_by = a.owner_id, 0), COALESCE(lr.state, ''), (SELECT COUNT(*) FROM run_asks k WHERE k.run_id = lr.id AND k.answer_id IS NULL),
		COALESCE((SELECT group_concat(bp.key || '-' || bl.number, ', ') FROM relations rel JOIN issues bl ON bl.id = rel.issue_id
			JOIN projects bp ON bp.id = bl.project_id WHERE rel.other_id = c.id AND rel.type = 'blocks' AND rel.deleted_at IS NULL
			AND bl.deleted_at IS NULL AND bl.status <> 'done'), '')
		FROM issues c JOIN projects p ON p.id = c.project_id JOIN actors rv ON rv.id = c.reviewer_id
		LEFT JOIN actors a ON a.id = c.assignee_id LEFT JOIN bots b ON b.actor_id = c.assignee_id
		LEFT JOIN runs lr ON lr.id = (SELECT id FROM runs WHERE issue_id = c.id AND deleted_at IS NULL ORDER BY attempt DESC LIMIT 1)
		WHERE c.parent_id = ? AND `+openChild+` ORDER BY c.number, c.id`, issue)
	if err != nil {
		return nil, 0, false, fmt.Errorf("read sub-issues: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var key, status, reviewer, assignee, run, blockers string
		var enabled, allowed bool
		var asks int
		if err := rows.Scan(&key, &status, &reviewer, &assignee, &enabled, &allowed, &run, &asks, &blockers); err != nil {
			return nil, 0, false, fmt.Errorf("scan sub-issue: %w", err)
		}
		open++
		c := stuckChild{key: key}
		// A person who reviews the sub-issue has it in the inbox.
		person := reviewer == "human"
		switch run {
		case "queued", "starting", "running", "waiting_children", "finishing":
			moving = true
			continue
		case "reviewing":
			if person {
				moving = true
				continue
			}
			c.reason, c.hint = "확인 대기", "`mt approve "+key+"` 또는 `mt rework "+key+" \"의견\"`"
		case "waiting":
			switch {
			case person:
				moving = true
				continue
			case asks > 0:
				c.reason, c.hint = "답변 대기", "`mt answer "+key+" \"답\"`"
			default:
				c.reason, c.hint = "터미널에서 확인 필요", "사람이 그 터미널에서 답해야 한다"
			}
		case "failed":
			if person {
				moving = true
				continue
			}
			c.reason, c.hint = "실패", "`mt issue update "+key+" --status canceled`로 닫고 새 하위 이슈를 만든다"
		}
		if c.reason == "" {
			switch {
			case status == "backlog":
				c.reason = "백로그"
			case assignee == "":
				c.reason = "담당자 없음"
			case assignee != "bot":
				c.reason = "담당자가 사람"
			case !enabled:
				c.reason = "담당 봇 꺼짐"
			case status != "todo":
				c.reason = "실행 취소됨"
			case !allowed:
				// Another member's edit took the start back (SPEC §8.2).
				c.reason = "봇 주인이 시작해야 함"
			case blockers != "":
				c.reason = "선행 이슈 " + blockers
			case run == "":
				// The queue starts it.
				moving = true
				continue
			default:
				// A canceled run is not queued again until the issue changes.
				c.reason = "실행 취소됨"
			}
		}
		stuck = append(stuck, c)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, fmt.Errorf("iterate sub-issues: %w", err)
	}
	return stuck, open, moving, nil
}

// checkStall tells a run waiting for its sub-issues that none will send news,
// once per picture of them, and asks the person when the run stops again on
// the same picture after reading it.
func (m *mutation) checkStall(run string) error {
	current, err := m.getRun(run)
	if err != nil || current.State != "waiting_children" {
		return err
	}
	var pending bool
	if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM run_news WHERE run_id = ? AND delivered_at IS NULL)`,
		run).Scan(&pending); err != nil {
		return fmt.Errorf("check pending news: %w", err)
	}
	if pending {
		// That news wakes it.
		return nil
	}
	stuck, open, moving, err := m.stuckChildren(current.IssueID)
	if err != nil {
		return err
	}
	if moving {
		// Their news wakes it; a later stall is new.
		if _, err := m.tx.ExecContext(m.ctx, `DELETE FROM run_stalls WHERE run_id = ?`, run); err != nil {
			return fmt.Errorf("clear stall: %w", err)
		}
		return nil
	}
	var report, news string
	if open == 0 {
		// The last one closed without news, e.g. one that a person reviewed.
		report, news = brief.NewsAllDone, brief.NewsAllDone
	} else {
		reasons := make([]string, len(stuck))
		lines := make([]string, len(stuck))
		for i, c := range stuck {
			reasons[i] = "- " + c.key + " " + c.reason
			lines[i] = reasons[i]
			if c.hint != "" {
				lines[i] += ": " + c.hint
			}
		}
		report, news = brief.Stalled(reasons), brief.NewsStalled(lines)
	}
	var told, newsID string
	var asked sql.NullString
	err = m.tx.QueryRowContext(m.ctx, `SELECT report, news_id, asked_at FROM run_stalls WHERE run_id = ?`, run).Scan(&told, &newsID, &asked)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && told != report):
		id, err := m.queueNewsID(run, news)
		if err != nil {
			return err
		}
		if _, err := m.tx.ExecContext(m.ctx, `INSERT INTO run_stalls (run_id, report, news_id) VALUES (?, ?, ?)
			ON CONFLICT (run_id) DO UPDATE SET report = excluded.report, news_id = excluded.news_id, asked_at = NULL`,
			run, report, id); err != nil {
			return fmt.Errorf("record stall: %w", err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("read stall: %w", err)
	}
	if asked.Valid || open == 0 {
		// The person knows; anything that changes the picture comes as news.
		return nil
	}
	// It read the news and stopped again without changing anything.
	m.actor = current.BotID
	if err := m.resume(run); err != nil {
		return err
	}
	if err := m.ask(run, "running", report); err != nil {
		return err
	}
	if _, err := m.tx.ExecContext(m.ctx, `UPDATE run_stalls SET asked_at = ? WHERE run_id = ?`, m.now, run); err != nil {
		return fmt.Errorf("record stall question: %w", err)
	}
	return m.promote()
}
