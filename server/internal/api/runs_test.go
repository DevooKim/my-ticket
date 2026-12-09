package api

import (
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

	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

const seedBot = "01938240-6c00-7000-8000-000000000002"

func change(t *testing.T, router http.Handler, name string, args map[string]any) {
	t.Helper()
	expectOK(t, send(t, router, request(t, name, args))...)
}

func patch(t *testing.T, router http.Handler, kind, id string, values map[string]any) {
	t.Helper()
	change(t, router, kind+".update", map[string]any{"id": id, "patch": values})
}

func newRunIssue(t *testing.T, router http.Handler, project string) string {
	t.Helper()
	issue := id(t)
	change(t, router, "issue.create", map[string]any{
		"id": issue, "project_id": project, "title": "Run issue", "status": "todo", "assignee_id": seedBot,
	})
	return issue
}

func runFor(t *testing.T, conn *sql.DB, issue string, count int) db.Run {
	t.Helper()
	var actual int
	if err := conn.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM runs WHERE issue_id = ?`, issue).Scan(&actual); err != nil || actual != count {
		t.Fatalf("issue %s run count = %d, want %d: %v", issue, actual, count, err)
	}
	if count == 0 {
		return db.Run{}
	}
	var runID string
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM runs WHERE issue_id = ? ORDER BY attempt DESC LIMIT 1`, issue).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	run, err := db.New(conn).GetRun(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestRunStartRules(t *testing.T) {
	for _, reason := range []string{"human", "disabled", "backlog", "blocked", "open"} {
		t.Run(reason, func(t *testing.T) {
			conn, router := syncFixture(t)
			project, issue, _ := setupIssue(t, router)
			values := map[string]any{"status": "todo", "assignee_id": seedBot}
			want := 0
			switch reason {
			case "human":
				values["assignee_id"] = mutate.SeedActorID
			case "disabled":
				patch(t, router, "bot", seedBot, map[string]any{"enabled": false})
			case "backlog":
				delete(values, "status")
			case "blocked":
				blocker := id(t)
				change(t, router, "issue.create", map[string]any{"id": blocker, "project_id": project, "title": "Blocker", "status": "canceled"})
				link := id(t)
				change(t, router, "relation.create", map[string]any{"id": link, "issue_id": blocker, "other_id": issue, "type": "blocks"})
				patch(t, router, "issue", issue, values)
				runFor(t, conn, issue, 0)
				patch(t, router, "issue", blocker, map[string]any{"status": "done"})
				if run := runFor(t, conn, issue, 1); run.State != "starting" {
					t.Fatalf("unblocked run: %+v", run)
				}
				return
			case "open":
				patch(t, router, "issue", issue, values)
				want = 1
				values = map[string]any{"title": "Updated with open run"}
			}
			patch(t, router, "issue", issue, values)
			runFor(t, conn, issue, want)
			if reason == "disabled" {
				patch(t, router, "bot", seedBot, map[string]any{"enabled": true})
				runFor(t, conn, issue, 1)
			}
		})
	}
}

func TestRunQueuePersistsAndPromotesFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.sqlite")
	open := func() (*sql.DB, *mutate.Service, *chi.Mux) {
		t.Helper()
		conn, err := db.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		store := mtsync.New(conn)
		service := mutate.New(store)
		if err := service.ResumeQueue(t.Context()); err != nil {
			t.Fatal(err)
		}
		router := chi.NewRouter()
		router.Use(asFirstAccount)
		RegisterSync(router, Register(router, testBuild), store, mutate.New(store))
		return conn, service, router
	}
	conn, _, router := open()
	project, _, _ := setupIssue(t, router)
	change(t, router, "run_setting.set", map[string]any{"project_id": project, "patch": map[string]any{"finish": "merge"}})
	issues := make([]string, 4)
	for i := range issues {
		issues[i] = newRunIssue(t, router, project)
	}
	check := func(conn *sql.DB, states ...string) {
		t.Helper()
		for i, want := range states {
			if run := runFor(t, conn, issues[i], 1); run.State != want {
				t.Fatalf("run %d = %s, want %s", i+1, run.State, want)
			}
		}
	}
	check(conn, "starting", "starting", "queued", "queued")
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	conn, service, router := open()
	check(conn, "starting", "starting", "queued", "queued")
	first := runFor(t, conn, issues[0], 1).ID
	for _, state := range []string{"running", "finishing", "succeeded"} {
		if err := service.TransitionRun(t.Context(), first, state); err != nil {
			t.Fatal(err)
		}
	}
	check(conn, "succeeded", "starting", "starting", "queued")
	patch(t, router, "issue", issues[1], map[string]any{"status": "backlog"})
	check(conn, "succeeded", "canceled", "starting", "starting")
}

func TestRunCanceledOnIssueChange(t *testing.T) {
	for _, values := range []map[string]any{
		{"status": "backlog"}, {"status": "canceled"}, {"assignee_id": mutate.SeedActorID},
	} {
		t.Run(fmt.Sprint(values), func(t *testing.T) {
			conn, router := syncFixture(t)
			project, _, _ := setupIssue(t, router)
			issue := newRunIssue(t, router, project)
			patch(t, router, "issue", issue, values)
			if run := runFor(t, conn, issue, 1); run.State != "canceled" || !run.EndedAt.Valid {
				t.Fatalf("run not canceled: %+v", run)
			}
		})
	}
}

func TestRunWaitReleasesSlot(t *testing.T) {
	conn, router := syncFixture(t)
	project, _, _ := setupIssue(t, router)
	change(t, router, "setting.set", map[string]any{"key": "max_running", "value": 1})
	first := runFor(t, conn, newRunIssue(t, router, project), 1).ID
	second := runFor(t, conn, newRunIssue(t, router, project), 1).ID
	service := mutate.New(mtsync.New(conn))
	move := func(state string, valid bool) {
		t.Helper()
		if err := service.TransitionRun(t.Context(), first, state); (err == nil) != valid {
			t.Fatalf("transition to %s: %v", state, err)
		}
	}
	move("running", true)
	move("finishing", false) // A review project must enter reviewing first.
	move("waiting_children", true)
	move("running", false) // The next run got the free slot.
	change(t, router, "run.cancel", map[string]any{"id": second})
	move("running", true)
	move("reviewing", true)
	move("finishing", true)
	move("succeeded", true)
	move("canceled", false)
}

func TestRunAssignmentOptions(t *testing.T) {
	for _, tc := range []struct {
		name, botModel, botEffort, assignModel, assignEffort, wantModel, wantEffort string
	}{
		{"fixed", "fixed", "high", "", "", "fixed", "high"},
		{"autonomous selected", "", "", "picked", "low", "picked", "low"},
		{"autonomous default", "", "", "", "", "", ""},
		{"per field", "fixed", "", "", "low", "fixed", "low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, router := syncFixture(t)
			_, issue, _ := setupIssue(t, router)
			bot := id(t)
			change(t, router, "bot.create", map[string]any{
				"id": bot, "name": "Fake bot", "ade": "pi", "model": tc.botModel, "effort": tc.botEffort, "role": "worker", "scope": "commit",
			})
			values := map[string]any{"status": "todo", "assignee_id": bot}
			for key, fixed := range map[string]string{"assign_model": tc.botModel, "assign_effort": tc.botEffort} {
				if fixed == "" {
					continue
				}
				values[key] = "override"
				r := send(t, router, request(t, "issue.update", map[string]any{"id": issue, "patch": values}))[0]
				if r.OK || r.Error == "" {
					t.Fatalf("fixed %s override was accepted: %+v", key, r)
				}
				delete(values, key)
				runFor(t, conn, issue, 0)
			}
			if tc.assignModel != "" {
				values["assign_model"] = tc.assignModel
			}
			if tc.assignEffort != "" {
				values["assign_effort"] = tc.assignEffort
			}
			patch(t, router, "issue", issue, values)
			run := runFor(t, conn, issue, 1)
			if run.BotID != bot || run.Ade != "pi" || run.Model.String != tc.wantModel || run.Effort.String != tc.wantEffort ||
				run.Model.Valid != (tc.wantModel != "") || run.Effort.Valid != (tc.wantEffort != "") {
				t.Fatalf("incorrect assignment snapshot: %+v", run)
			}
			patch(t, router, "bot", bot, map[string]any{"name": "Renamed", "ade": "claude"})
			if run := runFor(t, conn, issue, 1); run.Ade != "pi" {
				t.Fatalf("bot update rewrote run snapshot: %+v", run)
			}
		})
	}
}

func TestRunEventsHistoryAndWatch(t *testing.T) {
	conn, router := syncFixture(t)
	project, _, _ := setupIssue(t, router)
	first := runFor(t, conn, newRunIssue(t, router, project), 1).ID
	second := runFor(t, conn, newRunIssue(t, router, project), 1).ID
	service := mutate.New(mtsync.New(conn))
	for _, run := range []string{first, second} {
		if err := service.TransitionRun(t.Context(), run, "succeeded"); err == nil {
			t.Fatal("starting → succeeded accepted")
		}
		if err := service.TransitionRun(t.Context(), run, "running"); err != nil {
			t.Fatal(err)
		}
		for _, body := range []string{"historical", "last seen"} {
			if err := service.AppendRunEvent(t.Context(), run, "action", body); err != nil {
				t.Fatal(err)
			}
		}
		// Only an mt ask can be answered from the web.
		if err := service.AgentAsk(t.Context(), run, "question"); err != nil {
			t.Fatal(err)
		}
	}
	var history mtsync.RunEventPage
	jsonCall(t, router, http.MethodGet, fmt.Sprintf("/api/runs/%s/events?after=1", first), nil, &history)
	if len(history.Events) != 2 || history.Events[0].RunID != first || history.Events[0].N != 2 || history.Events[0].Body != "last seen" {
		t.Fatalf("incorrect history: %+v", history)
	}
	var snapshot mtsync.Snapshot
	jsonCall(t, router, http.MethodGet, "/api/sync/bootstrap", nil, &snapshot)
	if _, ok := snapshot.Rows["run_events"]; ok {
		t.Fatal("run events should not appear in bootstrap")
	}

	srv := httptest.NewServer(router)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, fmt.Sprintf("ws%s/api/sync/ws?since=%d", strings.TrimPrefix(srv.URL, "http"), snapshot.Seq), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := wsjson.Write(ctx, ws, map[string]any{"t": "watch", "run": first, "after": 3}); err != nil {
		t.Fatal(err)
	}
	answer := request(t, "run.answer", map[string]any{"id": first, "body": "watched answer"})
	other := send(t, router, request(t, "run.answer", map[string]any{"id": second, "body": "unwatched answer"}))[0]
	results := send(t, router, answer, answer)
	// An answer closes the question in the inbox, so it is a synced change.
	if !other.OK || !results[0].OK || results[0].Seq == 0 || results[1] != results[0] {
		t.Fatalf("invalid answer results: %+v %+v", other, results)
	}
	type message struct {
		T      string          `json:"t"`
		Run    string          `json:"run"`
		ID     string          `json:"id"`
		N      int64           `json:"n"`
		Type   string          `json:"type"`
		Body   string          `json:"body"`
		Entity string          `json:"entity"`
		Seq    int64           `json:"seq"`
		Row    json.RawMessage `json:"row"`
	}
	// Both answers close their questions in the inbox; the watched answer arrives as a run event.
	var notices, events int
	for notices < 2 || events < 1 {
		var event message
		if err := wsjson.Read(ctx, ws, &event); err != nil {
			t.Fatal(err)
		}
		switch {
		case event.T == "ping":
		case event.T == "change" && event.Entity == "notices" && strings.Contains(string(event.Row), `"resolved_at":"`):
			notices++
		case event.T == "run_event" && event.Run == first && event.ID != "" && event.N == 4 && event.Type == "answer" && event.Body == "watched answer":
			events++
		default:
			t.Fatalf("unexpected message: %+v", event)
		}
	}
	change(t, router, "run.cancel", map[string]any{"id": first})
	var canceled struct {
		T string `json:"t"`
		mtsync.Change
	}
	if err := wsjson.Read(ctx, ws, &canceled); err != nil || canceled.T != "change" || canceled.Entity != "runs" || canceled.ID != first || canceled.Seq != snapshot.Seq+3 {
		t.Fatalf("incorrect sync after run event: %+v, %v", canceled, err)
	}
}

func TestRunScreenIsRelayedToItsWatchers(t *testing.T) {
	conn, router, store := syncFixtureStore(t)
	project, _, _ := setupIssue(t, router)
	watched := runFor(t, conn, newRunIssue(t, router, project), 1).ID
	other := runFor(t, conn, newRunIssue(t, router, project), 1).ID
	if err := store.SetScreen(watched, strings.Repeat("x", mtsync.MaxScreen+1)); err == nil {
		t.Fatal("accepted a screen over the cap")
	}
	if err := store.SetScreen(watched, "before"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(router)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/sync/ws?since=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	next := func() (string, string) {
		for {
			var msg struct{ T, Run, Body string }
			if err := wsjson.Read(ctx, ws, &msg); err != nil {
				t.Fatal(err)
			}
			if msg.T == "screen" {
				return msg.Run, msg.Body
			}
		}
	}
	if err := wsjson.Write(ctx, ws, map[string]any{"t": "watch", "run": watched}); err != nil {
		t.Fatal(err)
	}
	// A new viewer gets the latest snapshot; a run nobody watches sends nothing.
	if run, body := next(); run != watched || body != "before" {
		t.Fatalf("first screen %s %q", run, body)
	}
	for _, step := range []struct{ run, body, want string }{{other, "hidden", ""}, {watched, "after", "after"}, {watched, "", ""}} {
		if err := store.SetScreen(step.run, step.body); err != nil {
			t.Fatal(err)
		}
		if step.run == other {
			continue
		}
		if run, body := next(); run != watched || body != step.want {
			t.Fatalf("screen %s %q, want %q", run, body, step.want)
		}
	}
}

// A run that failed, even before it started, waits for 재실행 (SPEC §2.2, §8.2).
func TestFailedRunWaitsForRetry(t *testing.T) {
	conn, router := syncFixture(t)
	project, _, _ := setupIssue(t, router)
	issue := newRunIssue(t, router, project)
	first := runFor(t, conn, issue, 1)
	service := mutate.New(mtsync.New(conn))
	if err := service.FailRun(t.Context(), first.ID, mutate.ReasonNoRepo); err != nil {
		t.Fatal(err)
	}
	patch(t, router, "issue", issue, map[string]any{"title": "Edited after the failure"})
	patch(t, router, "issue", issue, map[string]any{"status": "backlog"})
	patch(t, router, "issue", issue, map[string]any{"status": "todo"})
	runFor(t, conn, issue, 1)

	for _, tc := range []struct {
		name, run, want string
	}{
		{"unknown run", id(t), "run not found"},
		{"not failed", runFor(t, conn, newRunIssue(t, router, project), 1).ID, "only the latest failed run can be retried"},
	} {
		results := send(t, router, request(t, "run.retry", map[string]any{"id": tc.run}))
		if results[0].OK || results[0].Error != tc.want {
			t.Fatalf("%s: %+v", tc.name, results[0])
		}
	}
	change(t, router, "run.retry", map[string]any{"id": first.ID})
	if run := runFor(t, conn, issue, 2); run.Attempt != 2 || run.State != "starting" {
		t.Fatalf("retried run %+v", run)
	}
	openNotices := func() int {
		var open int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM notices WHERE issue_id = ? AND resolved_at IS NULL`, issue).Scan(&open); err != nil {
			t.Fatal(err)
		}
		return open
	}
	if open := openNotices(); open != 0 {
		t.Fatalf("open notices after retry: %d", open)
	}
	// Closing the issue answers a failure too.
	if err := service.FailRun(t.Context(), runFor(t, conn, issue, 2).ID, mutate.ReasonNoRepo); err != nil {
		t.Fatal(err)
	}
	if open := openNotices(); open != 1 {
		t.Fatalf("open notices after the second failure: %d", open)
	}
	patch(t, router, "issue", issue, map[string]any{"status": "canceled"})
	if open := openNotices(); open != 0 {
		t.Fatalf("open notices after canceling the issue: %d", open)
	}
}
