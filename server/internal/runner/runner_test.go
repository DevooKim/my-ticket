package runner

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-ticket/server/internal/brief"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("fake\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "README.md"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

func TestConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "my-ticket", "runner.toml")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "mt runner register") {
		t.Fatalf("missing config: %v", err)
	}
	want := Config{URL: "https://fake.example", Token: `to"ken`, ID: "id", Name: "runner", Tool: "fake", ADEs: []string{"claude", "pi"},
		IdleAfter: 90 * time.Second, Commands: map[string][]string{"pi": {"env", "PATH=/opt/node/bin:/usr/bin", "/opt/node/bin/pi", "--flag=a,b", `say "hi", ok`}}}
	if err := SaveConfig(path, want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode: %v %v", info, err)
	}
	got, err := LoadConfig(path)
	if err != nil || got.URL != want.URL || got.Token != want.Token || got.Tool != "fake" || !slices.Equal(got.ADEs, want.ADEs) ||
		len(got.Commands) != 1 || !slices.Equal(got.Commands["pi"], want.Commands["pi"]) || got.IdleAfter != want.IdleAfter {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if err := os.WriteFile(path, []byte("url = \"https://fake.example\"\ntoken = \"t\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadConfig(path); err != nil || got.Tool != "tern" || got.ADEs != nil || got.IdleAfter != 0 {
		t.Fatalf("defaults: %+v %v", got, err)
	}
	for _, bad := range []string{"url https", "url = bare", "ades = claude", `command.vim = ["vim"]`, "command.pi = []", `command.pi = "pi"`, `command.pi = ["a" "b"]`, `command.pi = ["a", b]`,
		`idle_after = 30`, `idle_after = "soon"`, `idle_after = "0s"`, `idle_after = "-5s"`, `idle_after = "500ms"`} {
		if err := os.WriteFile(path, []byte(bad+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestSetKeepsTheRestOfTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner.toml")
	const head = "url = \"https://fake.example\"\ntoken = \"t\"\n"
	for name, tc := range map[string][2]string{
		"in place":      {"# mine\n" + head + "tool = \"herdr\"\nades = []\n", "# mine\n" + head + "tool = \"tern\"\nades = []\n"},
		"none yet":      {head, "tool = \"tern\"\n" + head},
		"only in [env]": {head + "\n[env]\ntool = \"x\"\n", "tool = \"tern\"\n" + head + "\n[env]\ntool = \"x\"\n"},
	} {
		if err := os.WriteFile(path, []byte(tc[0]), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Set(path, "tool", "tern"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != tc[1] {
			t.Errorf("%s: %v\n%s", name, err, data)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v %v", name, info, err)
		}
	}
	if err := Set(filepath.Join(t.TempDir(), "none.toml"), "tool", "tern"); err == nil {
		t.Fatal("changed the tool of a runner that does not exist")
	}
}

func TestDetectADEsCountsConfiguredCommands(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	got := DetectADEs(map[string][]string{"pi": {"env", "PATH=/opt/node/bin", "/opt/node/bin/pi"}})
	if !slices.Equal(got, []string{"claude", "pi"}) {
		t.Fatalf("detected %v", got)
	}
}

func TestDirsFollowXDG(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	if dir, _ := ConfigDir(); dir != filepath.Join(home, ".config", "my-ticket") {
		t.Fatalf("config dir %s", dir)
	}
	if dir, _ := StateDir(); dir != filepath.Join(home, ".local", "state", "my-ticket") {
		t.Fatalf("state dir %s", dir)
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	if dir, _ := StateDir(); dir != filepath.Join(home, "state", "my-ticket") {
		t.Fatalf("XDG state dir %s", dir)
	}
}

func TestUnitQuotesWhatSystemdExpands(t *testing.T) {
	got := string(Unit(`/opt/m "t"/100%/$mt`, []string{"runner", "start"}, map[string]string{"A": "x\ny", "B": `q"%h\`}))
	for _, want := range []string{
		`ExecStart="/opt/m \"t\"/100%%/$$mt" runner start` + "\n",
		`Environment="A=x\ny"` + "\n",
		`Environment="B=q\"%%h\\"` + "\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("unit lacks %s:\n%s", want, got)
		}
	}
	if n := strings.Count(got, "\nEnvironment="); n != 2 {
		t.Fatalf("a value started another directive:\n%s", got)
	}
}

func TestPlist(t *testing.T) {
	data := Plist(LaunchdLabel, "/fake/bin/m&t", []string{"runner", "start"}, map[string]string{"PATH": "/fake/bin:/usr/bin"}, "/fake/state/runner.log")
	text := string(data)
	for _, want := range []string{
		"<string>" + LaunchdLabel + "</string>", "<string>/fake/bin/m&amp;t</string>", "<string>runner</string>",
		"<string>start</string>", "<key>PATH</key>", "<string>/fake/bin:/usr/bin</string>", "<key>KeepAlive</key>",
		"<string>/fake/state/runner.log</string>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("plist lacks %s:\n%s", want, text)
		}
	}
	decoder := xml.NewDecoder(strings.NewReader(text))
	decoder.Strict = true
	for {
		_, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("plist is not well-formed: %v", err)
		}
	}
}

func TestStateFiles(t *testing.T) {
	state := State{Dir: t.TempDir()}
	run := "01938240-6c00-7000-8000-0000000000aa"
	if err := state.Save(RunFile{Run: "../escape"}); err == nil {
		t.Fatal("saved a run file outside the runs folder")
	}
	worktree := state.Worktree("TEST-7")
	if err := os.MkdirAll(filepath.Join(worktree, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(RunFile{Run: run, Issue: "TEST-7", Worktree: worktree, Token: "secret"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state.Dir, "runs", "notes.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	files, err := state.List()
	if err != nil || len(files) != 1 || files[0].Token != "secret" {
		t.Fatalf("list: %+v %v", files, err)
	}
	if found, err := state.FindByDir(filepath.Join(worktree, "sub")); err != nil || found.Run != run {
		t.Fatalf("find by dir: %+v %v", found, err)
	}
	if _, err := state.FindByDir(state.Dir); err == nil {
		t.Fatal("found a run outside its worktree")
	}
	if err := state.Remove(run); err != nil {
		t.Fatal(err)
	}
	if files, _ := state.List(); len(files) != 0 {
		t.Fatalf("removed file listed: %+v", files)
	}
}

func TestPrepareWorktree(t *testing.T) {
	ctx := context.Background()
	repo := gitRepo(t)
	state := State{Dir: t.TempDir()}
	worktree := state.Worktree("TEST-3")
	if reason := checkRepo(ctx, repo, worktree); reason != "" {
		t.Fatal(reason)
	}
	if reason := checkRepo(ctx, repo, filepath.Join(repo, "state", "worktrees", "test-3")); !strings.HasPrefix(reason, "상태 폴더가 저장소 안에 있음") {
		t.Fatalf("state inside repo: %q", reason)
	}
	if _, reason := prepareWorktree(ctx, repo, worktree, "mt/test-3", "missing", testOwner); reason != "기준 브랜치 없음: missing" {
		t.Fatalf("missing base: %q", reason)
	}
	if _, reason := prepareWorktree(ctx, repo, worktree, "mt/test-3", "main", testOwner); reason != "" {
		t.Fatal(reason)
	}
	// A rework reuses the worktree; a lost worktree folder is rebuilt on the same branch.
	if _, reason := prepareWorktree(ctx, repo, worktree, "mt/test-3", "main", testOwner); reason != "" {
		t.Fatal(reason)
	}
	if err := os.RemoveAll(worktree); err != nil {
		t.Fatal(err)
	}
	if _, reason := prepareWorktree(ctx, repo, worktree, "mt/test-3", "main", testOwner); reason != "" {
		t.Fatal(reason)
	}
	if _, reason := prepareWorktree(ctx, repo, worktree, "mt/test-4", "main", testOwner); !strings.HasPrefix(reason, "워크트리 폴더가 이미 있음") {
		t.Fatalf("other branch in folder: %q", reason)
	}
	out, err := exec.Command("git", "-C", repo, "status", "--porcelain").Output()
	if err != nil || len(out) != 0 {
		t.Fatalf("repo dirty: %q %v", out, err)
	}
}

func TestWebSocketURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://fake.example/": "wss://fake.example/api/runner/ws",
		"http://127.0.0.1:8080": "ws://127.0.0.1:8080/api/runner/ws",
	} {
		if got, err := WebSocketURL(in); err != nil || got != want {
			t.Fatalf("%s: %s %v", in, got, err)
		}
	}
	if _, err := WebSocketURL("ftp://fake.example"); err == nil {
		t.Fatal("accepted ftp")
	}
}

func TestTail(t *testing.T) {
	tests := []struct {
		name, out   string
		lines, size int
		want        string
	}{
		{"short", "a\nb\n", 5, 100, "a\nb"},
		{"last lines", "1\n2\n3\n4\n", 2, 100, "3\n4"},
		{"byte budget starts on a line", "first line\nsecond\nthird\n", 10, 12, "third"},
		{"multibyte", "가나다\n라마바\n", 10, 10, "라마바"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tail(tt.out, tt.lines, tt.size); got != tt.want {
				t.Fatalf("tail = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFinishNeverMergesAPullRequest(t *testing.T) {
	repo := gitRepo(t)
	job := Job{Repo: repo, Branch: "mt/web-1", BaseBranch: "main", Brief: brief.Brief{PullRequest: true, Finish: "merge", Push: true}}
	if err := Finish(t.Context(), job, filepath.Join(t.TempDir(), "wt"), func(string) {}); err == nil || !strings.Contains(err.Error(), "GitHub") {
		t.Fatalf("Finish = %v", err)
	}
}
