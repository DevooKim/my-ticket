package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"my-ticket/server/internal/adapter/tern"
	"my-ticket/server/internal/runner"
)

func runnerCLI(t *testing.T, server *httptest.Server) (*cli, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	var out bytes.Buffer
	return &cli{
		in: strings.NewReader(""), out: &out, errout: &out, client: server.Client(),
		configPath: filepath.Join(dir, "config", "config.toml"),
		runnerPath: filepath.Join(dir, "config", "runner.toml"),
		stateDir:   filepath.Join(dir, "state"),
		agentsDir:  filepath.Join(dir, "LaunchAgents"),
		unitsDir:   filepath.Join(dir, "systemd", "user"),
		goos:       "darwin",
		newAdapter: newAdapter,
		launchctl:  func(context.Context, ...string) error { return nil },
		systemctl:  func(context.Context, ...string) error { return nil },
		executable: func() (string, error) { return "/fake/bin/mt", nil },
		lookPath:   func(program string) (string, error) { return "/fake/bin/" + program, nil },
	}, &out
}

func TestRunnerRegister(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/runners" && r.Header.Get("Authorization") == "Bearer human-token":
			var body struct{ Name string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Name != "mac" {
				t.Errorf("runner name %q", body.Name)
			}
			w.WriteHeader(201)
			fmt.Fprint(w, `{"id":"r1","name":"mac","token":"minted-token"}`)
		case r.URL.Path == "/api/runner" && strings.HasSuffix(r.Header.Get("Authorization"), "-token"):
			fmt.Fprint(w, `{"id":"r1","name":"mac","connected":false}`)
		default:
			http.Error(w, "unauthorized", 401)
		}
	}))
	defer server.Close()
	ctx := context.Background()

	c, _ := runnerCLI(t, server)
	if err := c.run(ctx, []string{"runner", "register", "--url", server.URL, "--token", "given-token", "--tool", "fake"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := runner.LoadConfig(c.runnerPath)
	if err != nil || cfg.Token != "given-token" || cfg.ID != "r1" || cfg.Tool != "fake" || cfg.URL != server.URL {
		t.Fatalf("saved config: %+v %v", cfg, err)
	}
	if info, err := os.Stat(c.runnerPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("runner.toml mode: %v %v", info, err)
	}
	// Registering again keeps the idle time set by hand.
	cfg.IdleAfter = 2 * time.Minute
	if err := runner.SaveConfig(c.runnerPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"runner", "register", "--url", server.URL, "--token", "given-token"}); err != nil {
		t.Fatal(err)
	}
	if cfg, err := runner.LoadConfig(c.runnerPath); err != nil || cfg.IdleAfter != 2*time.Minute {
		t.Fatalf("re-registered config: %+v %v", cfg, err)
	}

	c, _ = runnerCLI(t, server)
	if err := c.run(ctx, []string{"runner", "register"}); err == nil || !strings.Contains(err.Error(), "mt login") {
		t.Fatalf("register without credentials: %v", err)
	}
	if err := c.save(config{URL: server.URL, Token: "human-token"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"runner", "register", "--name", "mac"}); err != nil {
		t.Fatal(err)
	}
	if cfg, err := runner.LoadConfig(c.runnerPath); err != nil || cfg.Token != "minted-token" || cfg.Tool != "tern" {
		t.Fatalf("minted config: %+v %v", cfg, err)
	}
	if err := c.run(ctx, []string{"runner", "register", "--token", "wrong"}); err == nil {
		t.Fatal("registered with a rejected token")
	}
}

func TestRunnerInstallWritesPlist(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	c, out := runnerCLI(t, server)
	var calls [][]string
	c.launchctl = func(_ context.Context, args ...string) error { calls = append(calls, args); return nil }
	if err := c.run(context.Background(), []string{"runner", "install"}); err == nil {
		t.Fatal("installed an unregistered runner")
	}
	if err := runner.SaveConfig(c.runnerPath, runner.Config{URL: server.URL, Token: "t", Tool: "paseo", ADEs: []string{}}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(context.Background(), []string{"runner", "install"}); err == nil || len(calls) != 0 {
		t.Fatalf("installed a runner without an adapter: %v %v", err, calls)
	}
	if err := runner.SaveConfig(c.runnerPath, runner.Config{URL: server.URL, Token: "t", Tool: "fake", ADEs: []string{}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/fake/ade/bin:/usr/bin")
	if err := c.run(context.Background(), []string{"runner", "install"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.agentsDir, runner.LaunchdLabel+".plist")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<string>/fake/bin/mt</string>", "<string>/fake/ade/bin:/usr/bin</string>", filepath.Join(c.stateDir, "runner.log")} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("plist lacks %s", want)
		}
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	if len(calls) != 2 || !slices.Equal(calls[0], []string{"bootout", domain + "/" + runner.LaunchdLabel}) ||
		!slices.Equal(calls[1], []string{"bootstrap", domain, path}) {
		t.Fatalf("launchctl calls: %v", calls)
	}
	if !strings.Contains(out.String(), path) {
		t.Fatal(out.String())
	}
}

func TestRunnerInstallWritesSystemdUnitOnLinux(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	c, out := runnerCLI(t, server)
	c.goos = "linux"
	var calls [][]string
	c.systemctl = func(_ context.Context, args ...string) error { calls = append(calls, args); return nil }
	c.launchctl = func(context.Context, ...string) error { t.Fatal("launchctl called on Linux"); return nil }
	if err := runner.SaveConfig(c.runnerPath, runner.Config{URL: server.URL, Token: "t", Tool: "paseo", ADEs: []string{}}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(context.Background(), []string{"runner", "install"}); err == nil || len(calls) != 0 {
		t.Fatalf("installed a runner without an adapter: %v %v", err, calls)
	}
	if _, err := os.Stat(c.unitsDir); err == nil {
		t.Fatal("wrote a unit for a runner without an adapter")
	}
	if err := runner.SaveConfig(c.runnerPath, runner.Config{URL: server.URL, Token: "t", Tool: "fake", ADEs: []string{}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/fake/ade/bin:/usr/bin")
	if err := c.run(context.Background(), []string{"runner", "install"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.unitsDir, "my-ticket-runner.service")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "[Unit]\nDescription=my-ticket runner\n\n" +
		"[Service]\nExecStart=\"/fake/bin/mt\" runner start\n" +
		"Environment=\"MT_CONFIG_DIR=" + filepath.Dir(c.runnerPath) + "\"\n" +
		"Environment=\"MT_STATE_DIR=" + c.stateDir + "\"\n" +
		"Environment=\"PATH=/fake/ade/bin:/usr/bin\"\n" +
		"Restart=always\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n"
	if string(data) != want {
		t.Fatalf("unit:\n%s\nwant:\n%s", data, want)
	}
	if len(calls) != 2 || !slices.Equal(calls[0], []string{"daemon-reload"}) ||
		!slices.Equal(calls[1], []string{"enable", "--now", "my-ticket-runner.service"}) {
		t.Fatalf("systemctl calls: %v", calls)
	}
	if !strings.Contains(out.String(), path) {
		t.Fatal(out.String())
	}
	if _, err := os.Stat(c.agentsDir); err == nil {
		t.Fatal("wrote a launchd folder on Linux")
	}
	// A failing systemctl surfaces, and other systems are refused before any write.
	c.systemctl = func(context.Context, ...string) error { return errors.New("no bus") }
	if err := c.run(context.Background(), []string{"runner", "install"}); err == nil || !strings.Contains(err.Error(), "no bus") {
		t.Fatalf("systemctl failure: %v", err)
	}
	c.goos = "windows"
	if err := c.run(context.Background(), []string{"runner", "install"}); err == nil || !strings.Contains(err.Error(), "windows") {
		t.Fatalf("windows: %v", err)
	}
}

func TestRunnerInstallChangesTheTool(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	const before = "url = \"https://fake.example\"\ntoken = \"t\"\n# why: old machine\ntool = \"herdr\"\nades = [\"pi\"]\n\n[env]\nCODEX_HOME = \"~/.codex-work\"\n"
	after := strings.Replace(before, "herdr", "tern", 1)
	for _, goos := range []string{"darwin", "linux"} {
		t.Run(goos, func(t *testing.T) {
			c, out := runnerCLI(t, server)
			c.goos = goos
			var calls []string
			record := func(_ context.Context, args ...string) error { calls = append(calls, args[0]); return nil }
			c.launchctl, c.systemctl = record, record
			install := func(tool, saved string, want ...string) {
				t.Helper()
				calls = nil
				if err := c.run(context.Background(), []string{"runner", "install", "--tool", tool}); err != nil {
					t.Fatal(err)
				}
				if data, _ := os.ReadFile(c.runnerPath); string(data) != saved {
					t.Fatalf("runner.toml:\n%s", data)
				}
				if !slices.Equal(calls, want) {
					t.Fatalf("calls %v, want %v", calls, want)
				}
			}
			refuse := func(tool, reason string) {
				t.Helper()
				calls = nil
				if err := c.run(context.Background(), []string{"runner", "install", "--tool", tool}); err == nil || !strings.Contains(err.Error(), reason) {
					t.Fatalf("install --tool %s: %v", tool, err)
				}
				if data, _ := os.ReadFile(c.runnerPath); string(data) != before || len(calls) != 0 {
					t.Fatalf("refused but changed: %v\n%s", calls, data)
				}
			}
			if err := os.MkdirAll(filepath.Dir(c.runnerPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(c.runnerPath, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
			refuse("paseo", "paseo")
			found := c.lookPath
			c.lookPath = func(program string) (string, error) { return "", &exec.Error{Name: program, Err: exec.ErrNotFound} }
			refuse("tern", `"tern": executable file not found`)
			refuse("herdr", `"hc": executable file not found`)
			c.lookPath = found
			state := runner.State{Dir: c.stateDir}
			run := runner.RunFile{Run: "01938240-6c00-7000-8000-0000000000aa", Issue: "TEST-1", Terminal: "t98"}
			if err := state.Save(run); err != nil {
				t.Fatal(err)
			}
			refuse("tern", "TEST-1")
			run.Ended = true
			if err := state.Save(run); err != nil {
				t.Fatal(err)
			}
			if goos == "linux" {
				install("herdr", before, "daemon-reload", "enable")
				install("tern", after, "daemon-reload", "enable", "restart")
			} else {
				install("herdr", before, "bootout", "bootstrap")
				install("tern", after, "bootout", "bootstrap")
			}
			if !strings.Contains(out.String(), "tool: tern") {
				t.Fatal(out.String())
			}
		})
	}
}

func TestRunnerStatusAndStartErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id":"r1","name":"mac","connected":true,"last_seen_at":"2026-01-01T00:00:00.000Z"}`)
	}))
	defer server.Close()
	c, out := runnerCLI(t, server)
	if err := runner.SaveConfig(c.runnerPath, runner.Config{URL: server.URL, Token: "t", Name: "mac", Tool: "paseo", ADEs: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	if err := (runner.State{Dir: c.stateDir}).Save(runner.RunFile{Run: "01938240-6c00-7000-8000-0000000000aa", Issue: "TEST-1", Worktree: "/fake/wt"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(context.Background(), []string{"runner", "status"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Runner: mac", "connected", "TEST-1"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("status lacks %q: %s", want, out.String())
		}
	}
	if err := c.run(context.Background(), []string{"runner", "start"}); err == nil || !strings.Contains(err.Error(), "paseo") {
		t.Fatalf("start without an adapter: %v", err)
	}
}

func TestProjectRepoCommands(t *testing.T) {
	var mu sync.Mutex
	var sent []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/sync/bootstrap":
			fmt.Fprint(w, `{"rows":{
				"projects":[{"id":"p1","key":"TEST","deleted_at":null}],
				"runners":[{"id":"r1","name":"mac","deleted_at":null},{"id":"r0","name":"old","deleted_at":"x"}],
				"project_repos":[{"id":"repo1","project_id":"p1","runner_id":"r1","deleted_at":null}]}}`)
		case "/api/mutations":
			var body struct{ Mutations []map[string]any }
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent = append(sent, body.Mutations...)
			mu.Unlock()
			fmt.Fprint(w, `{"results":[{"id":"x","ok":true,"seq":1}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c, _ := runnerCLI(t, server)
	if err := c.save(config{URL: server.URL, Token: "human"}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := t.TempDir()
	if err := c.run(ctx, []string{"project", "repo", "set", "test", repo}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"project", "repo", "remove", "TEST", "--runner", "mac"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"project", "repo", "set", "NOPE", repo}); err == nil {
		t.Fatal("unknown project accepted")
	}
	if err := c.run(ctx, []string{"project", "repo", "set", "TEST", repo, "--runner", "old"}); err == nil {
		t.Fatal("deleted runner accepted")
	}
	if len(sent) != 2 {
		t.Fatalf("mutations: %+v", sent)
	}
	set, remove := sent[0], sent[1]
	args := set["args"].(map[string]any)
	if set["name"] != "project.repo.set" || args["project_id"] != "p1" || args["runner_id"] != "r1" || args["path"] != repo {
		t.Fatalf("set: %+v", set)
	}
	if remove["name"] != "project.repo.remove" || remove["args"].(map[string]any)["id"] != "repo1" {
		t.Fatalf("remove: %+v", remove)
	}
}

func TestRunnerInstallKeepsSessionsApart(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	c, _ := runnerCLI(t, server)
	c.stateDir, c.launchWait = "/tmp/mt-state-test", time.Millisecond
	if err := os.MkdirAll(c.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(c.stateDir) })
	if err := runner.SaveConfig(c.runnerPath, runner.Config{URL: server.URL, Token: "t", Tool: "tern", ADEs: []string{}}); err != nil {
		t.Fatal(err)
	}
	// launchd refuses the new job while the old one is still ending.
	refusals := 2
	c.launchctl = func(_ context.Context, args ...string) error {
		if args[0] == "bootstrap" && refusals > 0 {
			refusals--
			return errors.New("Bootstrap failed: 5")
		}
		return nil
	}
	home := func() string {
		cfg, err := c.runnerConfig(c.runnerPaths(""))
		if err != nil {
			t.Fatal(err)
		}
		tool, err := newAdapter(cfg, slog.Default())
		if err != nil {
			t.Fatal(err)
		}
		return tool.(*tern.Adapter).Home
	}
	install := func(args ...string) error {
		return c.run(context.Background(), append([]string{"runner", "install"}, args...))
	}
	if home() != "" {
		t.Fatal("sessions are apart without asking")
	}
	if err := install("--sessions", "separate"); err != nil || refusals != 0 || home() != c.stateDir+"/tern" {
		t.Fatalf("separate: %v, %d refusals left, home %q", err, refusals, home())
	}
	// A plain install and a new registration keep the choice.
	if err := install(); err != nil || home() == "" {
		t.Fatalf("lost the choice: %v", err)
	}
	if err := install("--sessions", "hidden"); err == nil {
		t.Fatal("unknown value accepted")
	}
	if err := install("--tool", "fake", "--sessions", "separate"); err == nil {
		t.Fatal("--sessions accepted for another tool")
	}
	state := runner.State{Dir: c.stateDir}
	if err := state.Save(runner.RunFile{Run: "0193a000-0000-7000-8000-000000000001", Issue: "MY-7", Terminal: "mt:3"}); err != nil {
		t.Fatal(err)
	}
	if err := install("--sessions", "shared"); err == nil || !strings.Contains(err.Error(), "MY-7") || home() == "" {
		t.Fatalf("moved away from a live terminal: %v", err)
	}
	if err := state.Remove("0193a000-0000-7000-8000-000000000001"); err != nil {
		t.Fatal(err)
	}
	if err := install("--sessions", "shared"); err != nil || home() != "" {
		t.Fatalf("shared again: %v", err)
	}
}
