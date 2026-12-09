package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

func syncFixture(t testing.TB) (*sql.DB, *chi.Mux) {
	t.Helper()
	conn, router, _ := syncFixtureStore(t)
	return conn, router
}

func syncFixtureStore(t testing.TB) (*sql.DB, *chi.Mux, *mtsync.Store) {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	router := chi.NewRouter()
	router.Use(asFirstAccount)
	store := mtsync.New(conn)
	RegisterSync(router, Register(router, testBuild), store, mutate.New(store))
	return conn, router, store
}

func id(t testing.TB) string {
	t.Helper()
	u, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	return u.String()
}

func jsonCall(t testing.TB, router http.Handler, method, path string, body, out any) {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

func request(t testing.TB, name string, args any) mutate.Request {
	t.Helper()
	data, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return mutate.Request{ID: id(t), Name: name, Args: data}
}

func send(t testing.TB, router http.Handler, reqs ...mutate.Request) []mutate.Result {
	t.Helper()
	var out struct{ Results []mutate.Result }
	jsonCall(t, router, http.MethodPost, "/api/mutations", map[string]any{"mutations": reqs}, &out)
	if len(out.Results) != len(reqs) {
		t.Fatalf("mutation result count: got %d, want %d", len(out.Results), len(reqs))
	}
	return out.Results
}

func expectOK(t testing.TB, results ...mutate.Result) {
	t.Helper()
	for _, r := range results {
		if !r.OK || r.Seq <= 0 {
			t.Fatalf("unexpected mutation result: %+v", r)
		}
	}
}

func setupIssue(t testing.TB, router http.Handler) (project, issue string, seq int64) {
	t.Helper()
	project, issue = id(t), id(t)
	results := send(t, router,
		request(t, "project.create", map[string]any{"id": project, "name": "Fake project", "key": "TEST", "color": "blue"}),
		request(t, "issue.create", map[string]any{"id": issue, "project_id": project, "title": "First issue"}),
	)
	expectOK(t, results...)
	return project, issue, results[1].Seq
}

func TestMutationReplayAndPatches(t *testing.T) {
	conn, router := syncFixture(t)
	project, issue, base := setupIssue(t, router)
	update := func(patch map[string]any) mutate.Request {
		return request(t, "issue.update", map[string]any{"id": issue, "patch": patch})
	}
	first := update(map[string]any{"status": "todo", "description": "keep this"})
	second := update(map[string]any{"status": "done", "title": "Updated", "priority": 2, "assignee_id": mutate.SeedActorID})
	// The duplicate payload is ignored even if it would override the later value.
	results := send(t, router, first, second, first)
	expectOK(t, results...)
	// first logs the issue and two activities (status, description); second the issue and four.
	if results[0] != results[2] || results[0].Seq != base+3 || results[1].Seq != base+8 {
		t.Fatalf("unexpected sequences: %+v after %d", results, base)
	}
	row, err := db.New(conn).GetIssue(t.Context(), issue)
	if err != nil || row.Status != "done" || row.Description != "keep this" || row.Number.Int64 != 1 || !row.CompletedAt.Valid {
		t.Fatalf("issue: %+v, %v", row, err)
	}
	var page mtsync.Page
	jsonCall(t, router, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d&limit=1", base), nil, &page)
	if len(page.Changes) != 1 || page.Seq != base+1 || page.Changes[0].Entity != "issues" || page.Changes[0].MutationID == nil || *page.Changes[0].MutationID != first.ID {
		t.Fatalf("bad changes page: %+v", page)
	}
	bad := request(t, "issue.create", map[string]any{"id": id(t), "project_id": project, "title": "Invalid", "status": "bad"})
	result := send(t, router, bad)[0]
	if result.OK || result.Error == "" || result != send(t, router, bad)[0] {
		t.Fatalf("rejected result is not durable: %+v", result)
	}
	p, err := db.New(conn).GetProject(t.Context(), project)
	if err != nil || p.NextNumber != 2 {
		t.Fatalf("rejected issue changed project counter: %+v %v", p, err)
	}
	seq, err := db.New(conn).LatestSeq(t.Context())
	if err != nil || seq != results[1].Seq {
		t.Fatalf("rejected or replayed mutation logged a change: %d %v", seq, err)
	}
}

func TestConcurrentMutationReplay(t *testing.T) {
	conn, router := syncFixture(t)
	project, _, seq := setupIssue(t, router)
	issue := id(t)
	req := request(t, "issue.create", map[string]any{"id": issue, "project_id": project, "title": "Concurrent replay"})
	service := mutate.New(mtsync.New(conn))
	type response struct {
		result mutate.Result
		err    error
	}
	start := make(chan struct{})
	responses := make(chan response, 4)
	for range cap(responses) {
		go func() {
			<-start
			result, err := service.Apply(auth.WithIdentity(t.Context(), mutate.SeedActorID, mutate.SeedActorID), req)
			responses <- response{result, err}
		}()
	}
	close(start)
	for range cap(responses) {
		got := <-responses
		if got.err != nil || got.result != (mutate.Result{ID: req.ID, OK: true, Seq: seq + 2}) {
			t.Errorf("concurrent replay: %+v", got)
		}
	}
	p, err := db.New(conn).GetProject(t.Context(), project)
	if err != nil || p.NextNumber != 3 {
		t.Fatalf("number allocated more than once: %+v %v", p, err)
	}
}

func TestSyncEntityLifecycle(t *testing.T) {
	conn, router := syncFixture(t)
	project, issue, _ := setupIssue(t, router)
	label, link, comment, runner, repo := id(t), id(t), id(t), id(t), id(t)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO runners (id, name, tool, ades, version, owner_id) VALUES (?, 'Fake runner', 'herdr', '[]', 'test', ?)`, runner, mutate.SeedActorID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		args       map[string]any
		entity, op string
	}{
		{"project.update", map[string]any{"id": project, "patch": map[string]any{"merge_method": "squash"}}, "projects", "put"},
		{"run_setting.set", map[string]any{"project_id": project, "patch": map[string]any{"push_after_merge": true}}, "run_settings", "put"},
		{"project.archive", map[string]any{"id": project}, "projects", "put"},
		{"project.unarchive", map[string]any{"id": project}, "projects", "put"},
		{"project.repo.set", map[string]any{"id": repo, "project_id": project, "runner_id": runner, "path": "/fake/repo"}, "project_repos", "put"},
		{"project.repo.remove", map[string]any{"id": repo}, "project_repos", "delete"},
		{"label.create", map[string]any{"id": label, "project_id": project, "name": "Fake", "color": "blue"}, "labels", "put"},
		{"label.update", map[string]any{"id": label, "patch": map[string]any{"color": "red"}}, "labels", "put"},
		{"label.attach", map[string]any{"id": link, "issue_id": issue, "label_id": label}, "issue_labels", "put"},
		{"label.detach", map[string]any{"id": link}, "issue_labels", "delete"},
		{"label.attach", map[string]any{"id": id(t), "issue_id": issue, "label_id": label}, "issue_labels", "put"},
		{"label.detach", map[string]any{"id": link}, "issue_labels", "delete"},
		{"label.delete", map[string]any{"id": label}, "labels", "delete"},
		{"comment.create", map[string]any{"id": comment, "issue_id": issue, "body": "First"}, "comments", "put"},
		{"comment.update", map[string]any{"id": comment, "patch": map[string]any{"body": "Edited"}}, "comments", "put"},
		{"comment.delete", map[string]any{"id": comment}, "comments", "delete"},
		{"setting.set", map[string]any{"key": "max_running", "value": 4}, "settings", "put"},
		{"issue.delete", map[string]any{"id": issue}, "issues", "delete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := send(t, router, request(t, tc.name, tc.args))[0]
			expectOK(t, r)
			var p mtsync.Page
			jsonCall(t, router, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d", r.Seq-1), nil, &p)
			if len(p.Changes) != 1 || p.Changes[0].Entity != tc.entity || p.Changes[0].Op != tc.op {
				t.Fatalf("bad log: %+v", p)
			}
			var row map[string]any
			if err := json.Unmarshal(p.Changes[0].Row, &row); err != nil {
				t.Fatal(err)
			}
			if (row["deleted_at"] != nil) != (tc.op == "delete") {
				t.Fatalf("tombstone mismatch: %v", row)
			}
			if tc.name == "setting.set" && row["value"] != float64(4) {
				t.Fatalf("setting value is not a JSON number: %v", row)
			}
			if tc.name == "run_setting.set" && row["push_after_merge"] != true {
				t.Fatalf("run setting flag is not a JSON boolean: %v", row)
			}
		})
	}
	var snapshot mtsync.Snapshot
	jsonCall(t, router, http.MethodGet, "/api/sync/bootstrap", nil, &snapshot)
	if len(snapshot.Rows) != 17 || len(snapshot.Rows["comments"]) != 1 || len(snapshot.Rows["issues"]) != 1 || len(snapshot.Rows["actors"]) != 3 || snapshot.Rows["runs"] == nil {
		t.Fatalf("bad bootstrap table set: %v", snapshot.Rows)
	}

	// Deleting the project changes what its members see: their devices start over (SPEC §7.7).
	r := send(t, router, request(t, "project.delete", map[string]any{"id": project}))[0]
	expectOK(t, r)
	var p mtsync.Page
	jsonCall(t, router, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d", r.Seq-1), nil, &p)
	if !p.Resync || len(p.Changes) != 0 || p.Seq != r.Seq-1 {
		t.Fatalf("changes after a project delete: %+v", p)
	}
	p = mtsync.Page{}
	jsonCall(t, router, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d", r.Seq), nil, &p)
	if p.Resync || len(p.Changes) != 0 || p.Seq != r.Seq {
		t.Fatalf("changes from a cursor past the resync: %+v", p)
	}
	jsonCall(t, router, http.MethodGet, "/api/sync/bootstrap", nil, &snapshot)
	for _, table := range []string{"projects", "project_members", "issues", "comments", "labels", "issue_labels"} {
		if len(snapshot.Rows[table]) != 0 {
			t.Fatalf("bootstrap after the project is deleted has %s: %s", table, snapshot.Rows[table])
		}
	}
	if snapshot.Seq < r.Seq || len(snapshot.Rows["actors"]) != 3 || len(snapshot.Rows["settings"]) != 1 {
		t.Fatalf("bootstrap after the project is deleted: %+v", snapshot)
	}
}

func TestWebSocketCatchupAndLive(t *testing.T) {
	conn, router := syncFixture(t)
	store := mtsync.New(conn)
	_, _, base := setupIssue(t, router)
	var setting string
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM settings WHERE key = 'max_running'`).Scan(&setting); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(t.Context(), func(tx *sql.Tx) (bool, error) {
		for range mtsync.PageSize + 1 {
			if _, err := mtsync.Record(t.Context(), tx, "settings", setting, "put", "", ""); err != nil {
				return false, err
			}
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(router)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, fmt.Sprintf("ws%s/api/sync/ws?since=%d", strings.TrimPrefix(srv.URL, "http"), base), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	read := func(ctx context.Context, seq int64) {
		t.Helper()
		var message struct {
			Type string `json:"t"`
			mtsync.Change
		}
		if err := wsjson.Read(ctx, ws, &message); err != nil || message.Type != "change" || message.Seq != seq || message.Entity != "settings" || message.ID != setting {
			t.Fatalf("WebSocket seq %d: %+v, %v", seq, message, err)
		}
	}
	set := func(n int) int64 {
		t.Helper()
		r := send(t, router, request(t, "setting.set", map[string]any{"key": "max_running", "value": n}))[0]
		expectOK(t, r)
		return r.Seq
	}
	first := set(3)
	if first != base+mtsync.PageSize+2 {
		t.Fatalf("unexpected live seq %d", first)
	}
	for seq := base + 1; seq <= first; seq++ {
		read(ctx, seq)
	}
	liveCtx, liveCancel := context.WithTimeout(ctx, time.Second)
	defer liveCancel()
	read(liveCtx, set(4))
}

func BenchmarkBootstrap(b *testing.B) {
	conn, router := syncFixture(b)
	project, _, _ := setupIssue(b, router)
	_, err := conn.ExecContext(b.Context(), `WITH RECURSIVE n(i) AS (VALUES (2) UNION ALL SELECT i+1 FROM n WHERE i<2000)
		INSERT INTO issues (id, project_id, number, title, description, reviewer_id, created_by)
		SELECT printf('01938240-6c00-7000-8000-%012x', i+2000), ?, i, 'Fake issue ' || i, ?, ?, ? FROM n`,
		project, strings.Repeat("Description. ", 20), mutate.SeedActorID, mutate.SeedActorID)
	if err != nil {
		b.Fatal(err)
	}
	_, err = conn.ExecContext(b.Context(), `WITH RECURSIVE n(i) AS (VALUES (1) UNION ALL SELECT i+1 FROM n WHERE i<5)
		INSERT INTO comments (id, issue_id, author_id, body)
		SELECT printf('01938240-6c00-7000-8000-%012x', (ROW_NUMBER() OVER ())+10000), issues.id, ?, ? FROM issues CROSS JOIN n`,
		mutate.SeedActorID, strings.Repeat("Fake comment. ", 10))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/api/sync/bootstrap", nil)
		rec := httptest.NewRecorder()
		start := time.Now()
		router.ServeHTTP(rec, req)
		if elapsed := time.Since(start); elapsed > time.Second {
			b.Fatalf("bootstrap request took %v", elapsed)
		}
		if rec.Code != http.StatusOK {
			b.Fatalf("bootstrap HTTP %d", rec.Code)
		}
		b.StopTimer()
		var snapshot mtsync.Snapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &snapshot); err != nil {
			b.Fatal(err)
		}
		if len(snapshot.Rows["issues"]) != 2000 || len(snapshot.Rows["comments"]) != 10000 {
			b.Fatal("unexpected bootstrap row counts")
		}
		b.SetBytes(int64(rec.Body.Len()))
		b.StartTimer()
	}
}
