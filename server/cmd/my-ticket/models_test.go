package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"my-ticket/server/internal/ade"
)

// fakeADEs stands in for the commands that list models on the runner's machine.
type fakeADEs struct {
	mu      sync.Mutex
	outputs map[string]string
	asked   [][]string
}

func (a *fakeADEs) exec(_ context.Context, argv []string) ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, argv)
	out, ok := a.outputs[argv[len(argv)-1]]
	if !ok {
		return nil, errors.New("exit status 1")
	}
	return []byte(out), nil
}

func (a *fakeADEs) set(sub, out string) {
	a.mu.Lock()
	a.outputs[sub] = out
	a.mu.Unlock()
}

func (f *runnerFixture) catalogs() ([]ade.Catalog, string) {
	f.t.Helper()
	var raw string
	var at *string
	if err := f.conn.QueryRowContext(f.t.Context(), `SELECT models, models_at FROM runners WHERE id = ?`, f.runnerID).Scan(&raw, &at); err != nil {
		f.t.Fatal(err)
	}
	var list []ade.Catalog
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		f.t.Fatal(err)
	}
	if at == nil {
		return list, ""
	}
	return list, *at
}

func (f *runnerFixture) catalogOf(name string) ade.Catalog {
	list, _ := f.catalogs()
	i := slices.IndexFunc(list, func(c ade.Catalog) bool { return c.ADE == name })
	if i < 0 {
		return ade.Catalog{}
	}
	return list[i]
}

func TestRunnerReportsItsModelsAndDetectsAgain(t *testing.T) {
	f := newRunnerFixture(t, "review")
	fake := &fakeADEs{outputs: map[string]string{
		"--list-models": "provider model context\nacme fast-1 1K\n",
		// agy is left without an answer: its command fails.
	}}
	f.modelExec = fake.exec
	f.startRunner([]string{"claude", "pi", "agy"}, nil)

	eventually(f.t, func() bool { return len(f.catalogOf("pi").Models) == 1 }, func() string { return "models not reported" })
	list, at := f.catalogs()
	if at == "" || len(list) != 3 {
		t.Fatalf("stored %+v at %q", list, at)
	}
	if pi := f.catalogOf("pi"); pi.Models[0].ID != "acme/fast-1" || !slices.Contains(pi.Efforts, "high") {
		t.Fatalf("pi %+v", pi)
	}
	if agy := f.catalogOf("agy"); agy.Error == "" || len(agy.Models) != 0 {
		t.Fatalf("a failed ADE says so: %+v", agy)
	}
	if claude := f.catalogOf("claude"); !slices.Contains(claude.Efforts, "max") {
		t.Fatalf("claude %+v", claude)
	}

	// The list reaches browsers through sync.
	var snapshot struct {
		Rows map[string][]map[string]any `json:"rows"`
	}
	f.call(http.MethodGet, "/api/sync/bootstrap", f.human, nil, &snapshot)
	row := snapshot.Rows["runners"][0]
	if text, _ := row["models"].(string); !strings.Contains(text, "acme/fast-1") || row["models_at"] == nil {
		t.Fatalf("synced runner row %+v", row)
	}

	// "다시 감지" asks the runner again and answers once the new list is stored.
	fake.set("--list-models", "provider model context\nacme fast-2 1K\nacme slow-1 1K\n")
	f.call(http.MethodPost, "/api/runners/"+f.runnerID+"/detect-models", f.human, nil, nil, http.StatusNoContent)
	if got := f.catalogOf("pi").Models; len(got) != 2 || got[0].ID != "acme/fast-2" {
		t.Fatalf("after detecting again: %+v", got)
	}
	// Only the person asks, and only a connected runner can answer.
	f.call(http.MethodPost, "/api/runners/"+f.runnerID+"/detect-models", f.token, nil, nil, http.StatusUnauthorized)
}

func TestDetectingModelsNeedsAConnectedRunner(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.call(http.MethodPost, "/api/runners/"+f.runnerID+"/detect-models", f.human, nil, nil, http.StatusConflict)
	stop := f.startRunner([]string{"claude"}, nil)
	eventually(f.t, func() bool { return len(f.catalogOf("claude").Models) > 0 }, func() string { return "models not reported" })
	stop()
	// A runner that is gone leaves its last list, with the time it was found.
	if list, at := f.catalogs(); len(list) != 1 || at == "" {
		t.Fatalf("kept %+v at %q", list, at)
	}
	f.call(http.MethodPost, "/api/runners/"+f.runnerID+"/detect-models", f.human, nil, nil, http.StatusConflict)
}

// A bot that leaves the model open starts with the one picked from the list.
func TestPickedModelAndEffortReachTheRunner(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	fake := &fakeADEs{outputs: map[string]string{"--list-models": "provider model\nacme fast-1\n"}}
	f.modelExec = fake.exec
	f.startRunner([]string{"pi"}, nil)
	eventually(f.t, func() bool { return len(f.catalogOf("pi").Models) == 1 }, func() string { return "models not reported" })
	pi := f.catalogOf("pi")

	bot := newID(t)
	f.mutate("bot.create", map[string]any{"id": bot, "name": "pi-bot", "ade": "pi", "role": "worker", "scope": "commit", "instructions": "", "enabled": true})
	issue := newID(t)
	f.mutate("issue.create", map[string]any{"id": issue, "project_id": f.project, "title": "Pick", "status": "todo", "assignee_id": bot,
		"assign_model": pi.Models[0].ID, "assign_effort": pi.Efforts[3]})
	f.waitState(issue, "running")
	run := f.run(issue)
	if run.Model.String != "acme/fast-1" || run.Effort.String != "high" {
		t.Fatalf("run model %q effort %q", run.Model.String, run.Effort.String)
	}
	terminals := f.tool.Terminals()
	if len(terminals) != 1 || terminals[0].Job.ADE != "pi" || terminals[0].Job.Model != "acme/fast-1" || terminals[0].Job.Effort != "high" || terminals[0].Job.Title != "Pick" {
		t.Fatalf("terminals %+v", terminals)
	}
}
