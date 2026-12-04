package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"my-ticket/server/internal/ade"
	"my-ticket/server/internal/runner"
	"my-ticket/server/internal/trust"
)

// workspaceServer mints a runner per login token: work-token's runner is r2.
func workspaceServer(t *testing.T) (*httptest.Server, *[]string) {
	var mu sync.Mutex
	var names []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch {
		case r.URL.Path == "/api/runners" && (auth == "work-token" || auth == "personal-token"):
			var body struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			names = append(names, body.Name)
			mu.Unlock()
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"token":"runner-%s"}`, auth)
		case r.URL.Path == "/api/runner" && auth == "runner-work-token":
			fmt.Fprint(w, `{"id":"r2","name":"mac-work","connected":true}`)
		case r.URL.Path == "/api/runner" && strings.HasPrefix(auth, "runner-"):
			fmt.Fprint(w, `{"id":"r1","name":"mac","connected":true}`)
		default:
			http.Error(w, "unauthorized", 401)
		}
	}))
	t.Cleanup(server.Close)
	return server, &names
}

func TestRunnerWorkspacesKeepTheirOwnFiles(t *testing.T) {
	server, names := workspaceServer(t)
	c, out := runnerCLI(t, server)
	c.home = t.TempDir()
	ctx := context.Background()
	if err := c.saveWorkspace("personal", config{URL: server.URL, Token: "personal-token"}); err != nil {
		t.Fatal(err)
	}
	if err := c.saveWorkspace("work", config{URL: server.URL, Token: "work-token"}); err != nil {
		t.Fatal(err)
	}
	// MT_WORKSPACE and folder rules pick other commands' workspace, not a runner's.
	t.Setenv("MT_WORKSPACE", "work")

	if err := c.run(ctx, []string{"runner", "register"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"runner", "register", "--workspace", "work"}); err != nil {
		t.Fatal(err)
	}
	if len(*names) != 2 || strings.HasSuffix((*names)[0], "-work") || !strings.HasSuffix((*names)[1], "-work") {
		t.Fatalf("runner names %q", *names)
	}
	def, err := runner.LoadConfig(c.runnerPath)
	if err != nil || def.Token != "runner-personal-token" || def.ID != "r1" {
		t.Fatalf("default runner: %+v %v", def, err)
	}
	workPath := filepath.Join(filepath.Dir(c.runnerPath), "runners", "work.toml")
	work, err := runner.LoadConfig(workPath)
	if err != nil || work.Token != "runner-work-token" || work.ID != "r2" {
		t.Fatalf("work runner: %+v %v", work, err)
	}
	if info, err := os.Stat(workPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("runners/work.toml mode: %v %v", info, err)
	}
	if err := c.run(ctx, []string{"runner", "register", "--workspace", "nope"}); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("unknown login workspace: %v", err)
	}
	if err := c.run(ctx, []string{"runner", "start", "--workspace", "Bad"}); err == nil || !strings.Contains(err.Error(), "워크스페이스 이름") {
		t.Fatalf("bad workspace name: %v", err)
	}
	if err := c.run(ctx, []string{"runner", "start", "--workspace", "home"}); err == nil || !strings.Contains(err.Error(), "mt runner register --workspace home") {
		t.Fatalf("unregistered workspace: %v", err)
	}

	// [env] written by hand survives registering again.
	work.Env = ade.Env{"CLAUDE_CONFIG_DIR": "~/.claude-work", "GH_CONFIG_DIR": "~/.config/gh-work"}
	if err := runner.SaveConfig(workPath, work); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"runner", "register", "--workspace", "work", "--url", server.URL, "--token", "runner-work-token"}); err != nil {
		t.Fatal(err)
	}
	if again, err := runner.LoadConfig(workPath); err != nil || again.Env["CLAUDE_CONFIG_DIR"] != "~/.claude-work" || len(again.Env) != 2 {
		t.Fatalf("re-registered: %+v %v", again, err)
	}

	// Status shows both runners and only the names of [env].
	if err := (runner.State{Dir: filepath.Join(c.stateDir, "runners", "work")}).Save(runner.RunFile{Run: "01938240-6c00-7000-8000-0000000000aa", Issue: "WORK-1", Worktree: "/fake/wt"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := c.run(ctx, []string{"runner", "status"}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"Workspace: default\nRunner: mac\n", "State: " + c.stateDir + "\n", "Workspace: work\nRunner: mac-work\n",
		"State: " + filepath.Join(c.stateDir, "runners", "work") + "\n", "Env: CLAUDE_CONFIG_DIR, GH_CONFIG_DIR\n", "WORK-1"} {
		if !strings.Contains(text, want) {
			t.Fatalf("status lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "claude-work") || strings.Count(text, "WORK-1") != 1 {
		t.Fatalf("status shows an [env] value or a run twice:\n%s", text)
	}
	out.Reset()
	if err := c.run(ctx, []string{"runner", "status", "--json"}); err != nil {
		t.Fatal(err)
	}
	var status struct {
		Name       string   `json:"name"`
		Workspace  string   `json:"workspace"`
		Workspaces []string `json:"workspaces"`
		Env        []string `json:"env"`
	}
	if err := json.Unmarshal(out.Bytes(), &status); err != nil || status.Name != "mac" || status.Workspace != "default" || !slices.Equal(status.Workspaces, []string{"default", "work"}) {
		t.Fatalf("status json %s %v", out.String(), err)
	}
	out.Reset()
	if err := c.run(ctx, []string{"runner", "status", "--workspace", "work", "--json"}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &status); err != nil || status.Name != "mac-work" || !slices.Equal(status.Env, []string{"CLAUDE_CONFIG_DIR", "GH_CONFIG_DIR"}) {
		t.Fatalf("work status json %s %v", out.String(), err)
	}
	// Only a work runner: the plain status shows it, the JSON one asks which.
	if err := os.Remove(c.runnerPath); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := c.run(ctx, []string{"runner", "status"}); err != nil || !strings.Contains(out.String(), "Workspace: work") {
		t.Fatalf("status of a work runner alone: %v %s", err, out.String())
	}
	if err := c.run(ctx, []string{"runner", "status", "--json"}); err == nil || !strings.Contains(err.Error(), "--workspace") {
		t.Fatalf("json status without the default runner: %v", err)
	}
}

func TestRunnerInstallPerWorkspace(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	c, out := runnerCLI(t, server)
	var calls [][]string
	c.launchctl = func(_ context.Context, args ...string) error { calls = append(calls, args); return nil }
	var units [][]string
	c.systemctl = func(_ context.Context, args ...string) error { units = append(units, args); return nil }
	workPath := filepath.Join(filepath.Dir(c.runnerPath), "runners", "work.toml")
	for _, path := range []string{c.runnerPath, workPath} {
		if err := runner.SaveConfig(path, runner.Config{URL: server.URL, Token: "t", Tool: "fake", ADEs: []string{}}); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", "/fake/ade/bin:/usr/bin")
	ctx := context.Background()
	if err := c.run(ctx, []string{"runner", "install", "--workspace", "work"}); err != nil {
		t.Fatal(err)
	}
	// "default" is the runner without a workspace.
	if err := c.run(ctx, []string{"runner", "install", "--workspace", "default"}); err != nil {
		t.Fatal(err)
	}
	workState := filepath.Join(c.stateDir, "runners", "work")
	plist := filepath.Join(c.agentsDir, "my-ticket.runner.work.plist")
	data, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<string>my-ticket.runner.work</string>",
		"<string>runner</string>\n\t\t<string>start</string>\n\t\t<string>--workspace</string>\n\t\t<string>work</string>\n\t</array>",
		// The base folders: --workspace finds the workspace's files inside them.
		"<key>MT_STATE_DIR</key>\n\t\t<string>" + c.stateDir + "</string>",
		"<key>MT_CONFIG_DIR</key>\n\t\t<string>" + filepath.Dir(c.runnerPath) + "</string>",
		"<string>" + filepath.Join(workState, "runner.log") + "</string>",
	} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("plist lacks %q:\n%s", want, data)
		}
	}
	if info, err := os.Stat(workState); err != nil || !info.IsDir() {
		t.Fatalf("work state folder: %v", err)
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	want := [][]string{
		{"bootout", domain + "/my-ticket.runner.work"}, {"bootstrap", domain, plist},
		{"bootout", domain + "/" + runner.LaunchdLabel}, {"bootstrap", domain, filepath.Join(c.agentsDir, runner.LaunchdLabel+".plist")},
	}
	if !slices.EqualFunc(calls, want, slices.Equal) {
		t.Fatalf("launchctl calls %q", calls)
	}
	if def, err := os.ReadFile(filepath.Join(c.agentsDir, runner.LaunchdLabel+".plist")); err != nil || strings.Contains(string(def), "--workspace") {
		t.Fatalf("default plist: %v\n%s", err, def)
	}
	if !strings.Contains(out.String(), "To remove it: launchctl bootout "+domain+"/my-ticket.runner.work && rm "+plist) {
		t.Fatalf("no removal hint: %s", out.String())
	}

	c.goos = "linux"
	if err := c.run(ctx, []string{"runner", "install", "--workspace", "work"}); err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(filepath.Join(c.unitsDir, "my-ticket-runner-work.service"))
	if err != nil || !strings.Contains(string(unit), "ExecStart=\"/fake/bin/mt\" runner start --workspace work\n") ||
		!strings.Contains(string(unit), "Environment=\"MT_STATE_DIR="+c.stateDir+"\"\n") {
		t.Fatalf("unit %v:\n%s", err, unit)
	}
	if !slices.EqualFunc(units, [][]string{{"daemon-reload"}, {"enable", "--now", "my-ticket-runner-work.service"}}, slices.Equal) {
		t.Fatalf("systemctl calls %q", units)
	}
	if _, err := os.Stat(filepath.Join(c.unitsDir, runner.SystemdUnit)); err == nil {
		t.Fatal("work install wrote the default unit")
	}
}

// Trust and model detection look where [env] points, not where the runner
// process's own environment does.
func TestRunnerEnvPointsTrustAtTheWorkspaceFolders(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	c, _ := runnerCLI(t, server)
	c.home = t.TempDir()
	inherited := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", inherited)
	t.Setenv("HOME", c.home)
	work := filepath.Join(c.home, ".claude-work")
	for _, dir := range []string{work, inherited} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"projects":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	workPath := filepath.Join(filepath.Dir(c.runnerPath), "runners", "work.toml")
	if err := runner.SaveConfig(workPath, runner.Config{URL: server.URL, Token: "t", Tool: "fake", ADEs: []string{"claude"},
		Env: ade.Env{"CLAUDE_CONFIG_DIR": "~/.claude-work", "CODEX_HOME": ""}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := c.runnerConfig(c.runnerPaths("work"))
	if err != nil {
		t.Fatal(err)
	}
	files, err := trust.DefaultFiles(cfg.Env.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	// An empty value unsets the inherited one, so codex falls back to ~/.codex.
	t.Setenv("CODEX_HOME", inherited)
	if files.Claude != filepath.Join(work, ".claude.json") || files.Codex != filepath.Join(c.home, ".codex", "config.toml") {
		t.Fatalf("files %+v", files)
	}
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	results := trust.Register(context.Background(), files, []string{"claude"}, repo)
	if len(results) != 1 || results[0].Result != trust.Registered {
		t.Fatalf("results %+v", results)
	}
	if data, _ := os.ReadFile(filepath.Join(work, ".claude.json")); !strings.Contains(string(data), "hasTrustDialogAccepted") {
		t.Fatalf("work file not trusted:\n%s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(inherited, ".claude.json")); string(data) != `{"projects":{}}` {
		t.Fatalf("the runner's own CLAUDE_CONFIG_DIR was changed:\n%s", data)
	}
}

// mt finds the run of a worktree made by any workspace's runner.
func TestRunFoundInEveryWorkspaceState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer run-token" {
			http.Error(w, "unauthorized", 401)
			return
		}
		fmt.Fprint(w, `{"issue":{"key":"WORK-1","title":"정렬","status":"in_progress"},"role":"worker","finish":"review"}`)
	}))
	defer server.Close()
	c, out := runnerCLI(t, server)
	run := "0193a000-0000-7000-8000-000000000001"
	work := runner.State{Dir: filepath.Join(c.stateDir, "runners", "work")}
	// One worktree where a runner puts it, one an older runner left elsewhere:
	// only the workspace's state folder knows that one.
	for _, worktree := range []string{work.Worktree("WORK-1"), filepath.Join(t.TempDir(), "elsewhere")} {
		if err := os.MkdirAll(worktree, 0o755); err != nil {
			t.Fatal(err)
		}
		git(t, worktree, "init", "-q", "-b", "main")
		if err := work.Save(runner.RunFile{Run: run, Issue: "WORK-1", URL: server.URL, Token: "run-token", Worktree: worktree}); err != nil {
			t.Fatal(err)
		}
		t.Chdir(worktree)
		out.Reset()
		if err := c.run(context.Background(), []string{"context"}); err != nil || !strings.Contains(out.String(), "WORK-1") {
			t.Fatalf("mt context in %s: %v %s", worktree, err, out.String())
		}
	}
}
