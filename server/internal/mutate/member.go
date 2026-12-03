package mutate

import (
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"my-ticket/server/internal/access"
	mtsync "my-ticket/server/internal/sync"
)

// Project members (SPEC §7.3, §13.3, 0.3.0): the owner adds people by their
// exact login, removes them and hands the project over; a member leaves.

const (
	lookupWindow   = time.Minute
	lookupFailures = 5
)

// lookups counts an account's member additions that named no account, so
// logins cannot be guessed through them faster than through the login form
// (SPEC §13.4).
type lookups struct {
	mu     sync.Mutex
	misses map[string][]time.Time
}

func newLookups() *lookups { return &lookups{misses: map[string][]time.Time{}} }

func (l *lookups) allowed(account string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.misses[account][:0]
	for _, at := range l.misses[account] {
		if now.Sub(at) < lookupWindow {
			kept = append(kept, at)
		}
	}
	if len(kept) == 0 {
		delete(l.misses, account)
	} else {
		l.misses[account] = kept
	}
	return len(kept) < lookupFailures
}

func (l *lookups) miss(account string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.misses[account] = append(l.misses[account], now)
}

func (m *mutation) member(action string, args object) error {
	switch action {
	case "add":
		return m.addMemberByLogin(args)
	case "remove":
		values, err := args.fields(map[string]field{"project_id": idField, "actor_id": idField})
		if err != nil {
			return err
		}
		if err := requireFields(values, "project_id", "actor_id"); err != nil {
			return err
		}
		project, account := values["project_id"].(string), values["actor_id"].(string)
		if err := m.ownProject(project, "remove members"); err != nil {
			return err
		}
		role, err := access.ProjectRole(m.ctx, m.tx, account, project)
		if err != nil {
			return err
		}
		switch role {
		case access.None:
			return rejected("row not found in project_members")
		case access.Owner:
			return rejected("the owner cannot leave")
		}
		return m.dropMember(project, account)
	}
	return rejected("unknown member mutation")
}

func (m *mutation) addMemberByLogin(args object) error {
	values, err := args.fields(map[string]field{"id": idField, "project_id": idField, "login": nonempty})
	if err != nil {
		return err
	}
	if err := requireFields(values, "id", "project_id", "login"); err != nil {
		return err
	}
	project := values["project_id"].(string)
	if err := m.ownProject(project, "add members"); err != nil {
		return err
	}
	// Each member works in their own clone, so only GitHub brings the work
	// together (SPEC §8.8). This comes before the login is looked up, so it
	// says nothing about the login.
	var via sql.NullString
	if err := m.tx.QueryRowContext(m.ctx, `SELECT merge_via FROM projects WHERE id = ?`, project).Scan(&via); err != nil {
		return fmt.Errorf("read project merge path: %w", err)
	}
	if via.String != "github" {
		return rejected("projects with members merge through GitHub")
	}
	now := time.Now()
	if m.lookups != nil && !m.lookups.allowed(m.account, now) {
		return rejected("too many member lookups")
	}
	// The exact login of a person whose account works; anything else,
	// disabled accounts included, reads the same (SPEC §13.4).
	var account string
	err = m.tx.QueryRowContext(m.ctx, `SELECT a.id FROM actors a JOIN accounts acc ON acc.actor_id = a.id
		WHERE a.login = ? AND a.kind = 'human' AND a.deleted_at IS NULL AND acc.disabled_at IS NULL`, values["login"]).Scan(&account)
	if errors.Is(err, sql.ErrNoRows) {
		if m.lookups != nil {
			m.lookups.miss(m.account, now)
		}
		return rejected("account not found")
	}
	if err != nil {
		return fmt.Errorf("find account by login: %w", err)
	}
	role, err := access.ProjectRole(m.ctx, m.tx, account, project)
	if err != nil {
		return err
	}
	if role.Sees() {
		return rejected("already a member")
	}
	if err := m.addMemberRow(values["id"].(string), project, account, "member"); err != nil {
		return err
	}
	// The newcomer gets the project; the others get the newcomer's name and bots (SPEC §7.7).
	return mtsync.ResyncMembers(m.ctx, m.tx, project)
}

// leave takes the requesting account out of a project. The owner hands the
// project over first.
func (m *mutation) leave(args object) error {
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return rejected("unexpected leave arguments")
	}
	role, err := m.seeProject(id)
	if err != nil {
		return err
	}
	if role.Owns() {
		return rejected("the owner cannot leave")
	}
	return m.dropMember(id, m.account)
}

// transfer makes a member the owner; the owner stays on as a member.
func (m *mutation) transfer(args object) error {
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	values, err := args.fields(map[string]field{"actor_id": idField})
	if err != nil {
		return err
	}
	if err := requireFields(values, "actor_id"); err != nil {
		return err
	}
	if err := m.ownProject(id, "hand the project over"); err != nil {
		return err
	}
	next := values["actor_id"].(string)
	role, err := access.ProjectRole(m.ctx, m.tx, next, id)
	if err != nil {
		return err
	}
	if role != access.Member {
		return rejected("row not found in project_members")
	}
	// The runner runs the project's commands for the owner's bots until each
	// member has their own run settings (MY-90). The new owner never chose
	// the old owner's commands, so they do not come along.
	if err := m.update("projects", id, map[string]any{
		"owner_id": next, "finish": "review", "test_cmd": nil, "deploy_cmd": nil, "push_after_merge": false,
	}); err != nil {
		return err
	}
	if err := m.record("projects", id, "put"); err != nil {
		return err
	}
	if err := m.setRole(id, m.account, "member"); err != nil {
		return err
	}
	return m.setRole(id, next, "owner")
}

func (m *mutation) setRole(project, account, role string) error {
	var id string
	err := m.tx.QueryRowContext(m.ctx, `UPDATE project_members SET role = ? WHERE project_id = ? AND actor_id = ? AND deleted_at IS NULL
		RETURNING id`, role, project, account).Scan(&id)
	if err != nil {
		return fmt.Errorf("set member role: %w", err)
	}
	return m.record("project_members", id, "put")
}

// dropMember takes an account out of a project (SPEC §13.3): its bots stop,
// what it or its bots were assigned has no assignee, what they reviewed goes
// to the owner, and its own rows for the project go. What it wrote stays
// under its name. Every row that belongs to a member and its project is
// dropped here.
func (m *mutation) dropMember(project, account string) error {
	const theirs = `SELECT id FROM actors WHERE id = ?2 OR owner_id = ?2`
	runs, err := m.ids(`SELECT r.id FROM runs r JOIN issues i ON i.id = r.issue_id
		WHERE i.project_id = ?1 AND r.bot_id IN (`+theirs+`) AND r.`+openRun+` ORDER BY r.id`, project, account)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if err := m.cancelNews(run); err != nil {
			return err
		}
		if err := m.changeRunState(run, "canceled"); err != nil {
			return err
		}
	}
	assigned, err := m.ids(`SELECT id FROM issues WHERE project_id = ?1 AND deleted_at IS NULL AND assignee_id IN (`+theirs+`)
		ORDER BY id`, project, account)
	if err != nil {
		return err
	}
	for _, issue := range assigned {
		if err := m.patchIssue(issue, map[string]any{"assignee_id": nil}); err != nil {
			return err
		}
	}
	// A bot's issue is reviewed by the bot's owner; anything else by the project's owner.
	reviewed, err := m.tx.QueryContext(m.ctx, `SELECT i.id, COALESCE(CASE WHEN a.kind = 'bot' THEN a.owner_id END, p.owner_id)
		FROM issues i JOIN projects p ON p.id = i.project_id LEFT JOIN actors a ON a.id = i.assignee_id
		WHERE i.project_id = ?1 AND i.deleted_at IS NULL AND i.reviewer_id IN (`+theirs+`) ORDER BY i.id`, project, account)
	if err != nil {
		return fmt.Errorf("read issues the member reviews: %w", err)
	}
	moves := map[string]string{}
	for reviewed.Next() {
		var issue, reviewer string
		if err := reviewed.Scan(&issue, &reviewer); err != nil {
			reviewed.Close()
			return fmt.Errorf("scan reviewed issue: %w", err)
		}
		moves[issue] = reviewer
	}
	reviewed.Close()
	if err := reviewed.Err(); err != nil {
		return fmt.Errorf("iterate reviewed issues: %w", err)
	}
	for _, issue := range sortedKeys(moves) {
		if err := m.patchIssue(issue, map[string]any{"reviewer_id": moves[issue]}); err != nil {
			return err
		}
		// What waits on a review moves with it.
		if _, err := m.tx.ExecContext(m.ctx, `UPDATE notices SET account_id = ? WHERE issue_id = ? AND account_id = ?
			AND resolved_at IS NULL AND deleted_at IS NULL`, moves[issue], issue, account); err != nil {
			return fmt.Errorf("move notices to the new reviewer: %w", err)
		}
		moved, err := m.ids(`SELECT id FROM notices WHERE issue_id = ? AND account_id = ? AND resolved_at IS NULL AND deleted_at IS NULL
			ORDER BY id`, issue, moves[issue])
		if err != nil {
			return err
		}
		for _, notice := range moved {
			if err := m.record("notices", notice, "put"); err != nil {
				return err
			}
		}
	}
	// Nothing in the project is left for the account to handle.
	if err := m.resolveNotices(`account_id = ? AND issue_id IN (SELECT id FROM issues WHERE project_id = ?)`, account, project); err != nil {
		return err
	}
	repos, err := m.ids(`SELECT id FROM project_repos WHERE project_id = ? AND deleted_at IS NULL
		AND runner_id IN (SELECT id FROM runners WHERE owner_id = ?) ORDER BY id`, project, account)
	if err != nil {
		return err
	}
	for _, repo := range repos {
		if err := m.delete("project_repos", repo, nil); err != nil {
			return err
		}
	}
	// MY-90: the member's run_settings row for the project goes here too.
	var member string
	if err := m.tx.QueryRowContext(m.ctx, `SELECT id FROM project_members WHERE project_id = ? AND actor_id = ? AND deleted_at IS NULL`,
		project, account).Scan(&member); err != nil {
		return fmt.Errorf("read member row: %w", err)
	}
	if err := m.delete("project_members", member, nil); err != nil {
		return err
	}
	if err := m.promote(); err != nil {
		return err
	}
	// The account's devices start over without the project (SPEC §7.7).
	return mtsync.Resync(m.ctx, m.tx, account)
}
