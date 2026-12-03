package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-ticket/server/internal/runner"
)

const botListRows = `{"rows":{
 "actors":[{"id":"a","name":"open-pi","deleted_at":null},{"id":"b","name":"fixed-pi","deleted_at":null},{"id":"c","name":"agy-bot","deleted_at":null},{"id":"d","name":"codex-bot","deleted_at":null}],
 "bots":[
  {"actor_id":"a","ade":"pi","model":null,"effort":null,"enabled":true,"role":"worker","scope":"commit","deleted_at":null},
  {"actor_id":"b","ade":"pi","model":"acme/fast-1","effort":"high","role":"worker","scope":"commit","deleted_at":null},
  {"actor_id":"c","ade":"agy","model":"","effort":"","enabled":false,"role":"worker","scope":"commit","deleted_at":null},
  {"actor_id":"d","ade":"codex","model":"","effort":"","role":"worker","scope":"commit","deleted_at":null}],
 "runners":[
  {"id":"r1","deleted_at":null,"models":"[{\"ade\":\"pi\",\"models\":[{\"id\":\"acme/fast-1\"},{\"id\":\"acme/slow-1\"}],\"efforts\":[\"low\",\"high\"]},{\"ade\":\"agy\",\"models\":[{\"id\":\"gemini-4-neon-high\"}],\"efforts\":[]}]"},
  {"id":"r2","deleted_at":null,"models":"[{\"ade\":\"pi\",\"models\":[{\"id\":\"acme/slow-1\"},{\"id\":\"other/big\"}],\"efforts\":[\"high\",\"max\"]},{\"ade\":\"codex\",\"models\":[],\"efforts\":[],\"error\":\"codex debug models: exit status 1\"}]"},
  {"id":"r3","deleted_at":"2026-12-01T00:00:00Z","models":"[{\"ade\":\"pi\",\"models\":[{\"id\":\"gone/one\"}],\"efforts\":[]}]"}]}}`

func TestBotListShowsWhatEachADECanRun(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sync/bootstrap" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, botListRows)
	}))
	defer server.Close()
	var out bytes.Buffer
	c := &cli{in: strings.NewReader(""), out: &out, errout: &bytes.Buffer{}, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.toml")}
	ctx := context.Background()
	if err := c.run(ctx, []string{"login", "--url", server.URL, "--token", "t"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := c.run(ctx, []string{"bot", "list"}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"open-pi  ADE: pi  model: -  effort: -  autonomous: true",
		"  models: acme/fast-1, acme/slow-1, other/big\n  efforts: low, high, max\n",
		"fixed-pi  ADE: pi  model: acme/fast-1  effort: high  autonomous: false",
		"agy-bot  ADE: agy  model: -  effort: -",
		"  models: gemini-4-neon-high\n",
		"  models: not detected (codex debug models: exit status 1)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in:\n%s", want, text)
		}
	}
	for _, bad := range []string{"<nil>", "gone/one"} {
		if strings.Contains(text, bad) {
			t.Fatalf("found %q in:\n%s", bad, text)
		}
	}
	// Only the bot that was switched off says so; one with no flag counts as on.
	for name, want := range map[string]string{"open-pi": "enabled: true", "fixed-pi": "enabled: true", "agy-bot": "enabled: false"} {
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, name+"  ") && !strings.HasSuffix(line, want) {
				t.Fatalf("%s line should end with %q: %s", name, want, line)
			}
		}
	}
	// A bot with a fixed model and effort has nothing left to choose; agy takes no effort.
	if strings.Count(text, "  models:") != 3 || strings.Count(text, "  efforts:") != 1 {
		t.Fatalf("choices listed for the wrong bots:\n%s", text)
	}

	out.Reset()
	if err := c.run(ctx, []string{"bot", "list", "--json"}); err != nil {
		t.Fatal(err)
	}
	var bots []struct {
		Name             string   `json:"name"`
		Enabled          *bool    `json:"enabled"`
		AvailableModels  []string `json:"available_models"`
		AvailableEfforts []string `json:"available_efforts"`
	}
	if err := json.Unmarshal(out.Bytes(), &bots); err != nil || len(bots) != 4 {
		t.Fatalf("json %v: %s", err, out.String())
	}
	if bots[2].Enabled == nil || *bots[2].Enabled {
		t.Fatalf("json enabled %+v", bots)
	}
	if len(bots[0].AvailableModels) != 3 || len(bots[1].AvailableModels) != 0 || len(bots[1].AvailableEfforts) != 0 {
		t.Fatalf("json choices %+v", bots)
	}
}

const placedBotRows = `{"rows":{
 "actors":[{"id":"a","name":"claude-opus","deleted_at":null},{"id":"b","name":"orchestrator","deleted_at":null},{"id":"c","name":"server-pi","deleted_at":null}],
 "bots":[
  {"actor_id":"a","ade":"pi","model":null,"effort":"high","role":"worker","scope":"commit","runner_id":"r1","deleted_at":null},
  {"actor_id":"b","ade":"claude","model":"opus","effort":null,"role":"orchestrator","scope":"commit","runner_id":"r1","deleted_at":null},
  {"actor_id":"c","ade":"pi","model":null,"effort":"high","role":"worker","scope":"commit","runner_id":"r2","deleted_at":null}],
 "runners":[
  {"id":"r1","name":"mac","deleted_at":null,"models":"[{\"ade\":\"pi\",\"models\":[{\"id\":\"acme/mac-only\"}],\"efforts\":[]}]"},
  {"id":"r2","name":"home","deleted_at":null,"models":"[{\"ade\":\"pi\",\"models\":[{\"id\":\"acme/home-only\"}],\"efforts\":[]}]"}],
 "runs":[{"id":"0193a000-0000-7000-8000-000000000001","runner_id":"r1","bot_id":"b"}]}}`

func TestBotListNamesEachBotsRunner(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sync/bootstrap" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, placedBotRows)
	}))
	defer server.Close()
	c, out := runnerCLI(t, server)
	ctx := context.Background()
	if err := c.run(ctx, []string{"login", "--url", server.URL, "--token", "t"}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	out.Reset()
	if err := c.run(ctx, []string{"bot", "list"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"claude-opus  ADE: pi  model: -  effort: high  autonomous: true  role: worker  scope: commit  runner: mac  enabled: true\n  models: acme/mac-only\n",
		"server-pi  ADE: pi  model: -  effort: high  autonomous: true  role: worker  scope: commit  runner: home  enabled: true\n  models: acme/home-only\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, out.String())
		}
	}

	// From the orchestrator's worktree only the bots on its runner are listed.
	state := runner.State{Dir: c.stateDir}
	worktree := state.Worktree("TEST-1")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(runner.RunFile{Run: "0193a000-0000-7000-8000-000000000001", Issue: "TEST-1", URL: server.URL, Token: "run-token", Worktree: worktree}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(worktree)
	out.Reset()
	if err := c.run(ctx, []string{"bot", "list", "--json"}); err != nil {
		t.Fatal(err)
	}
	var bots []struct{ Name, Runner string }
	if err := json.Unmarshal(out.Bytes(), &bots); err != nil {
		t.Fatal(err)
	}
	if len(bots) != 2 || bots[0].Name != "claude-opus" || bots[1].Name != "orchestrator" || bots[0].Runner != "mac" {
		t.Fatalf("bots from the orchestrator's run: %+v", bots)
	}
}
