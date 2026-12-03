package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"my-ticket/server/internal/access"
)

// seenIssues lists the issues of the account's projects; the account is ?2.
const seenIssues = `SELECT id FROM issues WHERE project_id IN (SELECT project_id FROM project_members WHERE actor_id = ?2 AND deleted_at IS NULL)`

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

// ListIssues reads the live issues of the account's projects that match the
// filter, oldest first.
func (s *Store) ListIssues(ctx context.Context, account string, f IssueFilter) ([]Row, error) {
	query := issueSelect + " WHERE i.deleted_at IS NULL AND " + inScope
	args := []any{account}
	if f.Project != "" {
		query += " AND p.key = ?"
		args = append(args, strings.ToUpper(f.Project))
	}
	if f.Status != "" {
		query += " AND i.status = ?"
		args = append(args, f.Status)
	}
	if f.Assignee != "" {
		// A person also stands for their bots; a bot for itself (SPEC §8.7).
		query += " AND i.assignee_id IN (SELECT x.id FROM actors x, (" + actorLookup + ") l WHERE x.id = l.id OR x.owner_id = l.id)"
		args = append(args, lookupArgs(f.Assignee, account)...)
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

// inScope keeps issue i to the projects of the account given as its argument (SPEC §7.6).
const inScope = "i.project_id IN (" + access.MemberProjects + ")"

// actorLookup finds an actor the account sees by ID, a person's login or a
// bot's name; the account's own person and bots come first, so a bot name
// means the account's bot (SPEC §6.2, §8.7). Its arguments come from lookupArgs.
const actorLookup = `SELECT a.id FROM actors a WHERE a.deleted_at IS NULL AND (a.id = ? OR a.login = ? OR (a.kind = 'bot' AND a.name = ?))
	AND (` + access.AccountOf + ` = ? OR ` + access.AccountOf + ` IN (SELECT o.actor_id FROM project_members o
		WHERE o.project_id IN (` + access.MemberProjects + `)))
	ORDER BY ` + access.AccountOf + ` = ? DESC, a.id = ? DESC, a.kind = 'bot' DESC, a.id LIMIT 1`

func lookupArgs(value, account string) []any {
	return []any{value, value, value, account, account, account, value}
}

// IssueByKey reads one live issue of the account's projects by its public key.
func (s *Store) IssueByKey(ctx context.Context, account, key string) (Row, error) {
	project, number, ok := SplitIssueKey(key)
	if !ok {
		return nil, ErrIssueNotFound
	}
	return s.oneIssue(ctx, s.conn, " WHERE p.key = ? AND i.number = ? AND i.deleted_at IS NULL AND "+inScope, project, number, account)
}

// IssueByID reads one live issue of the account's projects by ID.
func (s *Store) IssueByID(ctx context.Context, account, id string) (Row, error) {
	return s.oneIssue(ctx, s.conn, " WHERE i.id = ? AND i.deleted_at IS NULL AND "+inScope, id, account)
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

// IssueDetailByKey reads an issue of the account's projects and its comments,
// sub-issues and relations from one snapshot. Relations to issues the account
// cannot see are left out.
func (s *Store) IssueDetailByKey(ctx context.Context, account, key string) (IssueDetail, error) {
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
	if d.Issue, err = s.oneIssue(ctx, tx, " WHERE p.key = ? AND i.number = ? AND i.deleted_at IS NULL AND "+inScope, project, number, account); err != nil {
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
		FROM relations r WHERE r.deleted_at IS NULL AND (r.issue_id = ?1 OR r.other_id = ?1)
		AND r.issue_id IN (` + seenIssues + `) AND r.other_id IN (` + seenIssues + `) ORDER BY r.rowid`
	if d.Relations, err = queryRows(ctx, tx, "relations", relations, id, account); err != nil {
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
// (login, name or ID) or an issue (key) to an ID, within what the account
// sees (SPEC §7.6). It returns "" when nothing live matches.
func (s *Store) LookupID(ctx context.Context, account, kind, value string) (string, error) {
	var query string
	var args []any
	switch kind {
	case RefProject:
		query = "SELECT id FROM projects WHERE deleted_at IS NULL AND (key = ? OR id = ?) AND id IN (" + access.MemberProjects + ") LIMIT 1"
		args = []any{value, value, account}
	case RefActor:
		query, args = actorLookup, lookupArgs(value, account)
	case RefIssue:
		project, number, ok := SplitIssueKey(value)
		if !ok {
			return "", nil
		}
		query = `SELECT i.id FROM issues i JOIN projects p ON p.id = i.project_id AND p.deleted_at IS NULL
			WHERE p.key = ? AND i.number = ? AND i.deleted_at IS NULL AND ` + inScope
		args = []any{project, number, account}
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
