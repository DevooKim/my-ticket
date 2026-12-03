package mutate

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// Inbox items (SPEC §2.1, §10.2): review requests, questions and failures.
// The server opens and closes them; a person only reads or dismisses them.

// noticeFor returns the person who reviews the run's issue, or "" when a bot
// reviews it. A bot reviews the sub-issues it made (SPEC §2.2), so their news
// stays out of the inbox.
func (m *mutation) noticeFor(run string) (issue, person string, err error) {
	var reviewer, kind string
	err = m.tx.QueryRowContext(m.ctx, `SELECT i.id, a.id, a.kind FROM runs r JOIN issues i ON i.id = r.issue_id
		JOIN actors a ON a.id = i.reviewer_id WHERE r.id = ?`, run).Scan(&issue, &reviewer, &kind)
	if err != nil {
		return "", "", fmt.Errorf("read notice reviewer: %w", err)
	}
	if kind != "human" {
		return issue, "", nil
	}
	return issue, reviewer, nil
}

// openNotice adds an inbox item for a run, or updates the open one of the
// same kind. join appends the text instead of replacing it (several asks
// wait for one answer).
func (m *mutation) openNotice(kind, run, body string, inTerminal, join bool) error {
	issue, person, err := m.noticeFor(run)
	if err != nil {
		return err
	}
	if person == "" {
		return m.childNews(kind, issue, run, body, inTerminal)
	}
	body = strings.TrimSpace(body)
	var id, prior string
	err = m.tx.QueryRowContext(m.ctx, `SELECT id, body FROM notices WHERE run_id = ? AND type = ? AND in_terminal = ?
		AND resolved_at IS NULL AND deleted_at IS NULL`, run, kind, inTerminal).Scan(&id, &prior)
	switch {
	case err == nil:
		if join && prior != "" {
			body = prior + "\n" + body
		}
		if err := m.update("notices", id, map[string]any{"body": body, "read_at": nil}); err != nil {
			return err
		}
	case errors.Is(err, sql.ErrNoRows):
		generated, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("generate notice ID: %w", err)
		}
		id = generated.String()
		if err := m.insert("notices", map[string]any{
			"id": id, "type": kind, "issue_id": issue, "run_id": run, "body": body, "in_terminal": inTerminal, "created_at": m.now,
			// The reviewer's inbox (SPEC §6.1).
			"account_id": person,
		}); err != nil {
			return err
		}
	default:
		return fmt.Errorf("read open notice: %w", err)
	}
	return m.record("notices", id, "put")
}

// resolveNotices closes open items matching filter, e.g. `run_id = ? AND type = 'review'`.
func (m *mutation) resolveNotices(filter string, args ...any) error {
	ids, err := m.ids(`SELECT id FROM notices WHERE resolved_at IS NULL AND deleted_at IS NULL AND `+filter+` ORDER BY id`, args...)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := m.update("notices", id, map[string]any{"resolved_at": m.now}); err != nil {
			return err
		}
		if err := m.record("notices", id, "put"); err != nil {
			return err
		}
	}
	return nil
}

// notice handles notice.read and notice.resolve (closing a failure from the inbox).
func (m *mutation) notice(action string, args object) error {
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return rejected("unexpected notice arguments")
	}
	// An inbox item is its account's only (SPEC §13.3), and only its person handles it.
	var resolved, read sql.NullString
	err = m.tx.QueryRowContext(m.ctx, `SELECT resolved_at, read_at FROM notices WHERE id = ? AND account_id = ? AND deleted_at IS NULL`,
		id, m.account).Scan(&resolved, &read)
	if errors.Is(err, sql.ErrNoRows) {
		return rejected("notice not found")
	}
	if err != nil {
		return fmt.Errorf("read notice: %w", err)
	}
	if !m.person() {
		return rejected("only the reviewer can handle a notice")
	}
	var values map[string]any
	switch action {
	case "read":
		if read.Valid {
			return nil
		}
		values = map[string]any{"read_at": m.now}
	case "resolve":
		if resolved.Valid {
			return nil
		}
		values = map[string]any{"resolved_at": m.now}
	default:
		return rejected("unknown notice mutation")
	}
	if err := m.update("notices", id, values); err != nil {
		return err
	}
	return m.record("notices", id, "put")
}
