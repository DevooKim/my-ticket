package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"my-ticket/server/internal/runner"
)

// A runner from before 0.4.0 handles `cleanup` by deleting the branch, merged
// or not. The cleanup a closed issue owes for a canceled run must reach a
// runner only as `cleanup_closed`, which such a runner ignores.
func TestClosedIssueCleanupIsNotAnOldCleanup(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	stop := f.startRunner([]string{"claude"}, nil)
	issue := newID(t)
	f.mutate("issue.create", map[string]any{"id": issue, "project_id": f.project, "title": "닫힘", "status": "todo", "assignee_id": seedBotID})
	run := f.waitState(issue, "running")
	f.mutate("run.cancel", map[string]any{"id": run.ID})
	f.waitState(issue, "canceled")
	stop()
	f.mutate("issue.update", map[string]any{"id": issue, "patch": map[string]any{"status": "canceled"}})

	// An old runner connects in its place.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.server.URL, "http")+"/api/runner/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + f.token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	hello, _ := json.Marshal(runner.Message{T: runner.TypeHello, Name: "old", Tool: "fake", ADEs: []string{"claude"}, Version: "0.3.0"})
	if err := ws.Write(ctx, websocket.MessageText, hello); err != nil {
		t.Fatal(err)
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("no closed cleanup arrived: %v", err)
		}
		var msg runner.Message
		if err := json.Unmarshal(data, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Run != run.ID {
			continue
		}
		switch msg.T {
		case runner.TypeCleanup:
			t.Fatalf("closed issue cleanup sent as %q", msg.T)
		case runner.TypeCleanupClosed:
			if msg.State != "canceled" {
				t.Fatalf("closed cleanup state %q", msg.State)
			}
			return
		}
	}
}
