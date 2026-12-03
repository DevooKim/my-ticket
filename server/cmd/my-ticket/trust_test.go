package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-ticket/server/internal/mutate"
	"my-ticket/server/internal/trust"
)

// trustFiles points the fixture's runner at temporary ADE settings files.
func (f *runnerFixture) trustFiles() (claude, codex string) {
	f.t.Helper()
	dir := f.t.TempDir()
	claude, codex = filepath.Join(dir, ".claude.json"), filepath.Join(dir, "config.toml")
	if err := os.WriteFile(claude, []byte("{\n  \"theme\": \"dark\",\n  \"projects\": {}\n}\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(codex, []byte("model = \"gpt\"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	f.trust = trust.Files{Claude: claude, Codex: codex}
	return claude, codex
}

type repoTrust struct {
	request sql.NullString
	results []trust.Result
	at      sql.NullString
}

func (f *runnerFixture) repoTrust(repo string) repoTrust {
	f.t.Helper()
	var out repoTrust
	var results sql.NullString
	if err := f.conn.QueryRow(`SELECT trust_request, trust, trust_at FROM project_repos WHERE id = ?`, repo).Scan(&out.request, &results, &out.at); err != nil {
		f.t.Fatal(err)
	}
	if results.Valid {
		if err := json.Unmarshal([]byte(results.String), &out.results); err != nil {
			f.t.Fatal(err)
		}
	}
	return out
}

// waitTrust waits until the runner answered the repository's trust request.
func (f *runnerFixture) waitTrust(repo string) []trust.Result {
	f.t.Helper()
	var got repoTrust
	eventually(f.t, func() bool { got = f.repoTrust(repo); return !got.request.Valid && got.at.Valid }, func() string {
		return "trust request not answered"
	})
	return got.results
}

func TestRepositoryTrustIsRegisteredByTheRunner(t *testing.T) {
	f := newRunnerFixture(t, "review")
	claude, codex := f.trustFiles()
	path := gitRepo(t)
	root, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	repo := newID(t)
	// Asked while no runner is connected: the request waits for one.
	f.mutate("project.repo.set", map[string]any{"id": repo, "project_id": f.project, "runner_id": f.runnerID, "path": path, "trust": true})
	if got := f.repoTrust(repo); !got.request.Valid || got.results != nil {
		t.Fatalf("pending trust = %+v", got)
	}
	f.startRunner([]string{"claude", "pi", "agy", "codex"}, nil)
	want := []trust.Result{{ADE: "claude", Result: trust.Registered}, {ADE: "agy", Result: trust.Unsupported}, {ADE: "codex", Result: trust.Registered}}
	if got := f.waitTrust(repo); !slices.Equal(got, want) {
		t.Fatalf("results = %+v, want %+v", got, want)
	}
	var config struct {
		Projects map[string]map[string]any `json:"projects"`
	}
	data, err := os.ReadFile(claude)
	if err != nil || json.Unmarshal(data, &config) != nil || config.Projects[root]["hasTrustDialogAccepted"] != true {
		t.Fatalf("claude settings = %s %v", data, err)
	}
	if toml, _ := os.ReadFile(codex); !strings.Contains(string(toml), "[projects.\""+root+"\"]\ntrust_level = \"trusted\"\n") {
		t.Fatalf("codex settings = %s", toml)
	}

	// Pressing the button again leaves trusted files as they are.
	before, _ := os.Stat(claude)
	f.mutate("project.repo.trust", map[string]any{"id": repo})
	want = []trust.Result{{ADE: "claude", Result: trust.Trusted}, {ADE: "agy", Result: trust.Unsupported}, {ADE: "codex", Result: trust.Trusted}}
	if got := f.waitTrust(repo); !slices.Equal(got, want) {
		t.Fatalf("results again = %+v, want %+v", got, want)
	}
	if after, _ := os.Stat(claude); !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("claude settings rewritten for a trusted repository")
	}

	// Saving the same path keeps the results; a new path drops them.
	f.mutate("project.repo.set", map[string]any{"id": newID(t), "project_id": f.project, "runner_id": f.runnerID, "path": path})
	if got := f.repoTrust(repo); got.request.Valid || got.results == nil {
		t.Fatalf("same path trust = %+v", got)
	}
	f.mutate("project.repo.set", map[string]any{"id": newID(t), "project_id": f.project, "runner_id": f.runnerID, "path": gitRepo(t)})
	if got := f.repoTrust(repo); got.request.Valid || got.results != nil || got.at.Valid {
		t.Fatalf("new path trust = %+v", got)
	}

	// A late answer to a replaced request changes nothing.
	f.mutate("project.repo.set", map[string]any{"id": newID(t), "project_id": f.project, "runner_id": f.runnerID, "path": path, "trust": true})
	f.waitTrust(repo)
	if err := mutate.New(f.store).RunnerTrust(t.Context(), f.runnerID, newID(t), []trust.Result{{ADE: "claude", Result: trust.Failed, Reason: "x"}}); err != nil {
		t.Fatal(err)
	}
	if got := f.repoTrust(repo); slices.ContainsFunc(got.results, func(r trust.Result) bool { return r.Result == trust.Failed }) {
		t.Fatalf("late answer stored: %+v", got)
	}
	if err := mutate.New(f.store).RunnerTrust(t.Context(), f.runnerID, newID(t), []trust.Result{{ADE: "vim", Result: trust.Registered}}); !mutate.IsRejected(err) {
		t.Fatalf("unknown ADE accepted: %v", err)
	}
}

func TestRepositoryTrustFailureIsShown(t *testing.T) {
	f := newRunnerFixture(t, "review")
	claude, _ := f.trustFiles()
	if err := os.WriteFile(claude, []byte(`{"projects": `), 0o600); err != nil {
		t.Fatal(err)
	}
	f.startRunner([]string{"claude"}, nil)
	repo := newID(t)
	f.mutate("project.repo.set", map[string]any{"id": repo, "project_id": f.project, "runner_id": f.runnerID, "path": gitRepo(t), "trust": true})
	want := []trust.Result{{ADE: "claude", Result: trust.Failed, Reason: trust.ReasonShape}}
	if got := f.waitTrust(repo); !slices.Equal(got, want) {
		t.Fatalf("results = %+v, want %+v", got, want)
	}
	if data, _ := os.ReadFile(claude); string(data) != `{"projects": ` {
		t.Fatalf("broken settings touched: %s", data)
	}
}

// Trusting a folder lets agents run there without the dialog, so only the
// person may ask for it: bot API tokens and run tokens are refused.
func TestBotCannotAskForRepositoryTrust(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.trustFiles()
	f.startRunner([]string{"claude"}, nil)
	f.setRepo(gitRepo(t))
	_, _, runToken := f.agentRun()
	var repo string
	if err := f.conn.QueryRow(`SELECT id FROM project_repos WHERE project_id = ?`, f.project).Scan(&repo); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{f.botToken(), runToken} {
		for _, tc := range []struct {
			name string
			args map[string]any
		}{
			{"project.repo.trust", map[string]any{"id": repo}},
			{"project.repo.set", map[string]any{"id": newID(t), "project_id": f.project, "runner_id": f.runnerID, "path": gitRepo(t), "trust": true}},
		} {
			if res := f.mutateAs(token, tc.name, tc.args); res.OK {
				t.Errorf("bot %s: %+v", tc.name, res)
			}
		}
	}
	if got := f.repoTrust(repo); got.request.Valid || got.at.Valid {
		t.Fatalf("trust requested by a bot: %+v", got)
	}
}
