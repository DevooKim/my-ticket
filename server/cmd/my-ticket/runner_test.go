package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

	"github.com/coder/websocket"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/adapter/fake"
	"my-ticket/server/internal/ade"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/github"
	"my-ticket/server/internal/mutate"
	"my-ticket/server/internal/runner"
	"my-ticket/server/internal/runner/hub"
	mtsync "my-ticket/server/internal/sync"
	"my-ticket/server/internal/trust"
)

const seedBot = "01938240-6c00-7000-8000-000000000002"

// idleAfter keeps the idle reminder quick in tests.
const idleAfter = 50 * time.Millisecond
const screenEvery = 20 * time.Millisecond

type runnerFixture struct {
	t        *testing.T
	conn     *sql.DB
	store    *mtsync.Store
	hub      *hub.Hub
	auth     *auth.Auth
	server   *httptest.Server
	human    string
	runnerID string
	token    string
	project  string
	state    runner.State
	home     string
	tool     *fake.Adapter
	issues   int
	// gh stands in for the runner machine's gh; nil runs the real one.
	gh *github.Client
	// idleAfter overrides the package idleAfter when set.
	idleAfter time.Duration
	// maxPoll caps the pull request check interval; zero keeps the default.
	maxPoll time.Duration
	// modelExec answers the runner's model detection; nil answers that no ADE can be asked.
	modelExec ade.Exec
	// trust names temporary ADE settings files; zero registers nothing.
	trust trust.Files
}

func newID(t testing.TB) string {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	return id.String()
}

// gitRepo makes a repository with one commit on main, isolated from user git config.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("fake\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "README.md"}, {"commit", "-q", "-m", "init"}} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return dir
}

// approves reads the finish modes tests name: review waits for approval,
// merge and deploy go on without it (SPEC §6.4 0.4.0).
func approves(finish string) bool { return finish == "review" }

func newRunnerFixture(t *testing.T, finish string) *runnerFixture {
	t.Helper()
	return newRunnerFixtureWith(t, finish, nil)
}

// newRunnerFixtureWith lets more routes join the API before it serves.
func newRunnerFixtureWith(t *testing.T, finish string, more func(*sql.DB, huma.API)) *runnerFixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	hash, err := bcrypt.GenerateFromPassword([]byte(rand.Text()), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(t.Context(), conn, string(hash), rand.Text()+rand.Text())
	if err != nil {
		t.Fatal(err)
	}
	store := mtsync.New(conn)
	router, schema, h := newRouter(conn, store, a, t.TempDir(), testBuild)
	if more != nil {
		more(conn, schema)
	}
	h.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	h.Timeout = 3 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { h.Run(ctx); close(done) }()
	server := httptest.NewServer(router)
	t.Cleanup(func() { server.Close(); cancel(); <-done })

	f := &runnerFixture{t: t, conn: conn, store: store, hub: h, auth: a, server: server, state: runner.State{Dir: t.TempDir()}, tool: fake.New()}
	f.human = rand.Text()
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO api_tokens (id, hash, actor_id) VALUES (?, ?, ?)`, newID(t), a.Hash(f.human), mutate.SeedActorID); err != nil {
		t.Fatal(err)
	}
	var created struct{ ID, Token string }
	f.call(http.MethodPost, "/api/runners", f.human, map[string]string{"name": "test-runner"}, &created, http.StatusCreated)
	f.runnerID, f.token = created.ID, created.Token
	f.project = newID(t)
	f.mutate("project.create", map[string]any{"id": f.project, "name": "Fake", "key": "TEST", "color": "blue"})
	f.mutate("run_setting.set", map[string]any{"project_id": f.project, "patch": map[string]any{"approve": approves(finish)}})
	f.mutate("setting.set", map[string]any{"key": "max_running", "value": 10})
	return f
}

func (f *runnerFixture) call(method, path, token string, body, out any, status ...int) {
	f.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, f.server.URL+path, reader)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.server.Client().Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	want := http.StatusOK
	if len(status) > 0 {
		want = status[0]
	}
	if resp.StatusCode != want {
		f.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			f.t.Fatalf("decode %s: %v", path, err)
		}
	}
}

func (f *runnerFixture) mutate(name string, args map[string]any) {
	f.t.Helper()
	var out struct{ Results []mutate.Result }
	f.call(http.MethodPost, "/api/mutations", f.human, map[string]any{"mutations": []any{
		map[string]any{"id": newID(f.t), "name": name, "args": args},
	}}, &out)
	if len(out.Results) != 1 || !out.Results[0].OK {
		f.t.Fatalf("%s: %+v", name, out.Results)
	}
}

func (f *runnerFixture) setRepo(path string) {
	f.t.Helper()
	f.mutate("project.repo.set", map[string]any{"id": newID(f.t), "project_id": f.project, "runner_id": f.runnerID, "path": path})
}

// assign creates a todo issue for the bot and returns its ID.
func (f *runnerFixture) assign(bot string) string {
	f.t.Helper()
	issue := newID(f.t)
	f.mutate("issue.create", map[string]any{"id": issue, "project_id": f.project, "title": "Fake issue", "status": "todo", "assignee_id": bot})
	f.issues++
	return issue
}

func (f *runnerFixture) run(issue string) db.Run {
	f.t.Helper()
	var id string
	if err := f.conn.QueryRowContext(f.t.Context(), `SELECT id FROM runs WHERE issue_id = ? ORDER BY attempt DESC LIMIT 1`, issue).Scan(&id); err != nil {
		f.t.Fatalf("run for issue: %v", err)
	}
	run, err := db.New(f.conn).GetRun(f.t.Context(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return run
}

func (f *runnerFixture) waitState(issue, state string) db.Run {
	f.t.Helper()
	var run db.Run
	eventually(f.t, func() bool { run = f.run(issue); return run.State == state }, func() string {
		return "run state " + run.State + " (" + run.Error.String + "), want " + state
	})
	return run
}

func eventually(t *testing.T, ok func() bool, msg func() string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal(msg())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type finishCall struct {
	job      runner.Job
	worktree string
}

// machine is one runner's side: its token, state folder and terminals.
type machine struct {
	id, token string
	state     runner.State
	tool      *fake.Adapter
}

// startRunner runs a runner until the returned stop is called. A nil
// finished keeps the runner's real finish steps.
func (f *runnerFixture) startRunner(ades []string, finished chan<- finishCall) func() {
	f.t.Helper()
	return f.startMachine(machine{id: f.runnerID, token: f.token, state: f.state, tool: f.tool}, ades, finished)
}

// startMachine is startRunner for any registered runner.
func (f *runnerFixture) startMachine(m machine, ades []string, finished chan<- finishCall) func() {
	f.t.Helper()
	r := &runner.Runner{
		URL: f.server.URL, Token: m.token, Name: "test-runner", Tool: "fake", ADEs: ades, Version: runnerBuild.String(),
		State: m.state, HomeDir: f.home, Adapter: m.tool, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		PingEvery: 50 * time.Millisecond, Timeout: 3 * time.Second, Backoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
		IdleAfter: cmp.Or(f.idleAfter, idleAfter), ScreenEvery: screenEvery, GitHub: f.gh, PollEvery: 20 * time.Millisecond, MaxPollEvery: f.maxPoll,
		ModelExec: f.modelExec, Trust: f.trust,
	}
	if r.ModelExec == nil {
		r.ModelExec = func(context.Context, []string) ([]byte, error) { return nil, errors.New("not available in tests") }
	}
	if finished != nil {
		r.Finish = func(_ context.Context, job runner.Job, worktree string, _ func(string)) error {
			finished <- finishCall{job, worktree}
			return nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = r.Run(ctx); close(done) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			<-done
			// Wait until the server has dropped the socket, as after a real restart.
			eventually(f.t, func() bool { return !f.connectedAs(m.token) }, func() string { return "runner still connected" })
		})
	}
	f.t.Cleanup(stop)
	eventually(f.t, func() bool { return f.connectedAs(m.token) }, func() string { return "runner did not connect" })
	return stop
}

// connected reports the server's view; a deleted runner counts as gone.
func (f *runnerFixture) connected() bool { return f.connectedAs(f.token) }

func (f *runnerFixture) connectedAs(token string) bool {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, f.server.URL+"/api/runner", nil)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.server.Client().Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	var self struct{ Connected bool }
	return resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&self) == nil && self.Connected
}

func (f *runnerFixture) terminal(address string) fake.Terminal {
	for _, term := range f.tool.Terminals() {
		if term.Address == address {
			return term
		}
	}
	f.t.Fatalf("no terminal %s", address)
	return fake.Terminal{}
}

// listing returns every path under dir except git's own metadata.
func listing(t *testing.T, dir string) []string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return paths
}

func runStates(t *testing.T, conn *sql.DB, run string) []string {
	t.Helper()
	rows, err := conn.QueryContext(t.Context(), `SELECT json_extract(row, '$.state') FROM changes WHERE entity = 'runs' AND entity_id = ? ORDER BY seq`, run)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var states []string
	for rows.Next() {
		var state string
		if err := rows.Scan(&state); err != nil {
			t.Fatal(err)
		}
		if len(states) == 0 || states[len(states)-1] != state {
			states = append(states, state)
		}
	}
	return states
}

func TestRunnerRunsQueuedIssueToTheEnd(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	repo := gitRepo(t)
	f.setRepo(repo)
	before := listing(t, repo)
	finished := make(chan finishCall, 1)
	f.startRunner([]string{"claude"}, finished)

	var self struct {
		Tool, ADEs string
		LastSeenAt *string `json:"last_seen_at"`
	}
	// The socket counts as connected a moment before its hello is stored.
	eventually(t, func() bool {
		f.call(http.MethodGet, "/api/runner", f.token, nil, &self)
		return self.Tool == "fake" && self.ADEs == `["claude"]` && self.LastSeenAt != nil
	}, func() string { return fmt.Sprintf("runner hello not recorded: %+v", self) })

	issue := f.assign(seedBot)
	run := f.waitState(issue, "running")
	if run.Branch.String != "mt/test-1" || run.BaseBranch.String != "main" || run.Tool.String != "fake" || run.RunnerID.String != f.runnerID {
		t.Fatalf("run assignment: %+v", run)
	}
	var status string
	if err := f.conn.QueryRow(`SELECT status FROM issues WHERE id = ?`, issue).Scan(&status); err != nil || status != "in_progress" {
		t.Fatalf("issue status %q: %v", status, err)
	}
	term := f.terminal(run.Terminal.String)
	worktree := f.state.Worktree("TEST-1")
	if term.Job.Worktree != worktree || term.Job.ADE != "claude" || term.Job.Model != "opus" || term.Job.Issue != "TEST-1" {
		t.Fatalf("adapter job: %+v", term.Job)
	}
	head, err := exec.Command("git", "-C", worktree, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != "mt/test-1" {
		t.Fatalf("worktree branch %q: %v", head, err)
	}

	// The run file pairs the worktree with the run and holds a bot token, owner-only.
	file, err := f.state.FindByDir(filepath.Join(worktree))
	if err != nil || file.Run != run.ID || file.Token == "" || file.Terminal != run.Terminal.String {
		t.Fatalf("run file: %+v %v", file, err)
	}
	for path, want := range map[string]fs.FileMode{
		filepath.Join(f.state.Dir, "runs", run.ID+".json"): 0o600,
		filepath.Join(f.state.Dir, "runs"):                 0o700,
	} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s mode: %v %v", path, info.Mode(), err)
		}
	}
	var me []map[string]any
	f.call(http.MethodGet, "/api/v1/issues", file.Token, nil, &me)
	f.call(http.MethodGet, "/api/runner", file.Token, nil, nil, http.StatusUnauthorized)

	// Nothing lands in the repository folder.
	if after := listing(t, repo); !slices.Equal(before, after) {
		t.Fatalf("repository changed: %v -> %v", before, after)
	}
	if out, err := exec.Command("git", "-C", repo, "status", "--porcelain").Output(); err != nil || len(out) != 0 {
		t.Fatalf("repository status %q: %v", out, err)
	}

	if err := f.hub.Deliver(t.Context(), run.ID, "답변"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return slices.Contains(f.terminal(run.Terminal.String).Delivered, "답변") },
		func() string { return "deliver did not reach the terminal" })

	// mt done moves a merge project's run to finishing; the runner's finish steps end it.
	var done struct{ State string }
	f.call(http.MethodPost, "/api/agent/done", file.Token, map[string]string{"summary": "구현 끝"}, &done)
	if done.State != "finishing" {
		t.Fatalf("done state %q", done.State)
	}
	select {
	case call := <-finished:
		if call.job.Run != run.ID || call.worktree != worktree || call.job.Repo != repo {
			t.Fatalf("finish call: %+v", call)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("finish was not sent")
	}
	f.waitState(issue, "succeeded")
	if err := f.conn.QueryRow(`SELECT status FROM issues WHERE id = ?`, issue).Scan(&status); err != nil || status != "done" {
		t.Fatalf("issue status %q: %v", status, err)
	}
	want := []string{"queued", "starting", "running", "finishing", "succeeded"}
	if got := runStates(t, f.conn, run.ID); !slices.Equal(got, want) {
		t.Fatalf("run states %v, want %v", got, want)
	}
	eventually(t, func() bool { _, err := f.state.Load(run.ID); return err != nil }, func() string { return "run file kept" })
	f.call(http.MethodGet, "/api/v1/issues", file.Token, nil, nil, http.StatusUnauthorized)
}

func TestRunnerRestartKeepsRunStates(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	finished := make(chan finishCall, 4)
	stop := f.startRunner([]string{"claude"}, finished)
	alive, exited, canceled := f.assign(seedBot), f.assign(seedBot), f.assign(seedBot)
	aliveRun := f.waitState(alive, "running")
	exitedRun := f.waitState(exited, "running")
	canceledRun := f.waitState(canceled, "running")
	stop()

	// While the runner is off: one agent quits, one run is canceled, one issue is assigned.
	f.tool.Exit(exitedRun.Terminal.String)
	f.mutate("run.cancel", map[string]any{"id": canceledRun.ID})
	if !f.terminal(canceledRun.Terminal.String).Alive {
		t.Fatal("cancel reached a stopped runner")
	}
	// Its runner is away, so the run waits in the queue (SPEC §8.2).
	later := f.assign(seedBot)
	if run := f.waitState(later, "queued"); run.RunnerID.Valid {
		t.Fatalf("run assigned without a runner: %+v", run)
	}

	f.startRunner([]string{"claude"}, finished)
	if run := f.waitState(alive, "running"); run.Terminal != aliveRun.Terminal {
		t.Fatalf("live run changed terminal: %+v", run)
	}
	if run := f.waitState(exited, "failed"); run.Error.String != mutate.ReasonExited {
		t.Fatalf("exited run error %q", run.Error.String)
	}
	f.waitState(canceled, "canceled")
	eventually(t, func() bool { return !f.terminal(canceledRun.Terminal.String).Alive },
		func() string { return "canceled terminal still alive" })
	f.waitState(later, "running")
	eventually(t, func() bool {
		files, _ := f.state.List()
		return len(files) == 2
	}, func() string { files, _ := f.state.List(); return fmt.Sprintf("run files: %+v", files) })

	// The live run is watched again after the restart.
	f.tool.Exit(aliveRun.Terminal.String)
	if run := f.waitState(alive, "failed"); run.Error.String != mutate.ReasonExited {
		t.Fatalf("watched run error %q", run.Error.String)
	}
}

// crashBeforeSavingAddress leaves what a runner that dies after the tool
// opened a terminal and before the address was saved leaves: a live terminal,
// a starting run, and a run file with no address. It returns the run and the
// orphan's address, with the runner stopped.
func (f *runnerFixture) crashBeforeSavingAddress(finished chan<- finishCall) (db.Run, string, string) {
	f.t.Helper()
	f.tool.CrashAfterStart(true)
	stop := f.startRunner([]string{"claude"}, finished)
	issue := f.assign(seedBot)
	eventually(f.t, func() bool { return len(f.tool.Terminals()) == 1 }, func() string { return "terminal not started" })
	crashed := f.run(issue)
	if crashed.State != "starting" || crashed.Terminal.Valid {
		f.t.Fatalf("run before the crash: %+v", crashed)
	}
	orphan := f.tool.Terminals()[0].Address
	stop()
	file, err := f.state.Load(crashed.ID)
	if err != nil || file.Terminal != "" {
		f.t.Fatalf("expected a run file without an address after shutdown: terminal=%q, err=%v", file.Terminal, err)
	}
	if run := f.run(issue); run.State != "starting" {
		f.t.Fatalf("run after shutdown: %+v", run)
	}
	f.tool.CrashAfterStart(false)
	return crashed, issue, orphan
}

// The restarted run must close the orphan first: its name is still taken.
func TestRunnerRestartClosesTerminalLeftBeforeItsAddressWasSaved(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo := gitRepo(t)
	f.setRepo(repo)
	finished := make(chan finishCall, 1)
	crashed, issue, orphan := f.crashBeforeSavingAddress(finished)

	f.startRunner([]string{"claude"}, finished)
	run := f.waitState(issue, "running")
	if run.ID != crashed.ID || !run.Terminal.Valid || run.Terminal.String == orphan {
		t.Fatalf("run after restart: %+v, orphan %s", run, orphan)
	}
	if old := f.terminal(orphan); old.Alive || !old.Removed {
		t.Fatalf("orphan terminal left: %+v", old)
	}
	if now := f.terminal(run.Terminal.String); !now.Alive || now.Job.Run != run.ID {
		t.Fatalf("new terminal: %+v", now)
	}
}

// A run canceled while the runner was away is not started again, so only the
// runner's cancel can close the orphan.
func TestRunnerCancelClosesTerminalLeftBeforeItsAddressWasSaved(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo := gitRepo(t)
	f.setRepo(repo)
	finished := make(chan finishCall, 1)
	crashed, issue, orphan := f.crashBeforeSavingAddress(finished)
	f.mutate("run.cancel", map[string]any{"id": crashed.ID})

	f.startRunner([]string{"claude"}, finished)
	f.waitState(issue, "canceled")
	eventually(t, func() bool { return !f.terminal(orphan).Alive }, func() string { return "orphan terminal still alive" })
	eventually(t, func() bool { files, _ := f.state.List(); return len(files) == 0 },
		func() string { files, _ := f.state.List(); return fmt.Sprintf("run files: %+v", files) })
}

func TestRunnerFailsRunsItCannotStart(t *testing.T) {
	notGit := t.TempDir()
	tests := []struct {
		name   string
		repo   func(t *testing.T) string
		ade    string
		reason string
	}{
		{"no repository path", func(*testing.T) string { return "" }, "claude", mutate.ReasonNoRepo},
		{"missing folder", func(*testing.T) string { return filepath.Join(notGit, "missing") }, "claude", "저장소 폴더 없음: "},
		{"not a git repository", func(*testing.T) string { return notGit }, "claude", "git 저장소 아님: "},
		{"repository subfolder", func(t *testing.T) string {
			sub := filepath.Join(gitRepo(t), "sub")
			if err := os.Mkdir(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			return sub
		}, "claude", "git 저장소 최상위 폴더 아님: "},
		{"ADE not on runner", func(t *testing.T) string { return gitRepo(t) }, "pi", mutate.ReasonNoADE + "pi"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t, "review")
			if path := tt.repo(t); path != "" {
				f.setRepo(path)
			}
			bot := seedBot
			if tt.ade != "claude" {
				bot = newID(t)
				f.mutate("bot.create", map[string]any{"id": bot, "name": "pi-bot", "ade": tt.ade, "role": "worker", "scope": "commit"})
			}
			f.startRunner([]string{"claude"}, make(chan finishCall, 1))
			run := f.waitState(f.assign(bot), "failed")
			if !strings.HasPrefix(run.Error.String, tt.reason) {
				t.Fatalf("error %q, want prefix %q", run.Error.String, tt.reason)
			}
			if files, _ := f.state.List(); len(files) != 0 || len(f.tool.Terminals()) != 0 {
				t.Fatalf("failed run left state: %v %v", files, f.tool.Terminals())
			}
			if _, err := os.Stat(f.state.Worktree("TEST-1")); err == nil {
				t.Fatal("failed run left a worktree")
			}
		})
	}
}

func TestRunnerTokensStayOnRunnerRoutes(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.call(http.MethodGet, "/api/sync/bootstrap", f.token, nil, nil, http.StatusUnauthorized)
	f.call(http.MethodPost, "/api/mutations", f.token, map[string]any{"mutations": []any{}}, nil, http.StatusUnauthorized)
	f.call(http.MethodGet, "/api/runner", f.human, nil, nil, http.StatusUnauthorized)
	f.call(http.MethodPost, "/api/runners", f.token, map[string]string{"name": "x"}, nil, http.StatusUnauthorized)
	header := http.Header{"Authorization": {"Bearer " + f.human}}
	if _, resp, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(f.server.URL, "http")+"/api/runner/ws", &websocket.DialOptions{HTTPHeader: header}); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("human token opened the runner socket: %v", err)
	}

	// Bots cannot point a runner at another folder.
	botToken := rand.Text()
	if _, err := f.conn.Exec(`INSERT INTO api_tokens (id, hash, actor_id) VALUES (?, ?, ?)`, newID(t), f.auth.Hash(botToken), seedBot); err != nil {
		t.Fatal(err)
	}
	var out struct{ Results []mutate.Result }
	f.call(http.MethodPost, "/api/mutations", botToken, map[string]any{"mutations": []any{map[string]any{
		"id": newID(t), "name": "project.repo.set",
		"args": map[string]any{"id": newID(t), "project_id": f.project, "runner_id": f.runnerID, "path": "/fake"},
	}}}, &out)
	if len(out.Results) != 1 || out.Results[0].OK {
		t.Fatalf("bot set a repository path: %+v", out.Results)
	}

	// Deleting the runner revokes its token and deletes its bots, which cancels their runs.
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue := f.assign(seedBot)
	f.waitState(issue, "running")
	f.call(http.MethodDelete, "/api/runners/"+f.runnerID, f.human, nil, nil, http.StatusNoContent)
	f.call(http.MethodGet, "/api/runner", f.token, nil, nil, http.StatusUnauthorized)
	f.waitState(issue, "canceled")
	var deleted bool
	if err := f.conn.QueryRow(`SELECT deleted_at IS NOT NULL FROM bots WHERE actor_id = ?`, seedBot).Scan(&deleted); err != nil || !deleted {
		t.Fatalf("bot of the deleted runner: deleted %t, %v", deleted, err)
	}
}

func TestRunnerFollowsTerminalStatus(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue := f.assign(seedBot)
	run := f.waitState(issue, "running")
	address := run.Terminal.String

	// A dialog only a person can answer parks the run and records what it asks.
	f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
	f.tool.Emit(address, adapter.Event{Kind: adapter.Blocked, Detail: "trust this folder\n\nYes, I trust this folder"})
	f.waitState(issue, "waiting")
	// A second dialog after the first is recorded too.
	f.tool.Emit(address, adapter.Event{Kind: adapter.Blocked, Detail: "Allow this command?"})
	var events []string
	eventually(t, func() bool {
		events = nil
		rows, err := f.conn.QueryContext(t.Context(), `SELECT type || ': ' || body FROM run_events WHERE run_id = ? ORDER BY n`, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var event string
			if err := rows.Scan(&event); err != nil {
				t.Fatal(err)
			}
			events = append(events, event)
		}
		return len(events) == 2
	}, func() string { return fmt.Sprintf("run events %q", events) })
	if !slices.Equal(events, []string{"question: trust this folder\n\nYes, I trust this folder", "question: Allow this command?"}) {
		t.Fatalf("run events %q", events)
	}
	f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
	f.waitState(issue, "running")

	// An ADE error fails the run with its reason and closes the terminal.
	f.tool.Emit(address, adapter.Event{Kind: adapter.Failed, Detail: "ADE 오류: rate limited"})
	if run := f.waitState(issue, "failed"); run.Error.String != "ADE 오류: rate limited" {
		t.Fatalf("failed run error %q", run.Error.String)
	}
	eventually(t, func() bool {
		files, _ := f.state.List()
		return !f.terminal(address).Alive && len(files) == 0
	}, func() string { return "failed run still has a terminal or run file" })
	if got := runStates(t, f.conn, run.ID); !slices.Equal(got, []string{"queued", "starting", "running", "waiting", "running", "failed"}) {
		t.Fatalf("run states %v", got)
	}
}
