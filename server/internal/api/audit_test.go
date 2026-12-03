package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

// A run that waits for its runner in `starting` checks the start rule again
// when a runner takes it: one that lost it goes back to the queue.
func TestStartingRunRechecksStartRule(t *testing.T) {
	for _, reason := range []string{"disabled", "blocked"} {
		t.Run(reason, func(t *testing.T) {
			conn, router := syncFixture(t)
			project := newProject(t, router, "STR")
			issue := newIssue(t, router, project, map[string]any{"status": "todo", "assignee_id": seedBot})
			if run := runFor(t, conn, issue, 1); run.State != "starting" {
				t.Fatalf("run %+v", run)
			}
			runner := id(t)
			if _, err := conn.ExecContext(t.Context(), `INSERT INTO runners (id, name, tool, ades, version, owner_id) VALUES (?, 'mac', 'herdr', 'claude', '1', ?)`, runner, mutate.SeedActorID); err != nil {
				t.Fatal(err)
			}
			patchRepo := map[string]any{"id": id(t), "project_id": project, "runner_id": runner, "path": "/repo"}
			switch reason {
			case "disabled":
				patch(t, router, "bot", seedBot, map[string]any{"enabled": false})
			case "blocked":
				blocker := newIssue(t, router, project, nil)
				change(t, router, "relation.create", map[string]any{"id": id(t), "issue_id": blocker, "other_id": issue, "type": "blocks"})
			}
			change(t, router, "project.repo.set", patchRepo)
			service := mutate.New(mtsync.New(conn))
			job, _, err := service.AssignRun(t.Context(), mutate.AssignInput{
				Run: runFor(t, conn, issue, 1).ID, Runner: runner, Tool: "herdr", TokenID: id(t), TokenHash: []byte(id(t)),
			})
			if err != nil && !mutate.IsRejected(err) {
				t.Fatal(err)
			}
			run := runFor(t, conn, issue, 1)
			if job.Run != "" || run.State != "queued" || run.RunnerID.Valid {
				t.Fatalf("%s: assigned %q, run %s on %v", reason, job.Run, run.State, run.RunnerID)
			}
			if n := liveCount(t, conn, `SELECT COUNT(*) FROM api_tokens WHERE run_id = ?`, run.ID); n != 0 {
				t.Fatalf("run token minted for a run that cannot start")
			}
		})
	}
}

// The runner finishes a run in the repository and branch it started with, so
// the issue stays in its project while a run is open.
func TestProjectMoveWaitsForOpenRun(t *testing.T) {
	conn, router := syncFixture(t)
	project, other := newProject(t, router, "MOV"), newProject(t, router, "OTH")
	issue := newIssue(t, router, project, map[string]any{"status": "todo", "assignee_id": seedBot})
	runFor(t, conn, issue, 1)
	reject(t, router, "issue.update", map[string]any{"id": issue, "patch": map[string]any{"project_id": other}},
		"cannot move an issue with an open run")
	change(t, router, "run.cancel", map[string]any{"id": runFor(t, conn, issue, 1).ID})
	patch(t, router, "issue", issue, map[string]any{"project_id": other, "status": "backlog"})
}

// Deleting the last open sub-issue wakes the bot that waits for them, like
// closing it does; deleting a finished one says nothing new.
func TestDeletingLastSubIssueWakesReviewer(t *testing.T) {
	conn, router := syncFixture(t)
	project := newProject(t, router, "DEL")
	parent := newIssue(t, router, project, map[string]any{"status": "todo", "assignee_id": seedBot})
	run := runFor(t, conn, parent, 1)
	done := newIssue(t, router, project, map[string]any{"parent_id": parent, "reviewer_id": seedBot})
	open := newIssue(t, router, project, map[string]any{"parent_id": parent, "reviewer_id": seedBot})
	patch(t, router, "issue", done, map[string]any{"status": "done"})
	news := func() int {
		return liveCount(t, conn, `SELECT COUNT(*) FROM run_news WHERE run_id = ? AND body = ?`, run.ID, brief.NewsAllDone)
	}
	if got := news(); got != 0 {
		t.Fatalf("news before delete: %d", got)
	}
	change(t, router, "issue.delete", map[string]any{"id": open})
	if got := news(); got != 1 {
		t.Fatalf("news after deleting the last open sub-issue: %d", got)
	}
	change(t, router, "issue.delete", map[string]any{"id": done})
	if got := news(); got != 1 {
		t.Fatalf("news after deleting a done sub-issue: %d", got)
	}
}

// A REST update that is refused leaves nothing behind, blockers included.
func TestV1UpdateIsAllOrNothing(t *testing.T) {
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
	newProject(t, router, "ATM")
	var first, second map[string]any
	jsonCall(t, router, http.MethodPost, "/api/v1/issues", map[string]any{"project_id": "ATM", "title": "First"}, &first)
	jsonCall(t, router, http.MethodPost, "/api/v1/issues", map[string]any{"project_id": "ATM", "title": "Second"}, &second)
	before := liveCount(t, conn, `SELECT COUNT(*) FROM changes`)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/v1/issues/ATM-2",
		bytes.NewBufferString(`{"blocked_by":["ATM-1"],"priority":99}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	if n := liveCount(t, conn, `SELECT COUNT(*) FROM relations WHERE deleted_at IS NULL`); n != 0 {
		t.Fatalf("relations kept after a refused update: %d", n)
	}
	if after := liveCount(t, conn, `SELECT COUNT(*) FROM changes`); after != before {
		t.Fatalf("changes %d -> %d", before, after)
	}
	// Blockers alone still work.
	jsonCall(t, router, http.MethodPatch, "/api/v1/issues/ATM-2", map[string]any{"blocked_by": []string{"ATM-1"}}, &second)
	if n := liveCount(t, conn, `SELECT COUNT(*) FROM relations WHERE deleted_at IS NULL`); n != 1 {
		t.Fatalf("relations %d, want 1", n)
	}
}

// A file quoted by two comments goes away with the last of them.
func TestSharedAttachmentGoesWithLastComment(t *testing.T) {
	conn, router := syncFixture(t)
	project := newProject(t, router, "ATT")
	issue := newIssue(t, router, project, nil)
	file := id(t)
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO attachments (id, issue_id, filename, mime, size) VALUES (?, ?, 'a.png', 'image/png', 1)`, file, issue); err != nil {
		t.Fatal(err)
	}
	body := "![a](/api/attachments/" + file + "/file)"
	first, second := id(t), id(t)
	change(t, router, "comment.create", map[string]any{"id": first, "issue_id": issue, "body": body})
	change(t, router, "comment.create", map[string]any{"id": second, "issue_id": issue, "body": "again " + body})
	gone := func() bool {
		return liveCount(t, conn, `SELECT COUNT(*) FROM attachments WHERE id = ? AND deleted_at IS NOT NULL`, file) == 1
	}
	change(t, router, "comment.delete", map[string]any{"id": first})
	if gone() {
		t.Fatal("file deleted while another comment quotes it")
	}
	change(t, router, "comment.delete", map[string]any{"id": second})
	if !gone() {
		t.Fatal("file kept after its last comment was deleted")
	}
}
