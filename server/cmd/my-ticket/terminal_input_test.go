package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/mutate"
)

func TestHumanTerminalInput(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, nil)
	issue := f.assign(seedBot)
	run := f.waitState(issue, "running")
	file, err := f.state.Load(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	cookie := rand.Text()
	if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO sessions (id, hash, expires_at, account_id) VALUES (?, ?, '2999-01-01T00:00:00.000Z', ?)`, newID(t), f.auth.Hash(cookie), mutate.SeedActorID); err != nil {
		t.Fatal(err)
	}
	var dialog string
	post := func(input adapter.TerminalInput, code int) {
		t.Helper()
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.server.URL+"/api/notices/"+dialog+"/terminal-input", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "mt_session", Value: cookie})
		res, err := f.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != code {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("input %+v: status %d, want %d: %s", input, res.StatusCode, code, body)
		}
	}
	down := adapter.TerminalInput{Key: "down"}
	f.tool.Emit(run.Terminal.String, adapter.Event{Kind: adapter.Blocked, Detail: "> No\n  Yes"})
	f.waitState(issue, "waiting")
	if err := f.conn.QueryRowContext(t.Context(), `SELECT id FROM notices WHERE run_id = ? AND in_terminal`, run.ID).Scan(&dialog); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		token string
		code  int
	}{
		{f.botToken(), http.StatusForbidden},
		{file.Token, http.StatusForbidden},
		{f.human, http.StatusForbidden},
		{f.token, http.StatusUnauthorized},
	} {
		f.call(http.MethodPost, "/api/notices/"+dialog+"/terminal-input", tc.token, down, nil, tc.code)
	}
	post(adapter.TerminalInput{Key: "text", Text: "one\rtwo"}, http.StatusBadRequest)
	post(down, http.StatusNoContent)
	var body, audit string
	if err := f.conn.QueryRowContext(t.Context(), `SELECT body FROM notices WHERE id = ?`, dialog).Scan(&body); err != nil || body != "터미널에서 확인 필요\n\n> down" {
		t.Fatalf("refreshed screen: %q (%v)", body, err)
	}
	if err := f.conn.QueryRowContext(t.Context(), `SELECT body FROM run_events WHERE run_id = ? AND type = 'action'`, run.ID).Scan(&audit); err != nil || audit != "나 · 터미널 입력: down" {
		t.Fatalf("audit: %q (%v)", audit, err)
	}
	f.tool.Emit(run.Terminal.String, adapter.Event{Kind: adapter.Working})
	f.waitState(issue, "running")
	var resolved bool
	if err := f.conn.QueryRowContext(t.Context(), `SELECT resolved_at IS NOT NULL FROM notices WHERE id = ?`, dialog).Scan(&resolved); err != nil || !resolved {
		t.Fatalf("dialog not resolved (%v)", err)
	}
	// Even a still-open-looking dialog must not authorize input to a running run.
	if _, err := f.conn.ExecContext(t.Context(), `UPDATE notices SET resolved_at = NULL WHERE id = ?`, dialog); err != nil {
		t.Fatal(err)
	}
	post(down, http.StatusConflict)
	// A runner-side check must also decline if the tool resumed before the hub learned about it.
	if _, err := mutate.New(f.store).ReportRun(t.Context(), f.runnerID, mutate.RunReport{Run: run.ID, State: "waiting"}); err != nil {
		t.Fatal(err)
	}
	post(down, http.StatusConflict)
}
