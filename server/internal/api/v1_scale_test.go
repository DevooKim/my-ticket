package api

import (
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

// SPEC §7.5 sizes; the ticket budget for mt issue list/show is 200ms.
const (
	scaleIssues   = 2000
	scaleComments = 10000
	scaleBudget   = 200 * time.Millisecond
)

func TestV1ReadsStayFastAtScale(t *testing.T) {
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

	const human = "01938240-6c00-7000-8000-000000000001"
	tx, err := conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	project := id(t)
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO projects(id, name, key, color, next_number, owner_id) VALUES (?, 'Scale', 'SCALE', 'blue', ?, ?)`, project, scaleIssues+1, mutate.SeedActorID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO project_members(id, project_id, actor_id, role) VALUES (?, ?, ?, 'owner')`, id(t), project, mutate.SeedActorID); err != nil {
		t.Fatal(err)
	}
	issues := make([]string, scaleIssues)
	for i := range issues {
		issues[i] = id(t)
		status := []string{"backlog", "todo", "in_progress", "done"}[i%4]
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO issues(id, project_id, number, title, description, status, reviewer_id, created_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			issues[i], project, i+1, fmt.Sprintf("Issue %d", i+1), "Some description text for the issue.", status, human, human); err != nil {
			t.Fatal(err)
		}
	}
	for i := range scaleComments {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO comments(id, issue_id, author_id, body) VALUES (?, ?, ?, ?)`,
			id(t), issues[i%scaleIssues], human, fmt.Sprintf("Comment %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	timed := func(name, path string, out any) {
		t.Helper()
		start := time.Now()
		jsonCall(t, router, http.MethodGet, path, nil, out)
		t.Logf("%s took %s", name, time.Since(start))
		if took := time.Since(start); took > scaleBudget {
			t.Errorf("%s took %s, budget %s", name, took, scaleBudget)
		}
	}
	var list []map[string]any
	timed("list", "/api/v1/issues", &list)
	if len(list) != scaleIssues {
		t.Fatalf("listed %d issues", len(list))
	}
	timed("list filtered", "/api/v1/issues?project=SCALE&status=todo", &list)
	if len(list) != scaleIssues/4 {
		t.Fatalf("filtered list has %d issues", len(list))
	}
	var detail map[string]any
	timed("show", "/api/v1/issues/SCALE-777", &detail)
	if detail["key"] != "SCALE-777" || len(detail["comments"].([]any)) != scaleComments/scaleIssues {
		t.Fatalf("detail: %v", detail)
	}
}
