// Package access decides what an account may see and change (SPEC §7.6,
// §13.3). "Account" is the person behind a request: the person itself, or
// the owner of the bot, run or runner token that made it.
//
// What an account sees is decided by project_members only, so projects with
// several members (0.3.0) need no new rules. Everything outside the scope is
// treated as missing: callers answer "not found", never "forbidden".
package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Querier is the read side of *sql.DB and *sql.Tx.
type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// SQL fragments. Each takes the account as its one argument, so they can be
// used as `x.project_id IN (` + MemberProjects + `)`.
const (
	// MemberProjects lists the projects the account is a member of.
	MemberProjects = `SELECT project_id FROM project_members WHERE actor_id = ? AND deleted_at IS NULL`
	// MemberIssues lists the issues in those projects.
	MemberIssues = `SELECT id FROM issues WHERE project_id IN (` + MemberProjects + `)`
	// OwnActors lists the account's person and its bots; it takes the account twice.
	OwnActors = `SELECT id FROM actors WHERE id = ? OR owner_id = ?`
	// OwnBots lists the account's bots.
	OwnBots = `SELECT id FROM actors WHERE kind = 'bot' AND owner_id = ?`
	// OwnRunners lists the account's runners.
	OwnRunners = `SELECT id FROM runners WHERE owner_id = ?`
	// AccountOf is the account behind actor a: a person is its own, a bot its owner's.
	AccountOf = `CASE a.kind WHEN 'human' THEN a.id ELSE a.owner_id END`
)

// SQL fragments for what an account syncs (SPEC §7.6). They name the account
// ?1, so one statement can repeat them; do not mix them with plain `?`.
const (
	// LiveProjects lists the live projects the account is a member of. A
	// deleted project leaves the account's devices with everything in it.
	LiveProjects = `SELECT m.project_id FROM project_members m JOIN projects p ON p.id = m.project_id
		WHERE m.actor_id = ?1 AND m.deleted_at IS NULL AND p.deleted_at IS NULL`
	// LiveIssues lists the issues of those projects.
	LiveIssues = `SELECT id FROM issues WHERE project_id IN (` + LiveProjects + `)`
	// SeenAccounts lists the accounts whose people and bots the account sees:
	// itself, and the members and former members of its live projects.
	SeenAccounts = `SELECT ?1 UNION SELECT o.actor_id FROM project_members o WHERE o.project_id IN (` + LiveProjects + `)`
)

// Role is an account's place in a project.
type Role string

const (
	None   Role = ""
	Owner  Role = "owner"
	Member Role = "member"
)

// Sees reports whether the role lets its account see the project and work
// on its issues, comments and labels.
func (r Role) Sees() bool { return r == Owner || r == Member }

// Owns reports whether the role may change the project itself.
func (r Role) Owns() bool { return r == Owner }

// ProjectRole is the account's role in a live project, or None.
func ProjectRole(ctx context.Context, q Querier, account, project string) (Role, error) {
	var role string
	err := q.QueryRowContext(ctx, `SELECT m.role FROM project_members m JOIN projects p ON p.id = m.project_id
		WHERE m.project_id = ? AND m.actor_id = ? AND m.deleted_at IS NULL AND p.deleted_at IS NULL`, project, account).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return None, nil
	}
	if err != nil {
		return None, fmt.Errorf("read project role: %w", err)
	}
	return Role(role), nil
}

// IssueRole is the account's role in the project of a live issue, with that
// project. A missing issue has no role.
func IssueRole(ctx context.Context, q Querier, account, issue string) (project string, role Role, err error) {
	err = q.QueryRowContext(ctx, `SELECT project_id FROM issues WHERE id = ? AND deleted_at IS NULL`, issue).Scan(&project)
	if errors.Is(err, sql.ErrNoRows) {
		return "", None, nil
	}
	if err != nil {
		return "", None, fmt.Errorf("read issue project: %w", err)
	}
	role, err = ProjectRole(ctx, q, account, project)
	return project, role, err
}

// Account is the account behind an actor: a person is its own account and a
// bot belongs to its owner. A missing actor has none.
func Account(ctx context.Context, q Querier, actor string) (string, error) {
	var account sql.NullString
	err := q.QueryRowContext(ctx, `SELECT `+AccountOf+` FROM actors a WHERE a.id = ?`, actor).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read actor account: %w", err)
	}
	return account.String, nil
}

// IsPerson reports whether the actor is the account's own person, as
// opposed to one of its bots or a run token.
func IsPerson(actor, account string) bool { return actor != "" && actor == account }

// RunOwner is the account whose bot made a run, or "" when the run is missing.
func RunOwner(ctx context.Context, q Querier, run string) (string, error) {
	var owner sql.NullString
	err := q.QueryRowContext(ctx, `SELECT a.owner_id FROM runs r JOIN actors a ON a.id = r.bot_id
		WHERE r.id = ? AND r.deleted_at IS NULL`, run).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read run owner: %w", err)
	}
	return owner.String, nil
}

// OwnsRunner reports whether a live runner belongs to the account.
func OwnsRunner(ctx context.Context, q Querier, account, runner string) (bool, error) {
	var mine bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runners WHERE id = ? AND owner_id = ? AND deleted_at IS NULL)`,
		runner, account).Scan(&mine)
	if err != nil {
		return false, fmt.Errorf("read runner owner: %w", err)
	}
	return mine, nil
}

// SeesActor reports whether an actor is in the account's view (SPEC §7.6):
// the account itself and its bots, the people who are or were members of
// its projects, and their bots.
func SeesActor(ctx context.Context, q Querier, account, actor string) (bool, error) {
	var seen bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM actors a WHERE a.id = ?1 AND (`+AccountOf+` = ?2
		OR `+AccountOf+` IN (SELECT o.actor_id FROM project_members o WHERE o.project_id IN (
			SELECT project_id FROM project_members WHERE actor_id = ?2 AND deleted_at IS NULL))))`, actor, account).Scan(&seen)
	if err != nil {
		return false, fmt.Errorf("check actor in view: %w", err)
	}
	return seen, nil
}

// Assignable reports whether an actor may be the assignee or reviewer of an
// issue in the project for the account: a member of the project, or one of
// the account's own bots (SPEC §6.2, §13.3).
func Assignable(ctx context.Context, q Querier, account, project, actor string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM actors a WHERE a.id = ?1 AND a.deleted_at IS NULL AND (
		(a.kind = 'human' AND EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = ?2 AND m.actor_id = a.id AND m.deleted_at IS NULL))
		OR (a.kind = 'bot' AND a.owner_id = ?3)))`, actor, project, account).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check assignee: %w", err)
	}
	return ok, nil
}

// Reviewable reports whether an actor may review an issue in the project: a
// member of the project, or a bot of a member (SPEC §6.2).
func Reviewable(ctx context.Context, q Querier, project, actor string) (bool, error) {
	var ok bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM actors a WHERE a.id = ?1 AND a.deleted_at IS NULL
		AND EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = ?2 AND m.actor_id = `+AccountOf+` AND m.deleted_at IS NULL))`,
		actor, project).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check reviewer: %w", err)
	}
	return ok, nil
}
