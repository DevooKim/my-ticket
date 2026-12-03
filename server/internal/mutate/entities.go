package mutate

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"my-ticket/server/internal/github"
)

func editable(kind string) map[string]field {
	switch kind {
	case "project":
		return map[string]field{
			"name": nonempty, "key": nonempty, "color": nonempty, "default_branch": nonempty,
			"finish": nonempty, "test_cmd": optionalText, "deploy_cmd": optionalText,
			"push_after_merge": boolean, "github_repo": optionalText, "merge_via": nonempty, "merge_method": nonempty,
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
		return m.patch(kind, table, id, patch)
	case "delete":
		if kind == "issue" {
			return m.deleteIssue(id, args)
		}
		if err := m.delete(table, id, args); err != nil {
			return err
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
	if kind == "comment" {
		allowed["issue_id"] = idField
	}
	values, err := args.fields(allowed)
	if err != nil {
		return err
	}
	values["id"] = id
	switch kind {
	case "issue":
		if err := m.prepareIssue(id, values, nil); err != nil {
			return err
		}
	case "project":
		if err := requireFields(values, "name", "key", "color"); err != nil {
			return err
		}
		if err := m.checkGitHub(id, values, false); err != nil {
			return err
		}
	case "label":
		if err := requireFields(values, "name", "color"); err != nil {
			return err
		}
	case "comment":
		if err := requireFields(values, "issue_id", "body"); err != nil {
			return err
		}
		if err := m.live("issues", values["issue_id"]); err != nil {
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
	if kind == "comment" {
		return m.claimAttachments(id, values["issue_id"].(string), values["body"].(string))
	}
	if kind == "issue" {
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
	if kind == "comment" {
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
		issueID, err := m.commentIssue(id)
		if err != nil {
			return err
		}
		return m.claimAttachments(id, issueID, body)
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
	_, err = m.tx.ExecContext(m.ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, deleted_at = NULL`, key, string(value))
	if err != nil {
		return fmt.Errorf("set setting: %w", err)
	}
	if err := m.record("settings", key.(string), "put"); err != nil {
		return err
	}
	if key == "max_running" {
		return m.promote()
	}
	return nil
}

func (m *mutation) issueLabel(action string, args object) error {
	id, err := args.takeID("id")
	if err != nil {
		return err
	}
	if action == "detach" {
		return m.delete("issue_labels", id, args)
	}
	values, err := args.fields(map[string]field{"issue_id": idField, "label_id": idField})
	if err != nil {
		return err
	}
	if err := requireFields(values, "issue_id", "label_id"); err != nil {
		return err
	}
	if err := m.live("issues", values["issue_id"]); err != nil {
		return err
	}
	if err := m.live("labels", values["label_id"]); err != nil {
		return err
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
	// trusted in its ADEs, so bots can neither move it nor ask for that.
	if m.actor != SeedActorID {
		return rejected("only the human can set repository paths")
	}
	id, err := args.takeID("id")
	if err != nil {
		return err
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
	if err := m.live("projects", values["project_id"]); err != nil {
		return err
	}
	if err := m.live("runners", values["runner_id"]); err != nil {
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
