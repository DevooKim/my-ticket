package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"my-ticket/server/internal/adapter/fake"
	"my-ticket/server/internal/ade"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/trust"
)

func TestConfigKeepsEnvTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner.toml")
	want := Config{URL: "https://fake.example", Token: "t", Tool: "herdr",
		Env: ade.Env{"CLAUDE_CONFIG_DIR": "~/.claude-work", "CODEX_HOME": "~/.codex-work", "GH_CONFIG_DIR": ""}}
	if err := SaveConfig(path, want); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(data), "\n[env]\nCLAUDE_CONFIG_DIR = \"~/.claude-work\"\nCODEX_HOME = \"~/.codex-work\"\nGH_CONFIG_DIR = \"\"\n") {
		t.Fatalf("saved:\n%s", data)
	}
	got, err := LoadConfig(path)
	if err != nil || len(got.Env) != 3 || got.Env["CLAUDE_CONFIG_DIR"] != "~/.claude-work" || got.Env["GH_CONFIG_DIR"] != "" {
		t.Fatalf("loaded %+v %v", got, err)
	}
	// Without the table the file is what it was before [env].
	want.Env = nil
	if err := SaveConfig(path, want); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "[env]") {
		t.Fatalf("empty table written:\n%s", data)
	}
	head := "url = \"https://fake.example\"\ntoken = \"t\"\n"
	for _, bad := range []string{
		"[other]\n", "[env\n", "[env]\nlower = \"x\"\n", "[env]\nPATH = \"/bin\"\n", "[env]\nMT_STATE_DIR = \"/x\"\n",
		"[env]\nHC_SOCKET = \"/x\"\n", "[env]\nA = bare\n", "[env]\nA = \"1\"\nA = \"2\"\n", "[env]\n[env]\n",
	} {
		if err := os.WriteFile(path, []byte(head+bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestEnvReachesGitAndProjectCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GH_CONFIG_DIR", "/inherited/gh")
	t.Setenv("CODEX_HOME", "/inherited/codex")
	ctx := withEnv(context.Background(), ade.Env{"GH_CONFIG_DIR": dir, "CODEX_HOME": ""})
	out, err := shell(ctx, dir, `printf '%s|%s' "$GH_CONFIG_DIR" "${CODEX_HOME-unset}"`)
	if err != nil || out != dir+"|unset" {
		t.Fatalf("shell saw %q %v", out, err)
	}
	// git hands its environment to the credential helper (gh) of a push.
	repo := gitRepo(t)
	if _, err := git(ctx, repo, "config", "alias.where", "!printf %s \"$GH_CONFIG_DIR\""); err != nil {
		t.Fatal(err)
	}
	if got, err := git(ctx, repo, "where"); err != nil || got != dir {
		t.Fatalf("git saw %q %v", got, err)
	}
	if got, _ := git(context.Background(), repo, "where"); got != "/inherited/gh" {
		t.Fatalf("git without [env] saw %q", got)
	}
}

func TestModelDetectionUsesEnv(t *testing.T) {
	bin := t.TempDir()
	codex := filepath.Join(bin, "codex")
	// The fake codex lists a model named after the CODEX_HOME it was given.
	script := "#!/bin/sh\nprintf '{\"models\":[{\"slug\":\"%s\",\"visibility\":\"list\",\"supported_reasoning_levels\":[{\"effort\":\"low\"}]}]}' \"$(basename \"$CODEX_HOME\")\"\n"
	if err := os.WriteFile(codex, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", filepath.Join(bin, "inherited"))
	work := filepath.Join(t.TempDir(), "codex-work")
	r := &Runner{ADEs: []string{"codex"}, Commands: map[string][]string{"codex": {codex}}, Env: ade.Env{"CODEX_HOME": work}, Log: slog.New(slog.DiscardHandler)}
	got := r.detectModels(&session{ctx: t.Context()})
	if len(got) != 1 || got[0].Error != "" || len(got[0].Models) != 1 || got[0].Models[0].ID != "codex-work" {
		t.Fatalf("detected %+v", got)
	}
	r.Env = nil
	if got := r.detectModels(&session{ctx: t.Context()}); len(got[0].Models) != 1 || got[0].Models[0].ID != "inherited" {
		t.Fatalf("detected without [env] %+v", got)
	}
}

func TestBranchOfAnotherRunnerIsRefused(t *testing.T) {
	ctx := context.Background()
	repo := gitRepo(t)
	mine, theirs := State{Dir: t.TempDir()}, State{Dir: t.TempDir()}
	// Two runners whose servers both have issue LIB-1 share the repository.
	if reason := prepareWorktree(ctx, repo, theirs.Worktree("LIB-1"), "mt/lib-1", "main", true); reason != "" {
		t.Fatal(reason)
	}
	if reason := prepareWorktree(ctx, repo, mine.Worktree("LIB-1"), "mt/lib-1", "main", true); !strings.HasPrefix(reason, "브랜치가 이미 있음: mt/lib-1 (다른 워크트리") {
		t.Fatalf("checked-out branch: %q", reason)
	}
	// With its worktree gone the branch is still theirs.
	if _, err := git(ctx, repo, "worktree", "remove", "--force", theirs.Worktree("LIB-1")); err != nil {
		t.Fatal(err)
	}
	if reason := prepareWorktree(ctx, repo, mine.Worktree("LIB-1"), "mt/lib-1", "main", true); !strings.HasPrefix(reason, "브랜치가 이미 있음: mt/lib-1 (다른 러너의 워크트리") {
		t.Fatalf("branch without worktree: %q", reason)
	}
	if _, err := os.Stat(mine.Worktree("LIB-1")); err == nil {
		t.Fatal("made a worktree on another runner's branch")
	}
	// Its owner takes it up again, and the cleanup forgets the owner with the branch.
	if reason := prepareWorktree(ctx, repo, theirs.Worktree("LIB-1"), "mt/lib-1", "main", true); reason != "" {
		t.Fatal(reason)
	}
	if err := cleanup(ctx, repo, theirs.Worktree("LIB-1"), "mt/lib-1"); err != nil {
		t.Fatal(err)
	}
	if owner, err := git(ctx, repo, "config", "--get", ownerKey("mt/lib-1")); err == nil {
		t.Fatalf("owner left after cleanup: %q", owner)
	}
	if reason := prepareWorktree(ctx, repo, mine.Worktree("LIB-1"), "mt/lib-1", "main", true); reason != "" {
		t.Fatal(reason)
	}
	// A branch from before owners were recorded is the default runner's: a
	// profile runner leaves it alone, the default one reuses it as before.
	if _, err := git(ctx, repo, "branch", "mt/lib-2", "main"); err != nil {
		t.Fatal(err)
	}
	if reason := prepareWorktree(ctx, repo, theirs.Worktree("LIB-2"), "mt/lib-2", "main", false); reason != "브랜치가 이미 있음: mt/lib-2 (다른 러너가 만든 브랜치일 수 있음)" {
		t.Fatalf("unrecorded branch on a profile runner: %q", reason)
	}
	if reason := prepareWorktree(ctx, repo, mine.Worktree("LIB-2"), "mt/lib-2", "main", true); reason != "" {
		t.Fatal(reason)
	}
}

// The [env] values are paths of the user's accounts; a tool may print them,
// but the runner passes neither them to the server nor into its log.
func TestEnvValuesStayOffTheServerAndLog(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	secret := filepath.Join(t.TempDir(), "claude-work-7f3a")
	if err := os.MkdirAll(secret, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secret, ".claude.json"), []byte(`{"projects":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// No real settings file may be touched.
	t.Setenv("HOME", t.TempDir())
	env := ade.Env{"CLAUDE_CONFIG_DIR": secret}
	files, err := trust.DefaultFiles(env.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if ws, err := websocket.Accept(w, req, nil); err == nil {
			accepted <- ws
		}
	}))
	defer server.Close()
	var logged bytes.Buffer
	var logMu sync.Mutex
	tool := fake.New()
	tool.StartErr = errors.New("claude: cannot read " + secret + "/settings.json")
	var asked [][]string
	var askedMu sync.Mutex
	repo := gitRepo(t)
	r := &Runner{
		URL: server.URL, Tool: "fake", ADEs: []string{"claude", "pi"}, Env: env, State: State{Dir: t.TempDir()}, Adapter: tool,
		Log: slog.New(slog.NewTextHandler(&lockedWriter{w: &logged, mu: &logMu}, nil)), Trust: files,
		ModelExec: func(_ context.Context, argv []string) ([]byte, error) {
			askedMu.Lock()
			asked = append(asked, argv)
			askedMu.Unlock()
			return nil, errors.New("exit status 1: no config in " + secret)
		},
		Finish: func(_ context.Context, _ Job, _ string, output func(string)) error {
			output("test passed with " + secret)
			return errors.New("deploy failed: " + secret + " is read-only")
		},
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = r.Run(ctx) }()
	defer func() { cancel(); <-done }()
	ws := <-accepted
	defer ws.CloseNow()
	var sent []string
	read := func(until func(Message) bool) {
		t.Helper()
		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			sent = append(sent, string(data))
			var msg Message
			if json.Unmarshal(data, &msg) == nil && until(msg) {
				return
			}
		}
	}
	send := func(msg Message) {
		t.Helper()
		if err := wsjson.Write(ctx, ws, msg); err != nil {
			t.Fatal(err)
		}
	}
	read(func(m Message) bool { return m.T == TypeHello })
	read(func(m Message) bool { return m.T == TypeModels })
	send(Message{T: TypeTrust, ID: "t1", Body: repo})
	read(func(m Message) bool { return m.T == TypeTrusted })
	job := &Job{Run: "0193a000-0000-7000-8000-000000000001", Issue: "LIB-1", ADE: "claude", Branch: "mt/lib-1", BaseBranch: "main", Repo: repo, Brief: brief.Brief{Issue: brief.Issue{Key: "LIB-1"}}}
	send(Message{T: TypeStart, Job: job, Token: "run-token"})
	read(func(m Message) bool { return m.T == TypeState && m.State == "failed" })
	job.Run = "0193a000-0000-7000-8000-000000000002"
	send(Message{T: TypeFinish, Job: job})
	read(func(m Message) bool { return m.T == TypeState && m.State == "failed" })

	if !slices.ContainsFunc(asked, func(argv []string) bool { return slices.Contains(argv, "CLAUDE_CONFIG_DIR="+secret) }) {
		t.Fatalf("detection ran without [env]: %q", asked)
	}
	if data, _ := os.ReadFile(filepath.Join(secret, ".claude.json")); !strings.Contains(string(data), "hasTrustDialogAccepted") {
		t.Fatalf("trust not registered in the [env] folder: %s", data)
	}
	all := strings.Join(sent, "\n")
	if !strings.Contains(all, "$CLAUDE_CONFIG_DIR") {
		t.Fatalf("expected the redacted name in what was sent:\n%s", all)
	}
	logMu.Lock()
	defer logMu.Unlock()
	for name, text := range map[string]string{"server": all, "log": logged.String()} {
		if strings.Contains(text, secret) || strings.Contains(text, "7f3a") {
			t.Fatalf("[env] value reached the %s:\n%s", name, text)
		}
	}
}

type lockedWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
