package trust

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const root = "/work/web-app"

// file writes contents (when not nil) to a fresh settings file and returns its path.
func file(t *testing.T, name string, contents *string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if contents != nil {
		if err := os.WriteFile(path, []byte(*contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func ptr(s string) *string { return &s }

// unchanged fails unless path still holds want and no backup was made.
func unchanged(t *testing.T, path string, want *string, mtime time.Time) {
	t.Helper()
	data, err := os.ReadFile(path)
	switch {
	case want == nil && !os.IsNotExist(err):
		t.Fatalf("file was created: %v", err)
	case want != nil && string(data) != *want:
		t.Fatalf("file changed:\n%s", data)
	}
	if want != nil {
		info, err := os.Stat(path)
		if err != nil || !info.ModTime().Equal(mtime) {
			t.Fatalf("file was rewritten: %v", err)
		}
	}
	if _, err := os.Stat(path + BackupSuffix); !os.IsNotExist(err) {
		t.Fatalf("backup was made: %v", err)
	}
}

func modTime(t *testing.T, path string) time.Time {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func TestTrustClaude(t *testing.T) {
	const other = `{
  "numStartups": 12345678901234567890,
  "lastCost": 0.5638010000000001,
  "projects": {
    "/work/other": {
      "allowedTools": [],
      "hasTrustDialogAccepted": false,
      "lastSessionId": "x"
    }
  },
  "theme": "dark"
}
`
	tests := []struct {
		name   string
		file   *string
		result Result
		// entry is root's entry expected afterwards, for a registered file.
		entry map[string]any
	}{
		{name: "adds the entry Claude Code writes", file: ptr(other), result: Result{Result: Registered}, entry: map[string]any{
			"allowedTools": []any{}, "mcpContextUris": []any{}, "mcpServers": map[string]any{}, "enabledMcpjsonServers": []any{},
			"disabledMcpjsonServers": []any{}, "hasTrustDialogAccepted": true, "hasClaudeMdExternalIncludesApproved": false,
			"hasClaudeMdExternalIncludesWarningShown": false,
		}},
		{name: "adds to empty projects", file: ptr(`{"projects": {}}`), result: Result{Result: Registered}},
		{name: "accepts a refused dialog", file: ptr(`{"projects": {"/work/web-app": {"allowedTools": ["Bash"], "hasTrustDialogAccepted": false, "lastCost": 0.1}}}`),
			result: Result{Result: Registered}, entry: map[string]any{"allowedTools": []any{"Bash"}, "hasTrustDialogAccepted": true, "lastCost": 0.1}},
		{name: "adds the key to an entry without it", file: ptr(`{"projects": {"/work/web-app": {"lastCost": 1}}}`),
			result: Result{Result: Registered}, entry: map[string]any{"hasTrustDialogAccepted": true, "lastCost": 1.0}},
		{name: "adds the key to an empty entry", file: ptr(`{"projects": {"/work/web-app": {}}}`),
			result: Result{Result: Registered}, entry: map[string]any{"hasTrustDialogAccepted": true}},
		{name: "already trusted", file: ptr(`{"projects": {"/work/web-app": {"hasTrustDialogAccepted": true}}}`), result: Result{Result: Trusted}},
		{name: "no file", result: failed(ReasonNoFile)},
		{name: "broken JSON", file: ptr(`{"projects": {`), result: failed(ReasonShape)},
		{name: "not an object", file: ptr(`[]`), result: failed(ReasonShape)},
		{name: "no projects", file: ptr(`{"theme": "dark"}`), result: failed(ReasonShape)},
		{name: "projects not an object", file: ptr(`{"projects": []}`), result: failed(ReasonShape)},
		{name: "entry not an object", file: ptr(`{"projects": {"/work/web-app": true}}`), result: failed(ReasonShape)},
		{name: "flag not a boolean", file: ptr(`{"projects": {"/work/web-app": {"hasTrustDialogAccepted": "yes"}}}`), result: failed(ReasonShape)},
		{name: "repeated projects", file: ptr(`{"projects": {}, "projects": {}}`), result: failed(ReasonShape)},
		{name: "repeated entry", file: ptr(`{"projects": {"/work/web-app": {}, "/work/web-app": {}}}`), result: failed(ReasonShape)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := file(t, ".claude.json", tt.file)
			mtime := modTime(t, path)
			got := trustClaude(path, root, time.Second)
			if got != tt.result {
				t.Fatalf("result = %+v, want %+v", got, tt.result)
			}
			if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
				t.Fatalf("lock left behind: %v", err)
			}
			if got.Result != Registered {
				unchanged(t, path, tt.file, mtime)
				return
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			backup, err := os.ReadFile(path + BackupSuffix)
			if err != nil || string(backup) != *tt.file {
				t.Fatalf("backup = %q, %v", backup, err)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("mode = %v, %v", info.Mode(), err)
			}
			var config struct {
				Projects map[string]map[string]any `json:"projects"`
			}
			if err := json.Unmarshal(data, &config); err != nil {
				t.Fatalf("result is not JSON: %v\n%s", err, data)
			}
			if entry := config.Projects[root]; entry["hasTrustDialogAccepted"] != true {
				t.Fatalf("entry = %v", entry)
			}
			if tt.entry != nil && !equalJSON(config.Projects[root], tt.entry) {
				t.Fatalf("entry = %v, want %v", config.Projects[root], tt.entry)
			}
			if again := trustClaude(path, root, time.Second); again.Result != Trusted {
				t.Fatalf("second registration = %+v", again)
			}
		})
	}
}

func TestTrustClaudeKeepsOtherBytes(t *testing.T) {
	old := "{\n  \"numStartups\": 12345678901234567890,\n  \"lastCost\": 0.5638010000000001,\n  \"projects\": {\n    \"/work/other\": {\n      \"hasTrustDialogAccepted\": false\n    }\n  }\n}\n"
	path := file(t, ".claude.json", &old)
	if got := trustClaude(path, root, time.Second); got.Result != Registered {
		t.Fatalf("result = %+v", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"numStartups\": 12345678901234567890,\n  \"lastCost\": 0.5638010000000001,\n  \"projects\": {\n    \"/work/web-app\": {\n" +
		"      \"allowedTools\": [],\n      \"mcpContextUris\": [],\n      \"mcpServers\": {},\n      \"enabledMcpjsonServers\": [],\n" +
		"      \"disabledMcpjsonServers\": [],\n      \"hasTrustDialogAccepted\": true,\n      \"hasClaudeMdExternalIncludesApproved\": false,\n" +
		"      \"hasClaudeMdExternalIncludesWarningShown\": false\n    },\n    \"/work/other\": {\n      \"hasTrustDialogAccepted\": false\n    }\n  }\n}\n"
	if string(data) != want {
		t.Fatalf("file =\n%s\nwant\n%s", data, want)
	}
}

func TestTrustClaudeWaitsForTheLock(t *testing.T) {
	old := `{"projects": {}}`
	path := file(t, ".claude.json", &old)
	if err := os.Mkdir(path+".lock", 0o755); err != nil {
		t.Fatal(err)
	}
	mtime := modTime(t, path)
	if got := trustClaude(path, root, 100*time.Millisecond); got != failed(ReasonLocked) {
		t.Fatalf("result = %+v", got)
	}
	unchanged(t, path, &old, mtime)
	// Someone else's lock stays.
	if _, err := os.Stat(path + ".lock"); err != nil {
		t.Fatalf("lock removed: %v", err)
	}
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = os.Remove(path + ".lock")
	}()
	if got := trustClaude(path, root, 2*time.Second); got.Result != Registered {
		t.Fatalf("result after the lock was released = %+v", got)
	}
}

func TestTrustClaudeThroughLink(t *testing.T) {
	old := `{"projects": {}}`
	target := file(t, "real.json", &old)
	link := filepath.Join(t.TempDir(), ".claude.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if got := trustClaude(link, root, time.Second); got.Result != Registered {
		t.Fatalf("result = %+v", got)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("link replaced: %v", err)
	}
	if data, _ := os.ReadFile(target); !strings.Contains(string(data), root) {
		t.Fatalf("target = %s", data)
	}
}

func TestTrustCodex(t *testing.T) {
	const existing = `model = "gpt"
approval_policy = "on-request"

[projects."/work/other"]
trust_level = "trusted"

[mcp_servers.x]
command = "x"
`
	tests := []struct {
		name   string
		file   *string
		root   string
		result Result
		want   string
	}{
		{name: "appends the table codex writes", file: ptr(existing), result: Result{Result: Registered},
			want: existing + "\n[projects.\"/work/web-app\"]\ntrust_level = \"trusted\"\n"},
		{name: "adds a missing newline", file: ptr(`model = "gpt"`), result: Result{Result: Registered},
			want: "model = \"gpt\"\n\n[projects.\"/work/web-app\"]\ntrust_level = \"trusted\"\n"},
		{name: "empty file", file: ptr(""), result: Result{Result: Registered}, want: "[projects.\"/work/web-app\"]\ntrust_level = \"trusted\"\n"},
		{name: "fills a table without a level", file: ptr("[projects.\"/work/web-app\"]\n\n[x]\ny = 1\n"), result: Result{Result: Registered},
			want: "[projects.\"/work/web-app\"]\ntrust_level = \"trusted\"\n\n[x]\ny = 1\n"},
		{name: "already trusted", file: ptr(existing + "[projects.'/work/web-app'] # mine\ntrust_level = 'trusted'\n"), result: Result{Result: Trusted}},
		{name: "kept untrusted", file: ptr("[projects.\"/work/web-app\"]\ntrust_level = \"untrusted\"\n"), result: failed(ReasonDistrusted)},
		{name: "no file", result: failed(ReasonNoFile)},
		{name: "projects as one table", file: ptr("[projects]\n\"/work/other\" = { trust_level = \"trusted\" }\n"), result: failed(ReasonShape)},
		{name: "projects inline", file: ptr("projects = { \"/work/other\" = { trust_level = \"trusted\" } }\n"), result: failed(ReasonShape)},
		{name: "projects dotted", file: ptr("projects.\"/work/other\".trust_level = \"trusted\"\n"), result: failed(ReasonShape)},
		{name: "projects array", file: ptr("[[projects]]\nx = 1\n"), result: failed(ReasonShape)},
		{name: "nested project table", file: ptr("[projects.\"/work/other\".x]\ny = 1\n"), result: failed(ReasonShape)},
		{name: "repeated table", file: ptr("[projects.\"/work/web-app\"]\n[projects.\"/work/web-app\"]\n"), result: failed(ReasonShape)},
		{name: "odd trust level", file: ptr("[projects.\"/work/web-app\"]\ntrust_level = true\n"), result: failed(ReasonShape)},
		{name: "unclosed multi-line string", file: ptr("x = \"\"\"\nabc\n"), result: failed(ReasonShape)},
		{name: "not text", file: ptr("x = \"\xff\"\n"), result: failed(ReasonShape)},
		{name: "path that needs quoting", file: ptr(""), root: `/work/a"b`, result: failed(ReasonPath)},
		{name: "a header inside a multi-line string is text", file: ptr("note = '''\n[projects]\n'''\n"), result: Result{Result: Registered},
			want: "note = '''\n[projects]\n'''\n\n[projects.\"/work/web-app\"]\ntrust_level = \"trusted\"\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := file(t, "config.toml", tt.file)
			mtime := modTime(t, path)
			dir := root
			if tt.root != "" {
				dir = tt.root
			}
			got := trustCodex(path, dir)
			if got != tt.result {
				t.Fatalf("result = %+v, want %+v", got, tt.result)
			}
			if got.Result != Registered {
				unchanged(t, path, tt.file, mtime)
				return
			}
			data, err := os.ReadFile(path)
			if err != nil || string(data) != tt.want {
				t.Fatalf("file =\n%s\nwant\n%s", data, tt.want)
			}
			if backup, err := os.ReadFile(path + BackupSuffix); err != nil || string(backup) != *tt.file {
				t.Fatalf("backup = %q, %v", backup, err)
			}
			if again := trustCodex(path, dir); again.Result != Trusted {
				t.Fatalf("second registration = %+v", again)
			}
		})
	}
}

func TestReplaceRefusesAFileThatChanged(t *testing.T) {
	path := file(t, "config.toml", ptr("new"))
	if err := replace(path, []byte("old"), []byte("mine"), 0o600); err != errChanged {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "new" {
		t.Fatalf("file = %s", data)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".my-ticket-") && !strings.HasSuffix(entry.Name(), BackupSuffix) {
			t.Fatalf("temporary file left: %s", entry.Name())
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestRegister(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	git(t, base, "init", "-q", "repo")
	git(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	worktree := filepath.Join(base, "state", "worktrees", "web-1")
	git(t, repo, "worktree", "add", "-q", "-b", "mt/web-1", worktree)
	for _, path := range []string{repo, worktree, filepath.Join(repo, ".")} {
		if got, err := Root(context.Background(), path); err != nil || got != repo {
			t.Fatalf("Root(%s) = %q, %v; want %q", path, got, err, repo)
		}
	}
	if _, err := Root(context.Background(), base); err == nil {
		t.Fatal("a folder outside a repository has a root")
	}

	claude := filepath.Join(base, ".claude.json")
	if err := os.WriteFile(claude, []byte(`{"projects": {}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	codex := filepath.Join(base, "config.toml")
	if err := os.WriteFile(codex, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got := Register(context.Background(), Files{Claude: claude, Codex: codex}, []string{"claude", "pi", "agy", "codex"}, repo)
	want := []Result{{ADE: "claude", Result: Registered}, {ADE: "agy", Result: Unsupported}, {ADE: "codex", Result: Registered}}
	if !equalJSON(got, want) {
		t.Fatalf("results = %+v, want %+v", got, want)
	}
	if data, _ := os.ReadFile(codex); !strings.Contains(string(data), `[projects."`+repo+`"]`) {
		t.Fatalf("codex config = %s", data)
	}

	got = Register(context.Background(), Files{}, []string{"claude", "codex"}, base)
	want = []Result{{ADE: "claude", Result: Failed, Reason: ReasonNotRepo}, {ADE: "codex", Result: Failed, Reason: ReasonNotRepo}}
	if !equalJSON(got, want) {
		t.Fatalf("results outside a repository = %+v", got)
	}
	got = Register(context.Background(), Files{}, []string{"claude", "codex"}, repo)
	want = []Result{{ADE: "claude", Result: Failed, Reason: ReasonNoFile}, {ADE: "codex", Result: Failed, Reason: ReasonNoFile}}
	if !equalJSON(got, want) {
		t.Fatalf("results without files = %+v", got)
	}
}
