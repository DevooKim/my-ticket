package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

func TestV1Issues(t *testing.T) {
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
	project := id(t)
	expectOK(t, send(t, router, request(t, "project.create", map[string]any{"id": project, "name": "Example", "key": "TEST", "color": "blue"}))...)
	var created map[string]any
	jsonCall(t, router, http.MethodPost, "/api/v1/issues", map[string]any{"project_id": "TEST", "title": "Parent", "description": "Details"}, &created)
	if created["key"] != "TEST-1" {
		t.Fatalf("created: %#v", created)
	}
	var child map[string]any
	jsonCall(t, router, http.MethodPost, "/api/v1/issues", map[string]any{"project_id": "TEST", "title": "Child", "parent_id": "TEST-1"}, &child)
	var updated map[string]any
	jsonCall(t, router, http.MethodPatch, "/api/v1/issues/TEST-1", map[string]any{"status": "todo"}, &updated)
	if updated["status"] != "todo" {
		t.Fatalf("updated: %#v", updated)
	}
	var comment map[string]any
	jsonCall(t, router, http.MethodPost, "/api/v1/issues/TEST-1/comments", map[string]any{"body": "Hello"}, &comment)
	relation := id(t)
	_, err = conn.ExecContext(t.Context(), "INSERT INTO relations(id, issue_id, other_id, type) VALUES (?, ?, ?, 'related')", relation, created["id"], child["id"])
	if err != nil {
		t.Fatal(err)
	}
	var detail map[string]any
	jsonCall(t, router, http.MethodGet, "/api/v1/issues/TEST-1", nil, &detail)
	for _, k := range []string{"comments", "children", "relations"} {
		if len(detail[k].([]any)) != 1 {
			t.Fatalf("%s: %#v", k, detail[k])
		}
	}
	if detail["description"] != "Details" {
		t.Fatal(detail)
	}
	var list []map[string]any
	jsonCall(t, router, http.MethodGet, "/api/v1/issues?parent=TEST-1", nil, &list)
	if len(list) != 1 || list[0]["key"] != "TEST-2" {
		t.Fatal(list)
	}
	jsonCall(t, router, http.MethodGet, "/api/v1/issues?assignee=missing", nil, &list)
	if len(list) != 0 {
		t.Fatalf("unknown assignee matched issues: %#v", list)
	}
	for _, body := range []string{
		`{"project_id":"TEST","title":"Invalid override","assignee_id":"claude-opus","assign_model":"other"}`,
		`null`,
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/issues", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code < 400 || rec.Code >= 500 {
			t.Fatalf("invalid create %s: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	var changes mtsync.Page
	jsonCall(t, router, http.MethodGet, "/api/sync/changes?since=0&limit=500", nil, &changes)
	found := false
	for _, c := range changes.Changes {
		if c.Entity == "issues" && c.ID == created["id"] {
			found = true
		}
	}
	if !found {
		t.Fatal("REST issue missing sync change")
	}
}
