package mutate

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"

	"my-ticket/server/internal/db"
	mtsync "my-ticket/server/internal/sync"
)

func (m *mutation) prepareIssue(id string, values map[string]any, old *db.Issue) error {
	_, namedReviewer := values["reviewer_id"]
	if old == nil {
		if err := requireFields(values, "project_id", "title"); err != nil {
			return err
		}
		values["created_by"] = m.actor
		if _, ok := values["reviewer_id"]; !ok {
			// The account that made the issue reviews it; a bot's sub-issue is
			// reviewed by that bot (SPEC §6.2).
			values["reviewer_id"] = m.account
			if values["parent_id"] != nil {
				actor, err := m.q.GetActor(m.ctx, m.actor)
				if err != nil {
					return fmt.Errorf("read issue creator: %w", err)
				}
				if actor.Kind == "bot" {
					values["reviewer_id"] = m.actor
				}
			}
		}
	}
	for _, ref := range []struct{ field, table string }{
		{"project_id", "projects"}, {"assignee_id", "actors"}, {"reviewer_id", "actors"}, {"parent_id", "issues"},
	} {
		if err := m.live(ref.table, values[ref.field]); err != nil {
			return err
		}
	}
	if parent := values["parent_id"]; parent != nil {
		var cycle bool
		err := m.tx.QueryRowContext(m.ctx, `WITH RECURSIVE ancestors(id) AS (
			SELECT ? UNION SELECT issues.parent_id FROM issues JOIN ancestors ON issues.id = ancestors.id
			WHERE issues.parent_id IS NOT NULL
		) SELECT EXISTS(SELECT 1 FROM ancestors WHERE id = ?)`, parent, id).Scan(&cycle)
		if err != nil {
			return fmt.Errorf("check issue ancestry: %w", err)
		}
		if cycle {
			return rejected("parent would create a cycle")
		}
	}
	if err := m.checkHierarchy(id, values, old); err != nil {
		return err
	}
	if err := m.validateAssignment(values, old); err != nil {
		return err
	}
	if err := m.botReviewer(values, old, namedReviewer); err != nil {
		return err
	}
	if err := m.checkSameRunner(id, values, old); err != nil {
		return err
	}
	if status, ok := values["status"]; ok && (old == nil || status != old.Status) {
		if status == "done" {
			values["completed_at"] = m.now
		} else if old != nil && old.Status == "done" {
			values["completed_at"] = nil
		}
	}
	if project, ok := values["project_id"].(string); ok && (old == nil || project != old.ProjectID) {
		if old != nil {
			// The runner finishes a run in the repository and branch it started
			// in, which come from the project; moving would mix the two.
			open, err := m.ids(`SELECT id FROM runs WHERE issue_id = ? AND `+openRun+` LIMIT 1`, id)
			if err != nil {
				return err
			}
			if len(open) > 0 {
				return rejected("cannot move an issue with an open run")
			}
			// Labels are the project's own (SPEC §13.3).
			labels, err := m.ids(`SELECT id FROM issue_labels WHERE issue_id = ? AND deleted_at IS NULL ORDER BY id`, id)
			if err != nil {
				return err
			}
			for _, label := range labels {
				if err := m.delete("issue_labels", label, nil); err != nil {
					return err
				}
			}
		}
		var number int64
		err := m.tx.QueryRowContext(m.ctx, `UPDATE projects SET next_number = next_number + 1
			WHERE id = ? RETURNING next_number - 1`, project).Scan(&number)
		if err != nil {
			return fmt.Errorf("allocate issue number: %w", err)
		}
		values["number"] = number
		return m.record("projects", project, "put")
	}
	return nil
}

// Sub-issues are one level deep and live in their parent's project.
func (m *mutation) checkHierarchy(id string, values map[string]any, old *db.Issue) error {
	project, parent := "", sql.NullString{}
	if old != nil {
		project, parent = old.ProjectID, old.ParentID
	}
	projectChanged, parentChanged := false, false
	if value, ok := values["project_id"].(string); ok && value != project {
		project, projectChanged = value, old != nil
	}
	if value, ok := values["parent_id"]; ok {
		text, valid := value.(string)
		parent, parentChanged = sql.NullString{String: text, Valid: valid}, true
	}
	if parent.Valid && (parentChanged || projectChanged) {
		var parentProject string
		var grandparent sql.NullString
		err := m.tx.QueryRowContext(m.ctx, `SELECT project_id, parent_id FROM issues WHERE id = ?`, parent.String).Scan(&parentProject, &grandparent)
		if err != nil {
			return fmt.Errorf("read parent issue: %w", err)
		}
		if grandparent.Valid {
			return rejected("sub-issues cannot have sub-issues")
		}
		if parentProject != project {
			return rejected("a sub-issue must stay in its parent's project")
		}
	}
	if old == nil || (!(parentChanged && parent.Valid) && !projectChanged) {
		return nil
	}
	children, err := m.ids(`SELECT id FROM issues WHERE parent_id = ? AND deleted_at IS NULL LIMIT 1`, id)
	if err != nil {
		return err
	}
	if len(children) > 0 && parent.Valid && parentChanged {
		return rejected("an issue with sub-issues cannot become a sub-issue")
	}
	if len(children) > 0 && projectChanged {
		return rejected("an issue with sub-issues cannot change its project")
	}
	return nil
}

// checkSameRunner keeps a sub-issue's bot on the runner of its parent's bot:
// approving a sub-issue merges its branch into the parent's branch, which
// happens inside one machine's repository (SPEC §9).
func (m *mutation) checkSameRunner(id string, values map[string]any, old *db.Issue) error {
	_, assign := values["assignee_id"]
	_, reparent := values["parent_id"]
	if old != nil && !assign && !reparent {
		return nil
	}
	var assignee, parent sql.NullString
	if old != nil {
		assignee, parent = old.AssigneeID, old.ParentID
	}
	assignee = patchedString(values, "assignee_id", assignee)
	parent = patchedString(values, "parent_id", parent)
	if !assignee.Valid {
		return nil
	}
	if parent.Valid {
		var parentAssignee sql.NullString
		if err := m.tx.QueryRowContext(m.ctx, `SELECT assignee_id FROM issues WHERE id = ?`, parent.String).Scan(&parentAssignee); err != nil {
			return fmt.Errorf("read parent assignee: %w", err)
		}
		if parentAssignee.Valid {
			if err := m.sameRunner(assignee.String, parentAssignee.String); err != nil {
				return err
			}
		}
	}
	if old == nil || !assign {
		return nil
	}
	children, err := m.ids(`SELECT DISTINCT assignee_id FROM issues WHERE parent_id = ? AND assignee_id IS NOT NULL
		AND deleted_at IS NULL AND status NOT IN ('done', 'canceled') ORDER BY assignee_id`, id)
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := m.sameRunner(child, assignee.String); err != nil {
			return err
		}
	}
	return nil
}

// sameRunner rejects a sub-issue bot on another runner than the parent's bot.
// People and bots still waiting for their first runner fit anywhere.
func (m *mutation) sameRunner(child, parent string) error {
	type placed struct{ bot, runner, runnerName string }
	read := func(actor string) (placed, bool, error) {
		var p placed
		err := m.tx.QueryRowContext(m.ctx, `SELECT a.name, r.id, r.name FROM bots b JOIN actors a ON a.id = b.actor_id
			JOIN runners r ON r.id = b.runner_id WHERE b.actor_id = ? AND b.deleted_at IS NULL`, actor).Scan(&p.bot, &p.runner, &p.runnerName)
		if errors.Is(err, sql.ErrNoRows) {
			return p, false, nil
		}
		if err != nil {
			return p, false, fmt.Errorf("read bot runner: %w", err)
		}
		return p, true, nil
	}
	c, ok, err := read(child)
	if err != nil || !ok {
		return err
	}
	p, ok, err := read(parent)
	if err != nil || !ok || c.runner == p.runner {
		return err
	}
	return rejected(fmt.Sprintf("sub-issue bot runs on another runner: %s is on %s, the parent issue's %s is on %s",
		c.bot, c.runnerName, p.bot, p.runnerName))
}

func patchedString(values map[string]any, field string, old sql.NullString) sql.NullString {
	if value, ok := values[field]; ok {
		text, valid := value.(string)
		return sql.NullString{String: text, Valid: valid}
	}
	return old
}

func (m *mutation) validateAssignment(values map[string]any, old *db.Issue) error {
	_, assign := values["assignee_id"]
	_, model := values["assign_model"]
	_, effort := values["assign_effort"]
	if !assign && !model && !effort {
		return nil
	}
	if old == nil {
		old = &db.Issue{}
	}
	assignee := patchedString(values, "assignee_id", old.AssigneeID)
	if assign && assignee != old.AssigneeID {
		for _, field := range []string{"assign_model", "assign_effort"} {
			if _, explicit := values[field]; !explicit {
				values[field] = nil
			}
		}
	}
	for _, field := range []string{"assign_model", "assign_effort"} {
		if values[field] == "" {
			values[field] = nil
		}
	}
	assignModel := patchedString(values, "assign_model", old.AssignModel)
	assignEffort := patchedString(values, "assign_effort", old.AssignEffort)
	if !assignModel.Valid && !assignEffort.Valid {
		return nil
	}
	if !assignee.Valid {
		return rejected("assignment overrides require a bot")
	}
	bot, err := m.q.GetBot(m.ctx, assignee.String)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && bot.DeletedAt.Valid) {
		return rejected("assignment overrides require a bot")
	}
	if err != nil {
		return fmt.Errorf("read assigned bot: %w", err)
	}
	if (assignModel.Valid && bot.Model.String != "") || (assignEffort.Valid && bot.Effort.String != "") {
		return rejected("cannot override a fixed bot model or effort")
	}
	return nil
}

func (m *mutation) patchIssue(id string, values map[string]any) error {
	old, err := m.q.GetIssue(m.ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && old.DeletedAt.Valid) {
		return rejected("row not found in issues")
	}
	if err != nil {
		return fmt.Errorf("read issue before patch: %w", err)
	}
	if err := m.prepareIssue(id, values, &old); err != nil {
		return err
	}
	if err := m.update("issues", id, values); err != nil {
		return err
	}
	if err := m.record("issues", id, "put"); err != nil {
		return err
	}
	if moved, ok := values["project_id"].(string); ok && moved != old.ProjectID {
		// Who sees the issue and its rows changed with its project (SPEC §7.7).
		if err := mtsync.ResyncMove(m.ctx, m.tx, old.ProjectID, moved); err != nil {
			return err
		}
	}
	for _, diff := range []struct {
		field  string
		before sql.NullString
	}{
		{"status", stringValue(old.Status)},
		{"assignee_id", old.AssigneeID},
		{"reviewer_id", stringValue(old.ReviewerID)},
		{"priority", stringValue(strconv.FormatInt(old.Priority, 10))},
		{"title", stringValue(old.Title)},
		{"description", stringValue(old.Description)},
	} {
		value, ok := values[diff.field]
		if !ok {
			continue
		}
		var after sql.NullString
		if value != nil {
			after = stringValue(fmt.Sprint(value))
		}
		if after == diff.before {
			continue
		}
		if diff.field == "description" {
			// Who edited what the bot reads is kept, not the text (SPEC §8.7).
			diff.before, after = sql.NullString{}, sql.NullString{}
		}
		activityID, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("generate activity id: %w", err)
		}
		if err := m.q.CreateActivity(m.ctx, db.CreateActivityParams{
			ID: activityID.String(), IssueID: id, ActorID: m.actor, Type: diff.field,
			FromValue: diff.before, ToValue: after,
		}); err != nil {
			return fmt.Errorf("write issue activity: %w", err)
		}
		if err := m.record("activities", activityID.String(), "put"); err != nil {
			return err
		}
	}
	status, statusChanged := values["status"].(string)
	statusChanged = statusChanged && status != old.Status
	newAssignee := patchedString(values, "assignee_id", old.AssigneeID)
	assigneeChanged := newAssignee != old.AssigneeID
	botSwap := false
	if assigneeChanged && old.AssigneeID.Valid && newAssignee.Valid {
		oldOwner, err := m.botOwner(old.AssigneeID)
		if err != nil {
			return err
		}
		newOwner, err := m.botOwner(newAssignee)
		if err != nil {
			return err
		}
		botSwap = oldOwner != "" && newOwner != ""
	}
	if assigneeChanged || (statusChanged && (status == "backlog" || status == "canceled")) {
		prevKeep := m.keepChildren
		if botSwap {
			m.keepChildren = true
		}
		err := m.cancelRuns("issue_id", id)
		m.keepChildren = prevKeep
		if err != nil {
			return err
		}
	}
	if botSwap {
		if err := m.handoverChildReviewers(id, old.AssigneeID.String, newAssignee.String); err != nil {
			return err
		}
	}
	if assigneeChanged {
		if err := m.notifyAssigned(id, values["assignee_id"]); err != nil {
			return err
		}
	}
	if statusChanged && (status == "done" || status == "canceled") {
		// Nothing is left to retry once the person closed the issue.
		if err := m.resolveNotices(`issue_id = ? AND type = 'failed'`, id); err != nil {
			return err
		}
		if err := m.queueWorktreeCleanup(id); err != nil {
			return err
		}
		if err := m.childClosed(id); err != nil {
			return err
		}
	} else if statusChanged && (old.Status == "done" || old.Status == "canceled") {
		if err := m.dropClosedCleanup(id); err != nil {
			return err
		}
	}
	if statusChanged && (status == "done" || old.Status == "done") {
		if err := m.scheduleDependents(id); err != nil {
			return err
		}
	}
	if err := m.schedule("i.id = ?", id); err != nil {
		return err
	}
	if assigneeChanged {
		var started bool
		if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE issue_id = ? AND `+openRun+`)`, id).Scan(&started); err != nil {
			return fmt.Errorf("check scheduled run: %w", err)
		}
		if err := m.reassignNews(old, values["assignee_id"], started); err != nil {
			return err
		}
	}
	return nil
}

// reviewSwapStatus moves a reviewing issue back to todo when its bot owner
// switches it to another of their bots, so the new bot starts immediately on
// the same branch and pull request (SPEC §8.2).
func (m *mutation) reviewSwapStatus(old *db.Issue, values map[string]any) error {
	assignee := patchedString(values, "assignee_id", old.AssigneeID)
	if assignee == old.AssigneeID || !assignee.Valid {
		return nil
	}
	if status, ok := values["status"].(string); ok && status != "in_review" && status != "todo" {
		return nil
	}
	owner, err := m.botOwner(assignee)
	if err != nil || owner == "" {
		return err
	}
	var reviewing bool
	if err := m.tx.QueryRowContext(m.ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE issue_id = ? AND deleted_at IS NULL AND state = 'reviewing')`, old.ID).Scan(&reviewing); err != nil {
		return fmt.Errorf("check reviewing run: %w", err)
	}
	if reviewing {
		values["status"] = "todo"
	}
	return nil
}

// handoverChildReviewers transfers open sub-issues reviewed by a parent's old
// bot to the parent's new bot without scheduling them yet (SPEC §9).
func (m *mutation) handoverChildReviewers(parent, oldBot, newBot string) error {
	children, err := m.ids(`SELECT id FROM issues WHERE parent_id = ? AND reviewer_id = ? AND deleted_at IS NULL AND status NOT IN ('done', 'canceled') ORDER BY id`, parent, oldBot)
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := m.update("issues", child, map[string]any{"reviewer_id": newBot}); err != nil {
			return err
		}
		if err := m.record("issues", child, "put"); err != nil {
			return err
		}
		activityID, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("generate activity id: %w", err)
		}
		if err := m.q.CreateActivity(m.ctx, db.CreateActivityParams{
			ID: activityID.String(), IssueID: child, ActorID: m.actor, Type: "reviewer_id",
			FromValue: stringValue(oldBot), ToValue: stringValue(newBot),
		}); err != nil {
			return fmt.Errorf("write sub-issue reviewer activity: %w", err)
		}
		if err := m.record("activities", activityID.String(), "put"); err != nil {
			return err
		}
	}
	return nil
}

func stringValue(value string) sql.NullString {
	return sql.NullString{String: value, Valid: true}
}
