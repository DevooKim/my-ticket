package api

import (
	"bytes"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

func reject(t *testing.T, router http.Handler, name string, args map[string]any, want string) {
	t.Helper()
	result := send(t, router, request(t, name, args))[0]
	if result.OK || result.Error != want {
		t.Fatalf("%s %v: got %+v, want rejection %q", name, args, result, want)
	}
}

func newIssue(t *testing.T, router http.Handler, project string, extra map[string]any) string {
	t.Helper()
	issue := id(t)
	args := map[string]any{"id": issue, "project_id": project, "title": "Issue"}
	for k, v := range extra {
		args[k] = v
	}
	change(t, router, "issue.create", args)
	return issue
}

func newProject(t *testing.T, router http.Handler, key string) string {
	t.Helper()
	project := id(t)
	change(t, router, "project.create", map[string]any{"id": project, "name": key, "key": key, "color": "blue"})
	return project
}

func liveCount(t *testing.T, conn *sql.DB, query string, args ...any) int {
	t.Helper()
	var count int
	if err := conn.QueryRowContext(t.Context(), query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestRelationRules(t *testing.T) {
	_, router := syncFixture(t)
	project := newProject(t, router, "REL")
	a, b, c := newIssue(t, router, project, nil), newIssue(t, router, project, nil), newIssue(t, router, project, nil)
	relate := func(source, target, kind string) map[string]any {
		return map[string]any{"id": id(t), "issue_id": source, "other_id": target, "type": kind}
	}
	link := relate(a, b, "blocks")
	change(t, router, "relation.create", link)
	change(t, router, "relation.create", relate(b, c, "blocks"))
	change(t, router, "relation.create", relate(a, c, "related"))

	for _, tt := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"self block", relate(a, a, "blocks"), "an issue cannot be related to itself"},
		{"self related", relate(a, a, "related"), "an issue cannot be related to itself"},
		{"unknown type", relate(a, b, "duplicates"), "relation type must be blocks or related"},
		{"duplicate block", relate(a, b, "blocks"), "relation already exists"},
		{"duplicate related reversed", relate(c, a, "related"), "relation already exists"},
		{"mutual block", relate(b, a, "blocks"), "blocking relation would create a cycle"},
		{"three-way cycle", relate(c, a, "blocks"), "blocking relation would create a cycle"},
		{"missing issue", relate(a, id(t), "blocks"), "row not found in issues"},
	} {
		t.Run(tt.name, func(t *testing.T) { reject(t, router, "relation.create", tt.args, tt.want) })
	}

	// Removing the first edge opens the loop again and lets the reverse block through.
	change(t, router, "relation.delete", map[string]any{"id": link["id"]})
	change(t, router, "relation.create", relate(c, a, "blocks"))
	reject(t, router, "relation.create", relate(a, b, "blocks"), "blocking relation would create a cycle")
}

func TestRelationCycleIgnoresDeletedIssues(t *testing.T) {
	_, router := syncFixture(t)
	project := newProject(t, router, "DEL")
	a, b, c := newIssue(t, router, project, nil), newIssue(t, router, project, nil), newIssue(t, router, project, nil)
	change(t, router, "relation.create", map[string]any{"id": id(t), "issue_id": a, "other_id": b, "type": "blocks"})
	change(t, router, "relation.create", map[string]any{"id": id(t), "issue_id": b, "other_id": c, "type": "blocks"})
	change(t, router, "issue.delete", map[string]any{"id": b})
	change(t, router, "relation.create", map[string]any{"id": id(t), "issue_id": c, "other_id": a, "type": "blocks"})
}

func TestSubIssueRules(t *testing.T) {
	conn, router := syncFixture(t)
	project, other := newProject(t, router, "SUB"), newProject(t, router, "OTH")
	parent := newIssue(t, router, project, nil)
	child := newIssue(t, router, project, map[string]any{"parent_id": parent})
	loose := newIssue(t, router, project, nil)

	reject(t, router, "issue.create", map[string]any{"id": id(t), "project_id": project, "title": "Deep", "parent_id": child}, "sub-issues cannot have sub-issues")
	reject(t, router, "issue.create", map[string]any{"id": id(t), "project_id": other, "title": "Elsewhere", "parent_id": parent}, "a sub-issue must stay in its parent's project")
	reject(t, router, "issue.update", map[string]any{"id": loose, "patch": map[string]any{"parent_id": child}}, "sub-issues cannot have sub-issues")
	reject(t, router, "issue.update", map[string]any{"id": parent, "patch": map[string]any{"parent_id": loose}}, "an issue with sub-issues cannot become a sub-issue")
	reject(t, router, "issue.update", map[string]any{"id": parent, "patch": map[string]any{"parent_id": parent}}, "parent would create a cycle")
	reject(t, router, "issue.update", map[string]any{"id": child, "patch": map[string]any{"project_id": other}}, "a sub-issue must stay in its parent's project")
	reject(t, router, "issue.update", map[string]any{"id": parent, "patch": map[string]any{"project_id": other}}, "an issue with sub-issues cannot change its project")
	reject(t, router, "issue.update", map[string]any{"id": loose, "patch": map[string]any{"project_id": other, "parent_id": parent}}, "a sub-issue must stay in its parent's project")

	// Detaching and moving in one patch is fine, and so is attaching a loose issue.
	patch(t, router, "issue", child, map[string]any{"parent_id": nil, "project_id": other})
	patch(t, router, "issue", loose, map[string]any{"parent_id": parent})
	if n := liveCount(t, conn, `SELECT COUNT(*) FROM issues WHERE parent_id = ? AND deleted_at IS NULL`, parent); n != 1 {
		t.Fatalf("children of parent = %d, want 1", n)
	}
}

func TestDeleteParentDeletesSubIssues(t *testing.T) {
	conn, router := syncFixture(t)
	project := newProject(t, router, "CAS")
	parent := newIssue(t, router, project, nil)
	first := newIssue(t, router, project, map[string]any{"parent_id": parent, "status": "todo", "assignee_id": seedBot})
	second := newIssue(t, router, project, map[string]any{"parent_id": parent})
	// A sibling blocked by a child starts as soon as the child goes away with its parent.
	waiting := newIssue(t, router, project, map[string]any{"status": "todo", "assignee_id": seedBot, "blocked_by": []string{second}})
	runFor(t, conn, first, 1)
	runFor(t, conn, waiting, 0)

	change(t, router, "issue.delete", map[string]any{"id": parent})
	for _, issue := range []string{parent, first, second} {
		if n := liveCount(t, conn, `SELECT COUNT(*) FROM issues WHERE id = ? AND deleted_at IS NOT NULL`, issue); n != 1 {
			t.Fatalf("issue %s was not deleted", issue)
		}
	}
	if run := runFor(t, conn, first, 1); run.State != "canceled" {
		t.Fatalf("deleted child run: %+v", run)
	}
	runFor(t, conn, waiting, 1)
	reject(t, router, "issue.delete", map[string]any{"id": first}, "row not found in issues")
}

func TestBlockedOnCreateNeverStartsARun(t *testing.T) {
	conn, router := syncFixture(t)
	project := newProject(t, router, "BLK")
	blocker := newIssue(t, router, project, map[string]any{"status": "in_progress"})
	blocked := newIssue(t, router, project, map[string]any{"status": "todo", "assignee_id": seedBot, "blocked_by": []string{blocker}})
	runFor(t, conn, blocked, 0)
	if n := liveCount(t, conn, `SELECT COUNT(*) FROM relations WHERE issue_id = ? AND other_id = ? AND type = 'blocks' AND deleted_at IS NULL`, blocker, blocked); n != 1 {
		t.Fatalf("relations = %d, want 1", n)
	}
	patch(t, router, "issue", blocker, map[string]any{"status": "done"})
	runFor(t, conn, blocked, 1)

	reject(t, router, "issue.create", map[string]any{"id": id(t), "project_id": project, "title": "Bad", "blocked_by": []string{id(t)}}, "row not found in issues")
	reject(t, router, "issue.create", map[string]any{"id": id(t), "project_id": project, "title": "Bad", "blocked_by": "nope"}, "invalid blocked_by")
	reject(t, router, "issue.create", map[string]any{"id": id(t), "project_id": project, "title": "Twice", "blocked_by": []string{blocker, blocker}}, "relation already exists")
}

func TestV1BlockedBy(t *testing.T) {
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	router := chi.NewRouter()
	router.Use(asFirstAccount)
	schema := Register(router, testBuild)
	store := mtsync.New(conn)
	RegisterSync(router, schema, store, mutate.New(store))
	RegisterV1(schema, store, mutate.New(store))
	newProject(t, router, "VB")
	var first, second, third map[string]any
	jsonCall(t, router, http.MethodPost, "/api/v1/issues", map[string]any{"project_id": "VB", "title": "First", "status": "in_progress"}, &first)
	jsonCall(t, router, http.MethodPost, "/api/v1/issues", map[string]any{
		"project_id": "VB", "title": "Second", "status": "todo", "assignee_id": "claude-opus", "blocked_by": []string{"VB-1"},
	}, &second)
	runFor(t, conn, second["id"].(string), 0)
	jsonCall(t, router, http.MethodPost, "/api/v1/issues", map[string]any{"project_id": "VB", "title": "Third"}, &third)
	jsonCall(t, router, http.MethodPatch, "/api/v1/issues/VB-3", map[string]any{"blocked_by": []string{"VB-2"}, "title": "Third again"}, &third)
	if third["title"] != "Third again" {
		t.Fatalf("patched: %#v", third)
	}
	var detail map[string]any
	jsonCall(t, router, http.MethodGet, "/api/v1/issues/VB-3", nil, &detail)
	relations := detail["relations"].([]any)
	if len(relations) != 1 || relations[0].(map[string]any)["issue_key"] != "VB-2" {
		t.Fatalf("relations: %#v", detail["relations"])
	}
	for name, body := range map[string]string{
		"transitive cycle": `{"blocked_by":["VB-3"]}`,
		"unknown blocker":  `{"blocked_by":["VB-404"]}`,
		"not a list":       `{"blocked_by":"VB-3"}`,
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/v1/issues/VB-1", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status %d %s", name, rec.Code, rec.Body.String())
		}
	}
}
