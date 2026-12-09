package mutate

import (
	"database/sql"
	"encoding/json"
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

// notifyPerson adds a people notice (assigned, mention or added) to another
// account's inbox (SPEC §11). An account never notifies itself, including
// through its own bot.
func (m *mutation) notifyPerson(kind, account, issueID, projectID, body string) error {
	if account == "" || account == m.account {
		return nil
	}
	generated, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate notice ID: %w", err)
	}
	id := generated.String()
	values := map[string]any{
		"id":          id,
		"type":        kind,
		"body":        firstLine(body),
		"in_terminal": false,
		"created_at":  m.now,
		"account_id":  account,
		"actor_id":    m.actor,
	}
	if issueID != "" {
		values["issue_id"] = issueID
	}
	if projectID != "" {
		values["project_id"] = projectID
	}
	if err := m.insert("notices", values); err != nil {
		return err
	}
	return m.record("notices", id, "put")
}

// notifyAssigned alerts a human member assigned to an issue by another account.
// Assigning a bot never opens this notice (a bot reports through review/question/failed).
func (m *mutation) notifyAssigned(issueID string, assignee any) error {
	target, _ := assignee.(string)
	if target == "" || target == m.account {
		return nil
	}
	var ok bool
	err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (
		SELECT 1 FROM actors a JOIN accounts acc ON acc.actor_id = a.id
		WHERE a.id = ? AND a.kind = 'human' AND a.deleted_at IS NULL AND acc.disabled_at IS NULL
	)`, target).Scan(&ok)
	if err != nil {
		return fmt.Errorf("check assigned person: %w", err)
	}
	if !ok {
		return nil
	}
	return m.notifyPerson("assigned", target, issueID, "", "")
}

// notifyRunCanceled alerts a bot's owner when another account cancels its run
// through run.cancel (SPEC §11). Self-cancels, assignee changes and member
// removals do not call this.
func (m *mutation) notifyRunCanceled(owner, issueID, runID, botID string) error {
	if owner == "" || owner == m.account {
		return nil
	}
	var ok bool
	err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (
		SELECT 1 FROM actors a JOIN accounts acc ON acc.actor_id = a.id
		WHERE a.id = ? AND a.kind = 'human' AND a.deleted_at IS NULL AND acc.disabled_at IS NULL
	)`, owner).Scan(&ok)
	if err != nil {
		return fmt.Errorf("check canceled run owner: %w", err)
	}
	if !ok {
		return nil
	}
	var botName string
	if err := m.tx.QueryRowContext(m.ctx, `SELECT name FROM actors WHERE id = ?`, botID).Scan(&botName); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read canceled run bot name: %w", err)
	}
	generated, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate notice ID: %w", err)
	}
	id := generated.String()
	if err := m.insert("notices", map[string]any{
		"id":          id,
		"type":        "canceled",
		"issue_id":    issueID,
		"run_id":      runID,
		"body":        firstLine(botName),
		"in_terminal": false,
		"created_at":  m.now,
		"account_id":  owner,
		"actor_id":    m.actor,
	}); err != nil {
		return err
	}
	return m.record("notices", id, "put")
}

// notifyMentions alerts project members newly mentioned as @login in a comment
// (SPEC §11). Editing a comment only alerts logins that were not in oldBody.
func (m *mutation) notifyMentions(issueID, oldBody, newBody string) error {
	fresh := extractMentions(newBody)
	if len(fresh) == 0 {
		return nil
	}
	prior := map[string]bool{}
	for _, login := range extractMentions(oldBody) {
		prior[login] = true
	}
	var added []string
	for _, login := range fresh {
		if !prior[login] {
			added = append(added, login)
		}
	}
	if len(added) == 0 {
		return nil
	}
	var project string
	if err := m.tx.QueryRowContext(m.ctx, `SELECT project_id FROM issues WHERE id = ?`, issueID).Scan(&project); err != nil {
		return fmt.Errorf("read comment project: %w", err)
	}
	for _, login := range added {
		if err := m.startMentionedBot(issueID, login); err != nil {
			return err
		}
		var account string
		err := m.tx.QueryRowContext(m.ctx, `SELECT a.id FROM project_members pm
			JOIN actors a ON a.id = pm.actor_id JOIN accounts acc ON acc.actor_id = a.id
			WHERE pm.project_id = ? AND pm.deleted_at IS NULL AND a.login = ? AND a.kind = 'human'
			AND a.deleted_at IS NULL AND acc.disabled_at IS NULL`, project, login).Scan(&account)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("find mentioned member: %w", err)
		}
		if err := m.notifyPerson("mention", account, issueID, "", newBody); err != nil {
			return err
		}
	}
	return nil
}

// startMentionedBot starts a run when a person mentions one of their own bots
// by name on an issue that is waiting (SPEC §8.2 rule 6, §13.5): the issue goes
// to that bot as todo and the comment is part of the brief it reads. Anyone
// else's bot, a disabled bot, a bot's own comment and an issue already worked on
// are a plain mention. Whatever keeps the start from happening leaves the
// comment as it is, so the assignment runs inside a savepoint.
func (m *mutation) startMentionedBot(issueID, name string) error {
	if !m.person() {
		return nil
	}
	var bot string
	err := m.tx.QueryRowContext(m.ctx, `SELECT a.id FROM actors a JOIN bots b ON b.actor_id = a.id, issues i
		WHERE i.id = ? AND a.kind = 'bot' AND a.owner_id = ? AND a.name = ? AND a.deleted_at IS NULL
		AND b.deleted_at IS NULL AND b.enabled AND i.status IN ('backlog', 'todo')
		AND NOT EXISTS (SELECT 1 FROM runs WHERE issue_id = i.id AND `+openRun+`)`, issueID, m.account, name).Scan(&bot)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find mentioned bot: %w", err)
	}
	patch := object{"assignee_id": mustJSON(bot), "status": mustJSON("todo")}
	if _, err := m.tx.ExecContext(m.ctx, `SAVEPOINT mention_start`); err != nil {
		return fmt.Errorf("start mention savepoint: %w", err)
	}
	if err := m.patch("issue", "issues", issueID, patch); err != nil {
		if !IsRejected(err) {
			return err
		}
		if _, err := m.tx.ExecContext(m.ctx, `ROLLBACK TO mention_start`); err != nil {
			return fmt.Errorf("undo mention start: %w", err)
		}
	}
	if _, err := m.tx.ExecContext(m.ctx, `RELEASE mention_start`); err != nil {
		return fmt.Errorf("end mention savepoint: %w", err)
	}
	return nil
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// extractMentions returns unique @login handles outside code spans and fenced
// code blocks, matching the login grammar (SPEC §6.2: ^[a-z0-9-]{2,31}$).
func extractMentions(body string) []string {
	cleaned := stripCode(body)
	seen := map[string]bool{}
	var out []string
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] != '@' {
			continue
		}
		if i > 0 && isMentionPre(cleaned[i-1]) {
			continue
		}
		start := i + 1
		end := start
		for end < len(cleaned) && isLoginChar(cleaned[end]) {
			end++
		}
		n := end - start
		if n < 2 || n > 31 {
			continue
		}
		if end < len(cleaned) && isMentionPost(cleaned[end]) {
			continue
		}
		login := cleaned[start:end]
		if !seen[login] {
			seen[login] = true
			out = append(out, login)
		}
		i = end - 1
	}
	return out
}

func isLoginChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-'
}

func isMentionPre(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '.' || b == '_' || b == '-'
}

func isMentionPost(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

// stripCode blanks out fenced code blocks and inline code spans so @handles in
// snippets or logs do not trigger mentions.
func stripCode(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] == '`' {
			ticks := 0
			for i+ticks < len(s) && s[i+ticks] == '`' {
				ticks++
			}
			// Fenced block at start of line (3+ backticks).
			if ticks >= 3 && (i == 0 || s[i-1] == '\n') {
				j := i + ticks
				for j < len(s) {
					if s[j] == '\n' {
						k := j + 1
						closeTicks := 0
						for k+closeTicks < len(s) && s[k+closeTicks] == '`' {
							closeTicks++
						}
						if closeTicks >= ticks {
							j = k + closeTicks
							break
						}
					}
					j++
				}
				b.WriteByte(' ')
				i = j
				continue
			}
			// Inline code span.
			end := strings.Index(s[i+ticks:], strings.Repeat("`", ticks))
			if end >= 0 {
				b.WriteByte(' ')
				i = i + ticks + end + ticks
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func firstLine(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > 120 {
			return string(runes[:119]) + "…"
		}
		return line
	}
	return ""
}
