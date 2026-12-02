package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Row is one table row as read for the REST API.
type Row = map[string]any

// ErrIssueNotFound is returned when no live issue has the given key or ID.
var ErrIssueNotFound = errors.New("issue not found")

// issueSelect adds the public key (PROJ-12). An issue whose project is gone has an empty key.
const issueSelect = `SELECT i.*, COALESCE(p.key || '-' || i.number, '') AS key
	FROM issues i LEFT JOIN projects p ON p.id = i.project_id AND p.deleted_at IS NULL`

const keyOfIssue = `(SELECT p.key || '-' || i.number FROM issues i
	JOIN projects p ON p.id = i.project_id AND p.deleted_at IS NULL WHERE i.id = %s AND i.deleted_at IS NULL)`

// SplitIssueKey splits "proj-12" into the project key and the issue number.
func SplitIssueKey(key string) (project string, number int64, ok bool) {
	project, raw, found := strings.Cut(strings.ToUpper(key), "-")
	number, err := strconv.ParseInt(raw, 10, 64)
	return project, number, found && err == nil && number > 0 && strconv.FormatInt(number, 10) == raw
}

// IssueFilter narrows ListIssues. Empty fields match everything.
type IssueFilter struct {
	Project  string // project key
	Status   string
	Assignee string // actor name or ID
	Parent   string // parent issue key
}

// ListIssues reads the live issues that match the filter, oldest first.
func (s *Store) ListIssues(ctx context.Context, f IssueFilter) ([]Row, error) {
	query := issueSelect + " WHERE i.deleted_at IS NULL"
	var args []any
	if f.Project != "" {
		query += " AND p.key = ?"
		args = append(args, strings.ToUpper(f.Project))
	}
	if f.Status != "" {
		query += " AND i.status = ?"
		args = append(args, f.Status)
	}
	if f.Assignee != "" {
		query += " AND i.assignee_id IN (SELECT id FROM actors WHERE deleted_at IS NULL AND (name = ? OR id = ?))"
		args = append(args, f.Assignee, f.Assignee)
	}
	if f.Parent != "" {
		project, number, ok := SplitIssueKey(f.Parent)
		if !ok {
			return []Row{}, nil
		}
		query += ` AND i.parent_id = (SELECT i2.id FROM issues i2 JOIN projects p2 ON p2.id = i2.project_id AND p2.deleted_at IS NULL
			WHERE p2.key = ? AND i2.number = ? AND i2.deleted_at IS NULL)`
		args = append(args, project, number)
	}
	return queryRows(ctx, s.conn, "issues", query+" ORDER BY i.rowid", args...)
}

// IssueByKey reads one live issue by its public key.
func (s *Store) IssueByKey(ctx context.Context, key string) (Row, error) {
	project, number, ok := SplitIssueKey(key)
	if !ok {
		return nil, ErrIssueNotFound
	}
	return s.oneIssue(ctx, s.conn, " WHERE p.key = ? AND i.number = ? AND i.deleted_at IS NULL", project, number)
}

// IssueByID reads one live issue by ID.
func (s *Store) IssueByID(ctx context.Context, id string) (Row, error) {
	return s.oneIssue(ctx, s.conn, " WHERE i.id = ? AND i.deleted_at IS NULL", id)
}

func (s *Store) oneIssue(ctx context.Context, q Querier, where string, args ...any) (Row, error) {
	rows, err := queryRows(ctx, q, "issues", issueSelect+where, args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrIssueNotFound
	}
	return rows[0], nil
}

// IssueDetail is an issue with the rows that hang off it.
type IssueDetail struct {
	Issue     Row
	Comments  []Row
	Children  []Row
	Relations []Row
}

// IssueDetailByKey reads an issue and its comments, sub-issues and relations from one snapshot.
func (s *Store) IssueDetailByKey(ctx context.Context, key string) (IssueDetail, error) {
	project, number, ok := SplitIssueKey(key)
	if !ok {
		return IssueDetail{}, ErrIssueNotFound
	}
	tx, err := s.conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return IssueDetail{}, fmt.Errorf("begin issue read: %w", err)
	}
	defer tx.Rollback()
	var d IssueDetail
	if d.Issue, err = s.oneIssue(ctx, tx, " WHERE p.key = ? AND i.number = ? AND i.deleted_at IS NULL", project, number); err != nil {
		return IssueDetail{}, err
	}
	id := d.Issue["id"]
	if d.Comments, err = queryRows(ctx, tx, "comments", "SELECT * FROM comments WHERE issue_id = ? AND deleted_at IS NULL ORDER BY rowid", id); err != nil {
		return IssueDetail{}, err
	}
	if d.Children, err = queryRows(ctx, tx, "issues", issueSelect+" WHERE i.parent_id = ? AND i.deleted_at IS NULL ORDER BY i.rowid", id); err != nil {
		return IssueDetail{}, err
	}
	relations := `SELECT r.*, ` + fmt.Sprintf(keyOfIssue, "r.issue_id") + ` AS issue_key, ` + fmt.Sprintf(keyOfIssue, "r.other_id") + ` AS other_key
		FROM relations r WHERE r.deleted_at IS NULL AND (r.issue_id = ? OR r.other_id = ?) ORDER BY r.rowid`
	if d.Relations, err = queryRows(ctx, tx, "relations", relations, id, id); err != nil {
		return IssueDetail{}, err
	}
	for _, r := range d.Relations {
		// A key is only known while the issue it names is alive.
		for _, field := range []string{"issue_key", "other_key"} {
			if r[field] == nil {
				delete(r, field)
			}
		}
	}
	return d, nil
}

// Reference kinds for LookupID.
const (
	RefProject = "project"
	RefActor   = "actor"
	RefIssue   = "issue"
)

// LookupID resolves what a client typed for a project (key or ID), an actor
// (name or ID) or an issue (key) to an ID. It returns "" when nothing live matches.
func (s *Store) LookupID(ctx context.Context, kind, value string) (string, error) {
	var query string
	var args []any
	switch kind {
	case RefProject:
		query, args = "SELECT id FROM projects WHERE deleted_at IS NULL AND (key = ? OR id = ?) LIMIT 1", []any{value, value}
	case RefActor:
		query, args = "SELECT id FROM actors WHERE deleted_at IS NULL AND (name = ? OR id = ?) LIMIT 1", []any{value, value}
	case RefIssue:
		project, number, ok := SplitIssueKey(value)
		if !ok {
			return "", nil
		}
		query = `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id AND p.deleted_at IS NULL
			WHERE p.key = ? AND i.number = ? AND i.deleted_at IS NULL`
		args = []any{project, number}
	default:
		return "", fmt.Errorf("unknown reference kind %q", kind)
	}
	var id string
	if err := s.conn.QueryRowContext(ctx, query, args...).Scan(&id); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("look up %s %q: %w", kind, value, err)
	}
	return id, nil
}

// LatestRunID is the newest attempt of an issue, or "" when it has none.
func (s *Store) LatestRunID(ctx context.Context, issue string) (string, error) {
	var id string
	err := s.conn.QueryRowContext(ctx, `SELECT id FROM runs WHERE issue_id = ? AND deleted_at IS NULL
		ORDER BY attempt DESC, created_at DESC LIMIT 1`, issue).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read latest run: %w", err)
	}
	return id, nil
}
