package api

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

func TestV1ReadsFilterAndExpand(t *testing.T) {
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	router := chi.NewRouter()
	router.Use(asFirstAccount)
	schema := Register(router, testBuild)
	store := mtsync.New(conn)
	RegisterSync(router, schema, store, mutate.New(store))
	RegisterV1(schema, store, mutate.New(store))

	const human, bot = "01938240-6c00-7000-8000-000000000001", "01938240-6c00-7000-8000-000000000002"
	one, two := id(t), id(t)
	expectOK(t, send(t, router,
		request(t, "project.create", map[string]any{"id": one, "name": "One", "key": "ONE", "color": "blue"}),
		request(t, "project.create", map[string]any{"id": two, "name": "Two", "key": "TWO", "color": "red"}),
	)...)
	create := func(body map[string]any) map[string]any {
		t.Helper()
		var out map[string]any
		jsonCall(t, router, http.MethodPost, "/api/v1/issues", body, &out)
		return out
	}
	a := create(map[string]any{"project_id": "ONE", "title": "A", "status": "todo", "assignee_id": "claude-opus"})
	b := create(map[string]any{"project_id": "ONE", "title": "B", "parent_id": "ONE-1", "blocked_by": []string{"ONE-1"}})
	gone := create(map[string]any{"project_id": "ONE", "title": "Gone", "parent_id": "ONE-1"})
	other := create(map[string]any{"project_id": "TWO", "title": "Other"})
	c := create(map[string]any{"project_id": "ONE", "title": "C", "parent_id": "ONE-1"})
	if a["assignee_id"] != bot || b["key"] != "ONE-2" || other["key"] != "TWO-1" || c["key"] != "ONE-4" {
		t.Fatalf("created %v %v %v %v", a, b, other, c)
	}
	// Rows deleted behind the API's back must disappear from reads.
	for _, q := range []string{
		`UPDATE issues SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE id = '` + gone["id"].(string) + `'`,
		`INSERT INTO comments(id, issue_id, author_id, body, deleted_at) VALUES ('` + id(t) + `', '` + a["id"].(string) + `', '` + human + `', 'deleted', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO comments(id, issue_id, author_id, body) VALUES ('` + id(t) + `', '` + a["id"].(string) + `', '` + human + `', 'kept')`,
		`INSERT INTO comments(id, issue_id, author_id, body) VALUES ('` + id(t) + `', '` + b["id"].(string) + `', '` + human + `', 'elsewhere')`,
	} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}

	keys := func(path string) []string {
		t.Helper()
		var list []map[string]any
		jsonCall(t, router, http.MethodGet, path, nil, &list)
		out := []string{}
		for _, row := range list {
			out = append(out, row["key"].(string))
		}
		return out
	}
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"/api/v1/issues", []string{"ONE-1", "ONE-2", "TWO-1", "ONE-4"}},
		{"/api/v1/issues?project=one", []string{"ONE-1", "ONE-2", "ONE-4"}},
		{"/api/v1/issues?project=TWO", []string{"TWO-1"}},
		{"/api/v1/issues?status=todo", []string{"ONE-1"}},
		{"/api/v1/issues?assignee=claude-opus", []string{"ONE-1"}},
		{"/api/v1/issues?assignee=" + bot, []string{"ONE-1"}},
		{"/api/v1/issues?parent=one-1", []string{"ONE-2", "ONE-4"}},
		{"/api/v1/issues?parent=ONE-1&project=TWO", []string{}},
		{"/api/v1/issues?parent=ONE-99", []string{}},
		{"/api/v1/issues?parent=junk", []string{}},
		{"/api/v1/issues?project=NOPE", []string{}},
	} {
		if got := keys(tc.path); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.path, got, tc.want)
		}
	}

	var detail struct {
		Key       string
		Comments  []map[string]any
		Children  []map[string]any
		Relations []map[string]any
	}
	jsonCall(t, router, http.MethodGet, "/api/v1/issues/one-1", nil, &detail)
	if detail.Key != "ONE-1" || len(detail.Comments) != 1 || detail.Comments[0]["body"] != "kept" {
		t.Fatalf("detail: %+v", detail)
	}
	if len(detail.Children) != 2 || detail.Children[0]["key"] != "ONE-2" || detail.Children[1]["key"] != "ONE-4" {
		t.Fatalf("children: %+v", detail.Children)
	}
	if len(detail.Relations) != 1 || detail.Relations[0]["issue_key"] != "ONE-1" || detail.Relations[0]["other_key"] != "ONE-2" || detail.Relations[0]["type"] != "blocks" {
		t.Fatalf("relations: %+v", detail.Relations)
	}

	// The blocked side sees the same relation.
	jsonCall(t, router, http.MethodGet, "/api/v1/issues/ONE-2", nil, &detail)
	if len(detail.Relations) != 1 || detail.Relations[0]["issue_key"] != "ONE-1" || len(detail.Comments) != 1 || len(detail.Children) != 0 {
		t.Fatalf("blocked side: %+v", detail)
	}

	for _, path := range []string{"/api/v1/issues/ONE-3", "/api/v1/issues/" + gone["id"].(string), "/api/v1/issues/ONE-01", "/api/v1/issues/junk"} {
		rec := getStatus(t, router, path)
		if rec != http.StatusNotFound {
			t.Errorf("GET %s: %d", path, rec)
		}
	}
}

func getStatus(t *testing.T, router http.Handler, path string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec.Code
}
