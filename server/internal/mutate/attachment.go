package mutate

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// Uploads attach to the issue first; the comment that quotes the image claims it afterwards.
var attachmentRef = regexp.MustCompile(`/api/attachments/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/file`)

func (m *mutation) claimAttachments(commentID, issueID, body string) error {
	seen := map[string]bool{}
	for _, match := range attachmentRef.FindAllStringSubmatch(body, -1) {
		id := match[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		result, err := m.tx.ExecContext(m.ctx, `UPDATE attachments SET comment_id = ?
			WHERE id = ? AND issue_id = ? AND comment_id IS NULL AND deleted_at IS NULL`, commentID, id, issueID)
		if err != nil {
			return fmt.Errorf("claim attachment: %w", err)
		}
		if n, err := result.RowsAffected(); err == nil && n > 0 {
			if err := m.record("attachments", id, "put"); err != nil {
				return err
			}
		}
	}
	return nil
}

// dropAttachments marks an issue's (or one comment's) files deleted; the file sweeper removes the bytes.
// A file the issue description or another comment still quotes stays, so deleting one comment never breaks another place.
func (m *mutation) dropAttachments(issueID, commentID string) error {
	query := "SELECT id FROM attachments WHERE issue_id = ? AND deleted_at IS NULL"
	args := []any{issueID}
	if commentID != "" {
		query += " AND comment_id = ?"
		args = append(args, commentID)
	}
	rows, err := m.tx.QueryContext(m.ctx, query, args...)
	if err != nil {
		return fmt.Errorf("list attachments: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("scan attachment: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("list attachments: %w", err)
	}
	if commentID != "" {
		// A file this comment quotes may belong to an earlier comment that is
		// already gone; it goes too once nothing else quotes it.
		quotedHere, err := m.quotedBy(issueID, commentID)
		if err != nil {
			return err
		}
		for _, id := range quotedHere {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	for _, id := range ids {
		if commentID != "" {
			quoted, err := m.quoted(issueID, commentID, id)
			if err != nil {
				return err
			}
			if quoted {
				continue
			}
		}
		if _, err := m.tx.ExecContext(m.ctx, "UPDATE attachments SET deleted_at = ? WHERE id = ?", m.now, id); err != nil {
			return fmt.Errorf("delete attachment: %w", err)
		}
		if err := m.record("attachments", id, "delete"); err != nil {
			return err
		}
	}
	return nil
}

// quotedBy lists the live files of the issue that a comment's body quotes.
func (m *mutation) quotedBy(issueID, commentID string) ([]string, error) {
	var body string
	if err := m.tx.QueryRowContext(m.ctx, "SELECT body FROM comments WHERE id = ?", commentID).Scan(&body); err != nil {
		return nil, fmt.Errorf("read comment body: %w", err)
	}
	var ids []string
	for _, match := range attachmentRef.FindAllStringSubmatch(body, -1) {
		var live bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM attachments WHERE id = ? AND issue_id = ? AND deleted_at IS NULL)`,
			match[1], issueID).Scan(&live); err != nil {
			return nil, fmt.Errorf("check quoted attachment: %w", err)
		}
		if live && !slices.Contains(ids, match[1]) {
			ids = append(ids, match[1])
		}
	}
	return ids, nil
}

func (m *mutation) quoted(issueID, exceptComment, attachmentID string) (bool, error) {
	var count int
	err := m.tx.QueryRowContext(m.ctx, `SELECT
		(SELECT COUNT(*) FROM issues WHERE id = ? AND deleted_at IS NULL AND instr(description, ?) > 0) +
		(SELECT COUNT(*) FROM comments WHERE issue_id = ? AND id != ? AND deleted_at IS NULL AND instr(body, ?) > 0)`,
		issueID, "/api/attachments/"+attachmentID+"/", issueID, exceptComment, "/api/attachments/"+attachmentID+"/").Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check attachment references: %w", err)
	}
	return count > 0, nil
}

func (m *mutation) commentIssue(commentID string) (string, error) {
	var issueID string
	err := m.tx.QueryRowContext(m.ctx, "SELECT issue_id FROM comments WHERE id = ?", commentID).Scan(&issueID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read comment issue: %w", err)
	}
	return issueID, nil
}
