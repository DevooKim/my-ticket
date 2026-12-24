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
		"[env]\nHC_SOCKET = \"/x\"\n", "[env]\nTERN_SOCKET = \"/x\"\n", "[env]\nA = bare\n", "[env]\nA = \"1\"\nA = \"2\"\n", "[env]\n[env]\n",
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

func TestBranchOfAnotherRunner(t *testing.T) {
	ctx := context.Background()
	repo := gitRepo(t)
	mine, theirs := State{Dir: t.TempDir()}, State{Dir: t.TempDir()}

	// Another runner creates the branch and leaves a live run on it: refused.
	if _, reason := prepareWorktree(ctx, repo, theirs.Worktree("LIB-1"), "mt/lib-1", "main", testOwner); reason != "" {
		t.Fatal(reason)
	}
	liveRun := "01938240-6c00-7000-8000-0000000000aa"
	if err := theirs.Save(RunFile{Run: liveRun, Issue: "LIB-1", Worktree: theirs.Worktree("LIB-1"), Branch: "mt/lib-1"}); err != nil {
		t.Fatal(err)
	}
	if _, reason := prepareWorktree(ctx, repo, mine.Worktree("LIB-1"), "mt/lib-1", "main", testOwner); !strings.Contains(reason, "다른 실행이 사용 중") || !strings.Contains(reason, theirs.Worktree("LIB-1")) {
		t.Fatalf("live run worktree: %q", reason)
	}
	// The run there is being canceled by the same change: it ends a moment
	// later and the branch is carried over.
	waiting := testOwner
	waiting.wait = 5 * time.Second
	go func() {
		time.Sleep(500 * time.Millisecond)
		file, _ := theirs.Load(liveRun)
		file.Ended = true
		_ = theirs.Save(file)
	}()
	meanwhile := State{Dir: t.TempDir()}.Worktree("LIB-1")
	if _, reason := prepareWorktree(ctx, repo, meanwhile, "mt/lib-1", "main", waiting); reason != "" {
		t.Fatalf("run ending meanwhile: %q", reason)
	}
	// Back to their worktree for the cases below.
	if _, err := git(ctx, repo, "worktree", "remove", meanwhile); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, repo, "worktree", "add", theirs.Worktree("LIB-1"), "mt/lib-1"); err != nil {
		t.Fatal(err)
	}
	if err := theirs.Remove(liveRun); err != nil {
		t.Fatal(err)
	}

	// Idle other-runner worktree with uncommitted changes: refused with path and guidance.
	if err := os.WriteFile(filepath.Join(theirs.Worktree("LIB-1"), "wip.txt"), []byte("wip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, reason := prepareWorktree(ctx, repo, mine.Worktree("LIB-1"), "mt/lib-1", "main", testOwner); !strings.Contains(reason, "커밋하지 않은 변경이 남은 워크트리") || !strings.Contains(reason, theirs.Worktree("LIB-1")) {
		t.Fatalf("dirty other worktree: %q", reason)
	}
	if err := os.Remove(filepath.Join(theirs.Worktree("LIB-1"), "wip.txt")); err != nil {
		t.Fatal(err)
	}

	// Clean, idle other-runner worktree: removed and branch is carried over.
	carried, reason := prepareWorktree(ctx, repo, mine.Worktree("LIB-1"), "mt/lib-1", "main", testOwner)
	if reason != "" || !carried {
		t.Fatalf("clean other worktree: carried=%v reason=%q", carried, reason)
	}
	if _, err := os.Stat(theirs.Worktree("LIB-1")); !os.IsNotExist(err) {
		t.Fatalf("expected old worktree to be removed, err=%v", err)
	}

	// Detached branch (no worktree checked out): reused directly.
	if _, err := git(ctx, repo, "worktree", "remove", "--force", mine.Worktree("LIB-1")); err != nil {
		t.Fatal(err)
	}
	carried, reason = prepareWorktree(ctx, repo, theirs.Worktree("LIB-1"), "mt/lib-1", "main", testOwner)
	if reason != "" || !carried {
		t.Fatalf("detached branch reuse: carried=%v reason=%q", carried, reason)
	}

	// Cleanup forgets the owner with the branch.
	if err := cleanup(ctx, repo, theirs.Worktree("LIB-1"), "mt/lib-1"); err != nil {
		t.Fatal(err)
	}
	if owner, err := git(ctx, repo, "config", "--get", ownerKey("mt/lib-1")); err == nil {
		t.Fatalf("owner left after cleanup: %q", owner)
	}

	// A non-runner manual worktree holding the branch is never removed.
	manual := filepath.Join(t.TempDir(), "manual-wt")
	if _, err := git(ctx, repo, "worktree", "add", "-b", "mt/lib-2", manual, "main"); err != nil {
		t.Fatal(err)
	}
	if _, reason := prepareWorktree(ctx, repo, mine.Worktree("LIB-2"), "mt/lib-2", "main", testOwner); !strings.Contains(reason, "다른 워크트리") || !strings.Contains(reason, manual) {
		t.Fatalf("manual worktree: %q", reason)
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

// TestRemoteBranchCarryOverAndCodeMissing verifies that another machine
// fetches mt/<key> from a remote when available, and marks CodeMissing when
// no remote branch exists so the first message tells the agent.
func TestRemoteBranchCarryOverAndCodeMissing(t *testing.T) {
	ctx := context.Background()
	remote := filepath.Join(t.TempDir(), "remote.git")
	if _, err := git(ctx, t.TempDir(), "init", "--bare", remote); err != nil {
		t.Fatal(err)
	}
	machine1 := gitRepo(t)
	if _, err := git(ctx, machine1, "remote", "add", "origin", remote); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, machine1, "push", "-u", "origin", "main"); err != nil {
		t.Fatal(err)
	}
	// Machine 1 commits on mt/web-1 and pushes to remote.
	st1 := State{Dir: t.TempDir()}
	if _, reason := prepareWorktree(ctx, machine1, st1.Worktree("WEB-1"), "mt/web-1", "main", testOwner); reason != "" {
		t.Fatal(reason)
	}
	wt1 := st1.Worktree("WEB-1")
	if err := os.WriteFile(filepath.Join(wt1, "carry.txt"), []byte("from machine 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, wt1, "add", "carry.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, wt1, "commit", "-m", "work on machine 1"); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, wt1, "push", "origin", "mt/web-1"); err != nil {
		t.Fatal(err)
	}

	// Machine 2 clones the bare remote (no local mt/web-1 branch).
	machine2 := filepath.Join(t.TempDir(), "machine2")
	if _, err := git(ctx, t.TempDir(), "clone", remote, machine2); err != nil {
		t.Fatal(err)
	}
	st2 := State{Dir: t.TempDir()}
	// A first attempt has nothing to carry over and does not ask the remote.
	machine3 := filepath.Join(t.TempDir(), "machine3")
	if _, err := git(ctx, t.TempDir(), "clone", remote, machine3); err != nil {
		t.Fatal(err)
	}
	first := testOwner
	first.prior = false
	if carried, reason := prepareWorktree(ctx, machine3, State{Dir: t.TempDir()}.Worktree("WEB-1"), "mt/web-1", "main", first); reason != "" || carried {
		t.Fatalf("first attempt: carried=%v reason=%q", carried, reason)
	}
	carried, reason := prepareWorktree(ctx, machine2, st2.Worktree("WEB-1"), "mt/web-1", "main", testOwner)
	if reason != "" || !carried {
		t.Fatalf("remote carry over: carried=%v reason=%q", carried, reason)
	}
	data, err := os.ReadFile(filepath.Join(st2.Worktree("WEB-1"), "carry.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "from machine 1" {
		t.Fatalf("expected commit from machine 1, got %q err=%v", string(data), err)
	}

	// For WEB-2 (no remote branch), machine 2 starts fresh from main and sets CodeMissing.
	carried, reason = prepareWorktree(ctx, machine2, st2.Worktree("WEB-2"), "mt/web-2", "main", testOwner)
	if reason != "" || carried {
		t.Fatalf("fresh branch: carried=%v reason=%q", carried, reason)
	}
	msg := FirstMessage(Job{
		Issue: "WEB-2",
		Brief: brief.Brief{
			Issue:       brief.Issue{Key: "WEB-2", Title: "새 작업"},
			Previous:    &brief.Attempt{Attempt: 1, State: "canceled", Summary: "중간 저장"},
			CodeMissing: !carried,
		},
	})
	if !strings.Contains(msg, "이전 시도의 코드가 이 기기로 넘어오지 않아 기준 브랜치에서 새로 시작한다.") {
		t.Fatalf("first message missing code-missing note:\n%s", msg)
	}
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// testOwner is a default runner of one server preparing a later attempt.
var testOwner = branchOwner{server: "http://mt.test", legacy: true, prior: true}

// Two workspaces on one machine can get the same issue key from two servers
// (SPEC §8.4): a branch made for one server's issue is never carried over by
// the other's runner, while a branch made before 0.4.0 keeps the earlier rule.
func TestBranchOfAnotherServer(t *testing.T) {
	ctx := context.Background()
	repo := gitRepo(t)
	work, home := State{Dir: t.TempDir()}, State{Dir: t.TempDir()}
	workOwner := branchOwner{server: "http://work.test", prior: true}
	homeOwner := branchOwner{server: "http://home.test", prior: true}
	if _, reason := prepareWorktree(ctx, repo, work.Worktree("LIB-1"), "mt/lib-1", "main", workOwner); reason != "" {
		t.Fatal(reason)
	}
	if _, err := git(ctx, repo, "worktree", "remove", work.Worktree("LIB-1")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		owner branchOwner
		want  string
	}{
		{"other server, retried", homeOwner, "다른 서버의 러너가 만든 브랜치"},
		{"other server, first attempt", branchOwner{server: "http://home.test"}, "다른 서버의 러너가 만든 브랜치"},
	} {
		if _, reason := prepareWorktree(ctx, repo, home.Worktree("LIB-1"), "mt/lib-1", "main", tc.owner); !strings.Contains(reason, tc.want) {
			t.Errorf("%s: %q", tc.name, reason)
		}
	}
	// The same server's other runner carries it over.
	other := State{Dir: t.TempDir()}
	if carried, reason := prepareWorktree(ctx, repo, other.Worktree("LIB-1"), "mt/lib-1", "main", workOwner); reason != "" || !carried {
		t.Fatalf("same server: carried=%v reason=%q", carried, reason)
	}

	// A branch with no server record (made before 0.4.0) is the default
	// runner's; a workspace runner refuses it as before.
	if _, err := git(ctx, repo, "branch", "mt/lib-2", "main"); err != nil {
		t.Fatal(err)
	}
	if _, reason := prepareWorktree(ctx, repo, home.Worktree("LIB-2"), "mt/lib-2", "main", homeOwner); !strings.Contains(reason, "다른 러너가 만든 브랜치일 수 있음") {
		t.Fatalf("legacy branch on a workspace runner: %q", reason)
	}
	legacy := branchOwner{server: "http://home.test", legacy: true, prior: true}
	if _, reason := prepareWorktree(ctx, repo, home.Worktree("LIB-2"), "mt/lib-2", "main", legacy); reason != "" {
		t.Fatalf("legacy branch on the default runner: %q", reason)
	}
	if got, _ := git(ctx, repo, "config", "--get", serverKey("mt/lib-2")); got != "http://home.test" {
		t.Fatalf("server not recorded: %q", got)
	}
}

// A closed issue's leftover branch goes when it is in base, also after a
// squash, and stays when it has work base does not.
func TestCleanupClosedKeepsOnlyUnmergedBranches(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		squash bool
		merge  bool
		gone   bool
	}{
		{"merge commit", false, true, true},
		{"squash", true, true, true},
		{"not merged", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitRepo(t)
			worktree := State{Dir: t.TempDir()}.Worktree("LIB-1")
			if _, reason := prepareWorktree(ctx, repo, worktree, "mt/lib-1", "main", testOwner); reason != "" {
				t.Fatal(reason)
			}
			if err := os.WriteFile(filepath.Join(worktree, "work.txt"), []byte("work\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"add", "work.txt"}, {"-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "work"}} {
				if _, err := git(ctx, worktree, args...); err != nil {
					t.Fatal(err)
				}
			}
			if tc.merge {
				args := []string{"merge", "--no-ff", "--no-edit", "mt/lib-1"}
				if tc.squash {
					args = []string{"merge", "--squash", "mt/lib-1"}
				}
				if _, err := git(ctx, repo, args...); err != nil {
					t.Fatal(err)
				}
				if tc.squash {
					if _, err := git(ctx, repo, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "LIB-1"); err != nil {
						t.Fatal(err)
					}
				}
			}
			body, err := cleanupClosed(ctx, repo, worktree, "mt/lib-1", "main")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(worktree); !os.IsNotExist(err) {
				t.Fatalf("worktree left: %v", err)
			}
			_, missing := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/mt/lib-1")
			if gone := missing != nil; gone != tc.gone {
				t.Fatalf("branch gone = %v, want %v (body %q)", gone, tc.gone, body)
			}
		})
	}
}
