package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"my-ticket/server/internal/access"
)

// This file is where the scope rules live (SPEC §7.1, §7.6). A table added
// to tables() needs a rule here, or TestEverySyncedTableHasAScope fails.

// scope is where one change belongs: a project, or an account.
type scope struct{ project, account string }

// rule says who receives the rows of one synchronized table.
type rule struct {
	// of finds the scopes of a row as written. A relation between issues of
	// two projects has one per project; every other row has one.
	of func(ctx context.Context, q access.Querier, row Row) ([]scope, error)
	// sees is the bootstrap condition on the table's rows, with the account
	// as ?1.
	sees string
	// shared marks account-scoped rows that the accounts it sees receive
	// too (access.SeenAccounts), not the account alone.
	shared bool
}

func rules() map[string]rule {
	// The unary + keeps SQLite from reading the rows one issue or project at
	// a time through an index: for an account that sees most rows, one scan
	// checked against the small list is faster, and the list is built once.
	project := func(column string) rule {
		return rule{of: byProject(column), sees: "+" + column + " IN (" + access.LiveProjects + ")"}
	}
	issue := rule{of: byIssue("issue_id"), sees: "+issue_id IN (" + access.LiveIssues + ")"}
	account := func(column string) rule {
		return rule{of: byAccount(column), sees: column + " = ?1"}
	}
	return map[string]rule{
		// People and bots are named wherever they wrote, so members see each
		// other's; a bot's settings are in bots, which only its owner gets.
		"actors": {of: actorScope, shared: true,
			sees: "(CASE kind WHEN 'human' THEN id ELSE owner_id END) IN (" + access.SeenAccounts + ")"},
		"bots":            {of: lookedUp("bot owner", `SELECT owner_id FROM actors WHERE id = ?`, "actor_id"), sees: "actor_id IN (SELECT id FROM actors WHERE kind = 'bot' AND owner_id = ?1)"},
		"projects":        project("id"),
		"project_members": project("project_id"),
		"run_settings":    account("account_id"),
		"project_repos":   {of: lookedUp("runner owner", `SELECT owner_id FROM runners WHERE id = ?`, "runner_id"), sees: "runner_id IN (SELECT id FROM runners WHERE owner_id = ?1)"},
		"issues":          project("project_id"),
		"labels":          project("project_id"),
		"issue_labels":    issue,
		"relations": {of: relationScope,
			sees: "(issue_id IN (" + access.LiveIssues + ") OR other_id IN (" + access.LiveIssues + "))"},
		"comments":    issue,
		"attachments": issue,
		"activities":  issue,
		"runs":        issue,
		"notices":     account("account_id"),
		"runners":     account("owner_id"),
		"settings":    account("account_id"),
	}
}

func text(row Row, column string) string {
	s, _ := row[column].(string)
	return s
}

func byProject(column string) func(context.Context, access.Querier, Row) ([]scope, error) {
	return func(_ context.Context, _ access.Querier, row Row) ([]scope, error) {
		return []scope{{project: text(row, column)}}, nil
	}
}

func byAccount(column string) func(context.Context, access.Querier, Row) ([]scope, error) {
	return func(_ context.Context, _ access.Querier, row Row) ([]scope, error) {
		return []scope{{account: text(row, column)}}, nil
	}
}

func actorScope(_ context.Context, _ access.Querier, row Row) ([]scope, error) {
	if text(row, "kind") == "human" {
		return []scope{{account: text(row, "id")}}, nil
	}
	return []scope{{account: text(row, "owner_id")}}, nil
}

// lookedUp scopes a row by the account a query finds for one of its columns.
func lookedUp(what, query, column string) func(context.Context, access.Querier, Row) ([]scope, error) {
	return func(ctx context.Context, q access.Querier, row Row) ([]scope, error) {
		var account sql.NullString
		if err := q.QueryRowContext(ctx, query, text(row, column)).Scan(&account); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("read %s: %w", what, err)
		}
		return []scope{{account: account.String}}, nil
	}
}

func issueProject(ctx context.Context, q access.Querier, issue string) (string, error) {
	var project string
	if err := q.QueryRowContext(ctx, `SELECT project_id FROM issues WHERE id = ?`, issue).Scan(&project); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read issue project: %w", err)
	}
	return project, nil
}

func byIssue(column string) func(context.Context, access.Querier, Row) ([]scope, error) {
	return func(ctx context.Context, q access.Querier, row Row) ([]scope, error) {
		project, err := issueProject(ctx, q, text(row, column))
		return []scope{{project: project}}, err
	}
}

// relationScope gives a relation to the project of each of its issues.
func relationScope(ctx context.Context, q access.Querier, row Row) ([]scope, error) {
	var scopes []scope
	for _, column := range []string{"issue_id", "other_id"} {
		project, err := issueProject(ctx, q, text(row, column))
		if err != nil {
			return nil, err
		}
		if s := (scope{project: project}); !slices.Contains(scopes, s) {
			scopes = append(scopes, s)
		}
	}
	return scopes, nil
}

// scopesOf finds where a written row belongs. A row with no scope would
// reach nobody, its owner included, so that is an error.
func scopesOf(ctx context.Context, q access.Querier, entity string, row Row) ([]scope, error) {
	r, ok := rules()[entity]
	if !ok {
		return nil, fmt.Errorf("no sync scope for %q", entity)
	}
	scopes, err := r.of(ctx, q, row)
	if err != nil {
		return nil, err
	}
	for _, s := range scopes {
		if s.project == "" && s.account == "" {
			return nil, fmt.Errorf("%s %v has no sync scope", entity, row["id"])
		}
	}
	return scopes, nil
}

// visibleChange is the condition on change c for the account ?1: its
// project is one of the account's live projects, or its account is the
// account (or one it sees, for shared tables). The unary + keeps the read a
// scan in seq order, which stops at the page limit (see migration 00022).
func visibleChange() string {
	var shared []string
	for _, table := range tables() {
		if rules()[table].shared {
			shared = append(shared, "'"+table+"'")
		}
	}
	return `(+c.project_id IN (` + access.LiveProjects + `) OR +c.account_id = ?1 OR (c.entity IN (` + strings.Join(shared, ", ") +
		`) AND +c.account_id IN (` + access.SeenAccounts + `)))`
}

// runShown reports whether every member sees a column of a run. The rest
// stay with the owner of its bot: they name that person's machine (SPEC §7.6).
func runShown(column string) bool {
	switch column {
	case "id", "issue_id", "bot_id", "attempt", "state", "summary", "pr_number", "pr_url", "pr_state", "checks",
		"created_at", "started_at", "ended_at", "deleted_at":
		return true
	}
	return false
}

// reducer narrows rows for one account as they are sent.
type reducer struct {
	ownBots map[string]bool
}

func newReducer(ctx context.Context, q Querier, account string) (reducer, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM actors WHERE kind = 'bot' AND owner_id = ?`, account)
	if err != nil {
		return reducer{}, fmt.Errorf("read own bots: %w", err)
	}
	defer rows.Close()
	r := reducer{ownBots: map[string]bool{}}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return reducer{}, fmt.Errorf("scan own bot: %w", err)
		}
		r.ownBots[id] = true
	}
	if err := rows.Err(); err != nil {
		return reducer{}, fmt.Errorf("read own bots: %w", err)
	}
	return r, nil
}

// reduce reports whether a row needs narrowing and narrows it in place.
func (r reducer) reduce(entity string, row Row) bool {
	if entity != "runs" || r.ownBots[text(row, "bot_id")] {
		return false
	}
	for column := range row {
		if !runShown(column) {
			row[column] = nil
		}
	}
	return true
}
