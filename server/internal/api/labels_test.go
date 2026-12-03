package api

import (
	"testing"
)

// Labels belong to one project (SPEC §6.1, §13.3): a new label names its
// project, an issue takes only its own project's labels, and an issue that
// moves loses the labels of the project it left.
func TestLabelsBelongToAProject(t *testing.T) {
	conn, router := syncFixture(t)
	web, app := newProject(t, router, "WEB"), newProject(t, router, "APP")
	issue := newIssue(t, router, web, nil)
	bug, other := id(t), id(t)
	reject(t, router, "label.create", map[string]any{"id": bug, "name": "버그", "color": "red"}, "missing project_id")
	change(t, router, "label.create", map[string]any{"id": bug, "project_id": web, "name": "버그", "color": "red"})
	change(t, router, "label.create", map[string]any{"id": other, "project_id": app, "name": "버그", "color": "red"})

	reject(t, router, "label.attach", map[string]any{"id": id(t), "issue_id": issue, "label_id": other}, "label belongs to another project")
	change(t, router, "label.attach", map[string]any{"id": id(t), "issue_id": issue, "label_id": bug})
	// A label's project is fixed.
	reject(t, router, "label.update", map[string]any{"id": bug, "patch": map[string]any{"project_id": app}}, "unexpected field: project_id")

	patch(t, router, "issue", issue, map[string]any{"project_id": app})
	if n := liveCount(t, conn, `SELECT count(*) FROM issue_labels WHERE issue_id = ? AND deleted_at IS NULL`, issue); n != 0 {
		t.Fatalf("moved issue keeps %d labels of its old project", n)
	}
	if n := liveCount(t, conn, `SELECT count(*) FROM changes WHERE entity = 'issue_labels' AND op = 'delete'`); n != 1 {
		t.Fatalf("label removal logged %d times", n)
	}
	change(t, router, "label.attach", map[string]any{"id": id(t), "issue_id": issue, "label_id": other})
}
