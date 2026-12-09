package mutate

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/google/uuid"

	"my-ticket/server/internal/access"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/github"
	mtsync "my-ticket/server/internal/sync"
)

func editable(kind string) map[string]field {
	switch kind {
	case "project":
		return map[string]field{
			"name": nonempty, "key": nonempty, "color": nonempty, "default_branch": nonempty,
			"github_repo": optionalText, "merge_via": nonempty, "merge_method": nonempty, "instructions": text,
		}
	case "issue":
		return map[string]field{
			"project_id": idField, "title": nonempty, "description": text, "status": nonempty,
			"priority": integer, "assignee_id": optionalID, "assign_model": optionalText,
			"assign_effort": optionalText, "reviewer_id": idField, "parent_id": optionalID,
		}
	case "label":
		return map[string]field{"name": nonempty, "color": nonempty}
	case "comment":
		return map[string]field{"body": nonempty}
	}
	return nil
}

func (m *mutation) entity(kind, action string, args object) error {
	if kind == "label" && (action == "attach" || action == "detach") {
		return m.issueLabel(action, args)
	}
	if kind == "project" && (action == "repo.set" || action == "repo.remove" || action == "repo.trust") {
		return m.projectRepo(action, args)
	}
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	table := kind + "s"
	switch action {
	case "create":
		return m.create(kind, table, id, args)
	case "update":
		var patch object
		if len(args) != 1 || json.Unmarshal(args["patch"], &patch) != nil || len(patch) == 0 {
			return rejected("patch must be a nonempty object")
		}
		if err := m.mayChange(kind, id, "change"); err != nil {
			return err
		}
		return m.patch(kind, table, id, patch)
	case "delete":
		if err := m.mayChange(kind, id, "delete"); err != nil {
			return err
		}
		if kind == "issue" {
			return m.deleteIssue(id, args)
		}
		if err := m.delete(table, id, args); err != nil {
			return err
		}
		if kind == "project" {
			// Resolve open notices on this project's issues before marking resync so
			// the change log records them and /api/me matches the inbox view.
			if err := m.resolveNotices(`project_id = ? OR issue_id IN (SELECT id FROM issues WHERE project_id = ?)`, id, id); err != nil {
				return err
			}
			// The members' devices drop everything in it (SPEC §7.7).
			return mtsync.ResyncMembers(m.ctx, m.tx, id)
		}
		if kind == "comment" {
			issueID, err := m.commentIssue(id)
			if err != nil {
				return err
			}
			return m.dropAttachments(issueID, id)
		}
		return nil
	case "archive", "unarchive":
		if kind == "project" && len(args) == 0 {
			if err := m.ownProject(id, action+" the project"); err != nil {
				return err
			}
			var archivedAt any
			if action == "archive" {
				archivedAt = m.now
			}
			if err := m.update(table, id, map[string]any{"archived_at": archivedAt}); err != nil {
				return err
			}
			return m.record(table, id, "put")
		}
	}
	return rejected("unknown mutation or unexpected arguments")
}

// mayChange refuses an update or delete of a row the account may not
// change (SPEC §13.3): issues in projects it sees (deleting one takes the
// owner or its maker), comments it or its bots wrote, labels of projects it
// sees, and projects it owns.
func (m *mutation) mayChange(kind, id, verb string) error {
	switch kind {
	case "issue":
		_, role, err := m.seeIssue(id)
		if err != nil || verb != "delete" || role.Owns() {
			return err
		}
		var maker string
		if err := m.tx.QueryRowContext(m.ctx, `SELECT `+access.AccountOf+` FROM issues i JOIN actors a ON a.id = i.created_by
			WHERE i.id = ?`, id).Scan(&maker); err != nil {
			return fmt.Errorf("read issue maker: %w", err)
		}
		if maker != m.account {
			return rejected("only the project owner can delete this issue")
		}
	case "comment":
		if _, err := m.seeRow("comments", id); err != nil {
			return err
		}
		var author string
		if err := m.tx.QueryRowContext(m.ctx, `SELECT `+access.AccountOf+` FROM comments c JOIN actors a ON a.id = c.author_id
			WHERE c.id = ?`, id).Scan(&author); err != nil {
			return fmt.Errorf("read comment author: %w", err)
		}
		if author != m.account {
			return rejected("only the author can " + verb + " a comment")
		}
	case "label":
		_, err := m.seeLabel(id)
		return err
	case "project":
		return m.ownProject(id, verb+" the project")
	}
	return nil
}

// Deleting a parent deletes its sub-issues with it.
func (m *mutation) deleteIssue(id string, args object) error {
	children, err := m.ids(`SELECT id FROM issues WHERE parent_id = ? AND deleted_at IS NULL ORDER BY id`, id)
	if err != nil {
		return err
	}
	// Deleting the last open sub-issue wakes its reviewer bot like closing it does.
	var open bool
	if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM issues c WHERE c.id = ? AND c.parent_id IS NOT NULL AND `+openChild+`)`, id).Scan(&open); err != nil {
		return fmt.Errorf("check open sub-issue: %w", err)
	}
	for _, issue := range append([]string{id}, children...) {
		if err := m.delete("issues", issue, args); err != nil {
			return err
		}
		if err := m.dropAttachments(issue, ""); err != nil {
			return err
		}
		if err := m.cancelRuns("issue_id", issue); err != nil {
			return err
		}
		if err := m.queueWorktreeCleanup(issue); err != nil {
			return err
		}
		if err := m.resolveNotices(`issue_id = ?`, issue); err != nil {
			return err
		}
		if err := m.scheduleDependents(issue); err != nil {
			return err
		}
	}
	if open {
		return m.childClosed(id)
	}
	return nil
}

// blocked_by relations are written before the run check so a blocked issue never gets a run first.
func takeBlockers(args object) ([]string, error) {
	raw, ok := args["blocked_by"]
	if !ok {
		return nil, nil
	}
	delete(args, "blocked_by")
	var ids []string
	if json.Unmarshal(raw, &ids) != nil {
		return nil, rejected("invalid blocked_by")
	}
	for _, id := range ids {
		if !isID(id) {
			return nil, rejected("invalid blocked_by")
		}
	}
	return ids, nil
}

func (m *mutation) create(kind, table, id string, args object) error {
	var blockers []string
	if kind == "issue" {
		var err error
		if blockers, err = takeBlockers(args); err != nil {
			return err
		}
	}
	allowed := editable(kind)
	switch kind {
	case "comment":
		allowed["issue_id"] = idField
	case "label":
		// A label belongs to one project (SPEC §6.1, 0.2.0).
		allowed["project_id"] = idField
	}
	values, err := args.fields(allowed)
	if err != nil {
		return err
	}
	values["id"] = id
	switch kind {
	case "issue":
		if err := requireFields(values, "project_id", "title"); err != nil {
			return err
		}
		if err := m.issueScope(values, nil); err != nil {
			return err
		}
		if err := m.prepareIssue(id, values, nil); err != nil {
			return err
		}
		if err := m.runBy(values, nil); err != nil {
			return err
		}
	case "project":
		if err := requireFields(values, "name", "key", "color"); err != nil {
			return err
		}
		if err := m.checkGitHub(id, values, false); err != nil {
			return err
		}
		values["owner_id"] = m.account
	case "label":
		if err := requireFields(values, "project_id", "name", "color"); err != nil {
			return err
		}
		if _, err := m.seeProject(values["project_id"]); err != nil {
			return err
		}
	case "comment":
		if err := requireFields(values, "issue_id", "body"); err != nil {
			return err
		}
		if _, _, err := m.seeIssue(values["issue_id"]); err != nil {
			return err
		}
		values["author_id"] = m.actor
	}
	if err := m.insert(table, values); err != nil {
		return err
	}
	if err := m.record(table, id, "put"); err != nil {
		return err
	}
	if kind == "project" {
		if err := m.addMember(id, m.account, "owner"); err != nil {
			return err
		}
	}
	if kind == "comment" {
		issueID := values["issue_id"].(string)
		body := values["body"].(string)
		if err := m.claimAttachments(id, issueID, body); err != nil {
			return err
		}
		return m.notifyMentions(issueID, "", body)
	}
	if kind == "issue" {
		if err := m.notifyAssigned(id, values["assignee_id"]); err != nil {
			return err
		}
		for _, blocker := range blockers {
			relation, err := uuid.NewV7()
			if err != nil {
				return fmt.Errorf("generate relation id: %w", err)
			}
			if err := m.addRelation(relation.String(), blocker, id, "blocks"); err != nil {
				return err
			}
		}
		return m.schedule("i.id = ?", id)
	}
	return nil
}

func (m *mutation) patch(kind, table, id string, patch object) error {
	var blockers []string
	if kind == "issue" {
		var err error
		if blockers, err = takeBlockers(patch); err != nil {
			return err
		}
	}
	values, err := patch.fields(editable(kind))
	if err != nil {
		return err
	}
	if kind == "issue" {
		old, err := m.q.GetIssue(m.ctx, id)
		if err != nil {
			return fmt.Errorf("read issue: %w", err)
		}
		if err := m.issueScope(values, &old); err != nil {
			return err
		}
		if err := m.othersRun(&old, values); err != nil {
			return err
		}
		if err := m.reviewSwapStatus(&old, values); err != nil {
			return err
		}
		if err := m.runBy(values, &old); err != nil {
			return err
		}
		// Blockers go in first, as on create, and fall with the rest of the
		// patch when any of it is refused.
		for _, blocker := range blockers {
			relation, err := uuid.NewV7()
			if err != nil {
				return fmt.Errorf("generate relation id: %w", err)
			}
			if err := m.addRelation(relation.String(), blocker, id, "blocks"); err != nil {
				return err
			}
		}
		if len(values) == 0 {
			return m.schedule("i.id = ?", id)
		}
		return m.patchIssue(id, values)
	}
	var oldCommentBody, commentIssueID string
	if kind == "comment" {
		if err := m.tx.QueryRowContext(m.ctx, `SELECT issue_id, body FROM comments WHERE id = ?`, id).Scan(&commentIssueID, &oldCommentBody); err != nil {
			return fmt.Errorf("read comment before patch: %w", err)
		}
		values["edited_at"] = m.now
	}
	if kind == "project" {
		if err := m.checkGitHub(id, values, true); err != nil {
			return err
		}
	}
	if err := m.update(table, id, values); err != nil {
		return err
	}
	if err := m.record(table, id, "put"); err != nil {
		return err
	}
	if body, ok := values["body"].(string); ok && kind == "comment" {
		if err := m.claimAttachments(id, commentIssueID, body); err != nil {
			return err
		}
		return m.notifyMentions(commentIssueID, oldCommentBody, body)
	}
	return nil
}

// checkGitHub keeps a project's GitHub settings usable (SPEC §8.8): the
// repository has the owner/name shape, and merging on GitHub needs one.
// values holds the new fields; the stored row fills in the rest.
func (m *mutation) checkGitHub(id string, values map[string]any, stored bool) error {
	if repo, ok := values["github_repo"]; ok {
		name, _ := repo.(string)
		switch name = strings.TrimSpace(name); {
		case name == "":
			values["github_repo"] = nil
		case github.ValidRepo(name):
			values["github_repo"] = name
		default:
			return rejected("invalid github_repo")
		}
	}
	var via, repo sql.NullString
	if stored {
		if err := m.tx.QueryRowContext(m.ctx, `SELECT merge_via, github_repo FROM projects WHERE id = ? AND deleted_at IS NULL`, id).Scan(&via, &repo); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read project merge settings: %w", err)
		}
	}
	if v, ok := values["merge_via"].(string); ok {
		via = sql.NullString{String: v, Valid: true}
	}
	if v, ok := values["github_repo"]; ok {
		name, _ := v.(string)
		repo = sql.NullString{String: name, Valid: name != ""}
	}
	if via.String == "github" && repo.String == "" {
		return rejected("github_repo is required to merge on GitHub")
	}
	return nil
}

func (m *mutation) delete(table, id string, args object) error {
	if len(args) != 0 {
		return rejected("unexpected delete arguments")
	}
	if err := m.update(table, id, map[string]any{"deleted_at": m.now}); err != nil {
		return err
	}
	return m.record(table, id, "delete")
}

func (m *mutation) setting(args object) error {
	key, err := fieldValue("key", args["key"], nonempty)
	if err != nil {
		return err
	}
	value := args["value"]
	if len(args) != 2 || len(value) == 0 {
		return rejected("setting requires key and value")
	}
	if key == "max_running" {
		var n int
		if json.Unmarshal(value, &n) != nil || n < 1 {
			return rejected("max_running must be a positive integer")
		}
	}
	// Per-kind push switches (SPEC §11) are on/off.
	if strings.HasPrefix(key.(string), "push_") {
		var on bool
		if json.Unmarshal(value, &on) != nil {
			return rejected("push settings must be true or false")
		}
	}
	// Settings are the account's own (SPEC §6.1); a new one gets a new ID.
	newID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate setting ID: %w", err)
	}
	var id string
	err = m.tx.QueryRowContext(m.ctx, `INSERT INTO settings (id, account_id, key, value) VALUES (?, ?, ?, ?)
		ON CONFLICT(account_id, key) DO UPDATE SET value = excluded.value, deleted_at = NULL RETURNING id`,
		newID.String(), m.account, key, string(value)).Scan(&id)
	if err != nil {
		return fmt.Errorf("set setting: %w", err)
	}
	if err := m.record("settings", id, "put"); err != nil {
		return err
	}
	if key == "max_running" {
		return m.promote()
	}
	return nil
}

// setRunSettings saves the account's own run settings for a project it is in
// (SPEC §6.1, §7.3): what its runners do after its bots finish there.
func (m *mutation) setRunSettings(args object) error {
	var patch object
	if len(args) != 2 || json.Unmarshal(args["patch"], &patch) != nil || len(patch) == 0 {
		return rejected("patch must be a nonempty object")
	}
	project, err := args.takeID("project_id")
	if err != nil {
		return err
	}
	fields, err := patch.fields(map[string]field{"approve": boolean, "finish": nonempty, "test_cmd": optionalText, "deploy_cmd": optionalText, "push_after_merge": boolean})
	if err != nil {
		return err
	}
	if err := legacyFinish(fields); err != nil {
		return err
	}
	if _, err := m.seeProject(project); err != nil {
		return err
	}
	newID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate run settings ID: %w", err)
	}
	columns := sortedKeys(fields)
	insert := []any{newID.String(), project, m.account}
	sets := make([]string, 0, len(columns)+1)
	for _, column := range columns {
		insert = append(insert, fields[column])
		sets = append(sets, column+" = excluded."+column)
	}
	var id string
	err = m.tx.QueryRowContext(m.ctx, `INSERT INTO run_settings (id, project_id, account_id`+prefixed(", ", columns)+`)
		VALUES (?, ?, ?`+strings.Repeat(", ?", len(columns))+`)
		ON CONFLICT(project_id, account_id) DO UPDATE SET `+strings.Join(append(sets, "deleted_at = NULL"), ", ")+` RETURNING id`,
		insert...).Scan(&id)
	if err != nil {
		return fmt.Errorf("set run settings: %w", err)
	}
	return m.record("run_settings", id, "put")
}

// legacyFinish turns the finish mode a 0.3.0 device still sends (an old
// outbox, an old web) into the 0.4.0 fields by the rule the upgrade used
// (SPEC §6.4 0.4.0): review waits for approval, merge goes on without it,
// and neither deploys; deploy goes on and keeps its deploy command.
func legacyFinish(fields map[string]any) error {
	finish, ok := fields["finish"]
	if !ok {
		return nil
	}
	delete(fields, "finish")
	switch finish {
	case "review", "merge":
		fields["approve"] = finish == "review"
		fields["deploy_cmd"] = nil
	case "deploy":
		fields["approve"] = false
	default:
		return rejected("invalid finish")
	}
	return nil
}

func prefixed(prefix string, items []string) string {
	if len(items) == 0 {
		return ""
	}
	return prefix + strings.Join(items, prefix)
}

func (m *mutation) issueLabel(action string, args object) error {
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	if action == "detach" {
		if _, err := m.seeRow("issue_labels", id); err != nil {
			return err
		}
		return m.delete("issue_labels", id, args)
	}
	values, err := args.fields(map[string]field{"issue_id": idField, "label_id": idField})
	if err != nil {
		return err
	}
	if err := requireFields(values, "issue_id", "label_id"); err != nil {
		return err
	}
	project, _, err := m.seeIssue(values["issue_id"])
	if err != nil {
		return err
	}
	labelProject, err := m.seeLabel(values["label_id"])
	if err != nil {
		return err
	}
	if labelProject != project {
		return rejected("label belongs to another project")
	}
	err = m.tx.QueryRowContext(m.ctx, `INSERT INTO issue_labels (id, issue_id, label_id) VALUES (?, ?, ?)
		ON CONFLICT(issue_id, label_id) DO UPDATE SET deleted_at = NULL RETURNING id`, id, values["issue_id"], values["label_id"]).Scan(&id)
	if err != nil {
		return fmt.Errorf("attach label: %w", err)
	}
	return m.record("issue_labels", id, "put")
}

func (m *mutation) projectRepo(action string, args object) error {
	// The runner checks out and runs agents in this path, and registers it as
	// trusted in its ADEs, so bots can neither move it nor ask for that
	// (humanOnly). Each account sets only the paths of its own runners.
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	if action != "repo.set" {
		if err := m.ownRepo(id); err != nil {
			return err
		}
	}
	switch action {
	case "repo.remove":
		// The ADEs keep trusting the folder: it may be trusted for other work too.
		return m.delete("project_repos", id, args)
	case "repo.trust":
		if len(args) != 0 {
			return rejected("unexpected arguments")
		}
		if err := m.live("project_repos", id); err != nil {
			return err
		}
		if err := m.update("project_repos", id, map[string]any{"trust_request": m.id}); err != nil {
			return err
		}
		return m.record("project_repos", id, "put")
	}
	values, err := args.fields(map[string]field{"project_id": idField, "runner_id": idField, "path": nonempty, "trust": boolean})
	if err != nil {
		return err
	}
	if err := requireFields(values, "project_id", "runner_id", "path"); err != nil {
		return err
	}
	if path := values["path"].(string); !strings.HasPrefix(path, "/") || strings.ContainsRune(path, 0) {
		return rejected("path must be absolute")
	}
	if _, err := m.seeProject(values["project_id"]); err != nil {
		return err
	}
	if err := m.ownRunner(values["runner_id"]); err != nil {
		return err
	}
	// The mutation's ID names the trust request; the runner answers with it.
	var request any
	if trust, _ := values["trust"].(bool); trust {
		request = m.id
	}
	// A new path drops the old path's trust results; the same path keeps them.
	err = m.tx.QueryRowContext(m.ctx, `INSERT INTO project_repos (id, project_id, runner_id, path, trust_request) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(project_id, runner_id) DO UPDATE SET
			trust_request = COALESCE(excluded.trust_request, CASE WHEN `+samePath+` THEN project_repos.trust_request END),
			trust = CASE WHEN `+samePath+` THEN project_repos.trust END,
			trust_at = CASE WHEN `+samePath+` THEN project_repos.trust_at END,
			branch_checked = CASE WHEN `+samePath+` THEN project_repos.branch_checked END,
			branch_found = CASE WHEN `+samePath+` THEN project_repos.branch_found END,
			path = excluded.path, deleted_at = NULL
		RETURNING id`,
		id, values["project_id"], values["runner_id"], values["path"], request).Scan(&id)
	if err != nil {
		return fmt.Errorf("set project repository: %w", err)
	}
	return m.record("project_repos", id, "put")
}

// samePath is true in an upsert of project_repos that keeps a live row's path.
const samePath = `project_repos.path = excluded.path AND project_repos.deleted_at IS NULL`

// ownRepo refuses a repository row that is not on one of the account's
// runners in a project it sees.
func (m *mutation) ownRepo(id string) error {
	var project, runner string
	err := m.tx.QueryRowContext(m.ctx, `SELECT project_id, runner_id FROM project_repos WHERE id = ? AND deleted_at IS NULL`, id).Scan(&project, &runner)
	if errors.Is(err, sql.ErrNoRows) {
		return rejected("row not found in project_repos")
	}
	if err != nil {
		return fmt.Errorf("read project repository: %w", err)
	}
	role, err := m.projectRole(project)
	if err != nil {
		return err
	}
	mine, err := access.OwnsRunner(m.ctx, m.tx, m.account, runner)
	if err != nil {
		return err
	}
	if !role.Sees() || !mine {
		return rejected("row not found in project_repos")
	}
	return nil
}

// addMember gives an account a role in a project (SPEC §6.1).
func (m *mutation) addMember(project, account, role string) error {
	newID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate member ID: %w", err)
	}
	return m.addMemberRow(newID.String(), project, account, role)
}

// addMemberRow writes a member row with id when the account was never in the
// project. The row is found by (project, account), so a member who comes back
// keeps the old row and its id.
func (m *mutation) addMemberRow(newID, project, account, role string) error {
	var id string
	err := m.tx.QueryRowContext(m.ctx, `INSERT INTO project_members (id, project_id, actor_id, role, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(project_id, actor_id) DO UPDATE SET role = excluded.role, deleted_at = NULL RETURNING id`,
		newID, project, account, role, m.now).Scan(&id)
	if err != nil {
		return fmt.Errorf("add project member: %w", err)
	}
	return m.record("project_members", id, "put")
}

// issueScope checks what an issue request points at against the account's
// scope: the issue's project (both of them when it moves), its parent, its
// blockers are checked where they are added, and its people.
func (m *mutation) issueScope(values map[string]any, old *db.Issue) error {
	project := ""
	if old != nil {
		project = old.ProjectID
	}
	people := values
	if moved, ok := values["project_id"].(string); ok && moved != project {
		if _, err := m.seeProject(moved); err != nil {
			return err
		}
		project = moved
		// The people the issue keeps must fit the project it moves into.
		if old != nil {
			people = maps.Clone(values)
			if _, ok := people["assignee_id"]; !ok && old.AssigneeID.Valid {
				people["assignee_id"] = old.AssigneeID.String
			}
			if _, ok := people["reviewer_id"]; !ok {
				people["reviewer_id"] = old.ReviewerID
			}
		}
	}
	if parent, ok := values["parent_id"].(string); ok {
		if _, _, err := m.seeIssue(parent); err != nil {
			return err
		}
	}
	return m.people(project, people)
}
