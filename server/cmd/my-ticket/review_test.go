package main

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/mutate"
)

// gitIn runs git with a fixed identity, as the agent and the person would.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// reviewRepo is a repository the runner can merge in, with a bare origin
// whose refs must never move.
func reviewRepo(t *testing.T) (repo, origin string) {
	t.Helper()
	repo = gitRepo(t)
	gitIn(t, repo, "config", "user.name", "Test")
	gitIn(t, repo, "config", "user.email", "test@example.invalid")
	origin = filepath.Join(t.TempDir(), "origin.git")
	gitIn(t, repo, "clone", "-q", "--bare", repo, origin)
	gitIn(t, repo, "remote", "add", "origin", origin)
	return repo, origin
}

func commitFile(t *testing.T, dir, name, body, message string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", name)
	gitIn(t, dir, "-c", "user.name=Agent", "-c", "user.email=agent@example.invalid", "commit", "-q", "-m", message)
}

type notice struct {
	Type, Body string
	InTerminal bool
	Resolved   bool
}

func (f *runnerFixture) notices(issue string) []notice {
	f.t.Helper()
	rows, err := f.conn.QueryContext(f.t.Context(), `SELECT type, body, in_terminal, resolved_at IS NOT NULL FROM notices
		WHERE issue_id = ? ORDER BY created_at, id`, issue)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []notice
	for rows.Next() {
		var n notice
		if err := rows.Scan(&n.Type, &n.Body, &n.InTerminal, &n.Resolved); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func (f *runnerFixture) mutateAs(token, name string, args map[string]any) mutate.Result {
	f.t.Helper()
	var out struct{ Results []mutate.Result }
	f.call(http.MethodPost, "/api/mutations", token, map[string]any{"mutations": []any{
		map[string]any{"id": newID(f.t), "name": name, "args": args},
	}}, &out)
	if len(out.Results) != 1 {
		f.t.Fatalf("%s: %+v", name, out.Results)
	}
	return out.Results[0]
}

func (f *runnerFixture) issueStatus(issue string) string {
	f.t.Helper()
	var status string
	if err := f.conn.QueryRow(`SELECT status FROM issues WHERE id = ?`, issue).Scan(&status); err != nil {
		f.t.Fatal(err)
	}
	return status
}

// toReview starts a run, commits one file in its worktree and calls mt done.
func (f *runnerFixture) toReview(name, body string) (issue, run, token, worktree string) {
	f.t.Helper()
	issue, started, token := f.agentRun()
	worktree = f.state.Worktree(strings.TrimPrefix(started.Branch.String, "mt/"))
	commitFile(f.t, worktree, name, body, "add "+name)
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "파일 추가"}, nil)
	f.waitState(issue, "reviewing")
	return issue, started.ID, token, worktree
}

func TestReviewApproveMerges(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	refs := gitIn(t, origin, "for-each-ref")
	f.startRunner([]string{"claude"}, nil)
	issue, run, runToken, worktree := f.toReview("hello.txt", "hello\n")
	address := f.run(issue).Terminal.String

	if got := f.issueStatus(issue); got != "in_review" {
		t.Fatalf("issue status %s", got)
	}
	if got := f.notices(issue); !slices.Equal(got, []notice{{Type: "review", Body: "파일 추가"}}) {
		t.Fatalf("notices %+v", got)
	}

	// Only the reviewer approves: neither the bot's run token nor a bot API token can.
	botToken := "bot-" + newID(t)
	if _, err := f.conn.Exec(`INSERT INTO api_tokens (id, hash, actor_id) VALUES (?, ?, ?)`, newID(t), f.auth.Hash(botToken), seedBot); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{runToken, botToken} {
		if res := f.mutateAs(token, "issue.approve", map[string]any{"id": issue}); res.OK || res.Error != "only the reviewer can approve" {
			t.Fatalf("approved by a non-reviewer: %+v", res)
		}
	}
	if res := f.mutateAs(f.human, "issue.rework", map[string]any{"id": issue, "body": " "}); res.OK {
		t.Fatalf("rework without feedback: %+v", res)
	}

	f.mutate("issue.approve", map[string]any{"id": issue})
	f.waitState(issue, "succeeded")
	if got := f.issueStatus(issue); got != "done" {
		t.Fatalf("issue status %s", got)
	}
	if got := runStates(t, f.conn, run); !slices.Equal(got, []string{"queued", "starting", "running", "reviewing", "finishing", "succeeded"}) {
		t.Fatalf("run states %v", got)
	}
	// A merge commit on main with the run's file; the run branch and worktree are gone.
	if parents := strings.Fields(gitIn(t, repo, "rev-list", "--parents", "-n", "1", "main")); len(parents) != 3 {
		t.Fatalf("main head is not a merge commit: %v", parents)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "hello.txt")); err != nil || string(data) != "hello\n" {
		t.Fatalf("merged file %q: %v", data, err)
	}
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Fatalf("worktree kept: %v", err)
	}
	if branches := gitIn(t, repo, "branch", "--list", "mt/*"); branches != "" {
		t.Fatalf("run branch kept: %q", branches)
	}
	if got := gitIn(t, origin, "for-each-ref"); got != refs {
		t.Fatalf("origin changed: %s", got)
	}
	if f.terminal(address).Alive {
		t.Fatal("terminal left running after the merge")
	}
	if got := f.notices(issue); len(got) != 1 || !got[0].Resolved {
		t.Fatalf("review notice not resolved: %+v", got)
	}
	if res := f.mutateAs(f.human, "issue.approve", map[string]any{"id": issue}); res.OK {
		t.Fatalf("approved twice: %+v", res)
	}
}

func TestReviewMergeConflictFailsAndRetries(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.startRunner([]string{"claude"}, nil)
	issue, run, _, worktree := f.toReview("README.md", "agent\n")
	commitFile(t, repo, "README.md", "person\n", "edit readme")
	head := gitIn(t, repo, "rev-parse", "main")

	f.mutate("issue.approve", map[string]any{"id": issue})
	failed := f.waitState(issue, "failed")
	if failed.Error.String != "완료 단계 실패: 머지 충돌: README.md" {
		t.Fatalf("failure reason %q", failed.Error.String)
	}
	if got := gitIn(t, repo, "rev-parse", "main"); got != head {
		t.Fatal("main moved after a conflict")
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "MERGE_HEAD")); !os.IsNotExist(err) {
		t.Fatalf("merge left in progress: %v", err)
	}
	if got := gitIn(t, worktree, "rev-parse", "--abbrev-ref", "HEAD"); got != "mt/test-1" {
		t.Fatalf("worktree branch %s", got)
	}
	want := []notice{{Type: "review", Body: "파일 추가", Resolved: true}, {Type: "failed", Body: failed.Error.String}}
	if got := f.notices(issue); !slices.Equal(got, want) {
		t.Fatalf("notices %+v", got)
	}

	// A failed issue does not start again by itself, even when edited.
	f.mutate("issue.update", map[string]any{"id": issue, "patch": map[string]any{"title": "Fake issue 2"}})
	if got := f.run(issue); got.ID != run {
		t.Fatalf("new run without a retry: %+v", got)
	}
	f.mutate("run.retry", map[string]any{"id": run})
	next := f.waitState(issue, "running")
	if next.ID == run || next.Attempt != 2 || next.Branch.String != "mt/test-1" {
		t.Fatalf("retry run %+v", next)
	}
	if got := f.notices(issue); !got[1].Resolved {
		t.Fatalf("failure notice not resolved: %+v", got)
	}
	if got := f.issueStatus(issue); got != "in_progress" {
		t.Fatalf("issue status %s", got)
	}
	message := f.terminal(next.Terminal.String).Job.Message
	if !strings.Contains(message, "## 지난 시도 (시도 1)\n실패: 완료 단계 실패: 머지 충돌: README.md") {
		t.Fatalf("first message lacks the failure:\n%s", message)
	}
}

func TestReworkContinuesInTheSameTerminal(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.startRunner([]string{"claude"}, nil)
	issue, run, oldToken, worktree := f.toReview("a.txt", "a\n")
	address := f.run(issue).Terminal.String

	f.mutate("issue.rework", map[string]any{"id": issue, "body": "파일 이름을 b.txt로"})
	next := f.waitState(issue, "running")
	if next.ID == run || next.Attempt != 2 || next.Terminal.String != address || next.Feedback.String != "파일 이름을 b.txt로" {
		t.Fatalf("rework run %+v", next)
	}
	if got := runStates(t, f.conn, run); got[len(got)-1] != "canceled" {
		t.Fatalf("old run states %v", got)
	}
	term := f.terminal(address)
	if !term.Alive || !slices.Equal(term.Delivered, []string{brief.Rework("파일 이름을 b.txt로")}) || term.Job.Run != next.ID {
		t.Fatalf("terminal %+v", term)
	}
	if got := f.issueStatus(issue); got != "in_progress" {
		t.Fatalf("issue status %s", got)
	}
	if got := f.notices(issue); len(got) != 1 || !got[0].Resolved {
		t.Fatalf("notices %+v", got)
	}
	// mt in the worktree now acts for the new run only.
	file, err := f.state.FindByDir(worktree)
	if err != nil || file.Run != next.ID || file.Terminal != address {
		t.Fatalf("run file %+v %v", file, err)
	}
	if _, err := f.state.Load(run); err == nil {
		t.Fatal("old run file kept")
	}
	f.call(http.MethodPost, "/api/agent/log", oldToken, map[string]string{"type": "action", "body": "x"}, nil, http.StatusUnauthorized)

	// Same branch, next commit, done again, approve: both commits land.
	gitIn(t, worktree, "mv", "a.txt", "b.txt")
	gitIn(t, worktree, "-c", "user.name=Agent", "-c", "user.email=agent@example.invalid", "commit", "-q", "-m", "rename")
	f.call(http.MethodPost, "/api/agent/done", file.Token, map[string]string{"summary": "b.txt로 변경"}, nil)
	f.waitState(issue, "reviewing")
	f.mutate("issue.approve", map[string]any{"id": issue})
	f.waitState(issue, "succeeded")
	if _, err := os.Stat(filepath.Join(repo, "b.txt")); err != nil {
		t.Fatalf("rework not merged: %v", err)
	}
}

func TestReworkStartsAgainWhenTheTerminalIsGone(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.startRunner([]string{"claude"}, nil)
	issue, _, _, worktree := f.toReview("a.txt", "a\n")
	address := f.run(issue).Terminal.String
	f.tool.Exit(address)
	eventually(t, func() bool { return !f.terminal(address).Alive }, func() string { return "terminal alive" })

	f.mutate("issue.rework", map[string]any{"id": issue, "body": "테스트 추가"})
	next := f.waitState(issue, "running")
	if next.Terminal.String == address || next.Branch.String != "mt/test-1" {
		t.Fatalf("rework run %+v", next)
	}
	term := f.terminal(next.Terminal.String)
	if term.Job.Worktree != worktree || !strings.Contains(term.Job.Message, "## 지난 시도 (시도 1)\n파일 추가") ||
		!strings.Contains(term.Job.Message, "## 수정 요청\n테스트 추가") {
		t.Fatalf("fresh start %+v", term.Job)
	}
}

func TestNoticesFollowTheRun(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue, run, token := f.agentRun()
	address := run.Terminal.String

	steps := []struct {
		name string
		do   func()
		want []notice
	}{
		{"ask", func() {
			f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "정렬 기준?"}, nil, http.StatusNoContent)
			f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "페이지 크기?"}, nil, http.StatusNoContent)
		}, []notice{{Type: "question", Body: "정렬 기준?\n페이지 크기?"}}},
		{"dialog", func() {
			f.tool.Emit(address, adapter.Event{Kind: adapter.Blocked, Detail: "Allow this command?"})
		}, []notice{{Type: "question", Body: "정렬 기준?\n페이지 크기?"}, {Type: "question", Body: "Allow this command?", InTerminal: true}}},
		{"dialog gone", func() {
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
		}, []notice{{Type: "question", Body: "정렬 기준?\n페이지 크기?"}, {Type: "question", Body: "Allow this command?", InTerminal: true, Resolved: true}}},
		{"answer", func() {
			f.mutate("run.answer", map[string]any{"id": run.ID, "body": "생성일"})
		}, []notice{{Type: "question", Body: "정렬 기준?\n페이지 크기?", Resolved: true}, {Type: "question", Body: "Allow this command?", InTerminal: true, Resolved: true}}},
		{"fail", func() {
			f.waitState(issue, "running")
			f.call(http.MethodPost, "/api/agent/fail", token, map[string]string{"body": "빌드 깨짐"}, nil, http.StatusNoContent)
		}, []notice{{Type: "question", Body: "정렬 기준?\n페이지 크기?", Resolved: true}, {Type: "question", Body: "Allow this command?", InTerminal: true, Resolved: true}, {Type: "failed", Body: "빌드 깨짐"}}},
	}
	for _, step := range steps {
		step.do()
		var got []notice
		eventually(t, func() bool { got = f.notices(issue); return slices.Equal(got, step.want) },
			func() string { return step.name + ": notices " + fmtNotices(got) })
	}
	var failed string
	if err := f.conn.QueryRow(`SELECT id FROM notices WHERE issue_id = ? AND type = 'failed'`, issue).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	botToken := "bot-" + newID(t)
	if _, err := f.conn.Exec(`INSERT INTO api_tokens (id, hash, actor_id) VALUES (?, ?, ?)`, newID(t), f.auth.Hash(botToken), seedBot); err != nil {
		t.Fatal(err)
	}
	if res := f.mutateAs(botToken, "notice.resolve", map[string]any{"id": failed}); res.OK {
		t.Fatalf("bot closed a notice: %+v", res)
	}
	f.mutate("notice.resolve", map[string]any{"id": failed})
	if got := f.notices(issue); !got[2].Resolved {
		t.Fatalf("notice not closed: %+v", got)
	}

	// A sub-issue the bot made is reviewed by the bot, so nothing reaches the inbox.
	child := newID(t)
	if res := f.mutateAs(botToken, "issue.create", map[string]any{"id": child, "project_id": f.project, "title": "Child", "parent_id": issue}); !res.OK {
		t.Fatalf("create child: %+v", res)
	}
	if res := f.mutateAs(botToken, "issue.update", map[string]any{"id": child, "patch": map[string]any{"status": "todo", "assignee_id": seedBot}}); !res.OK {
		t.Fatalf("assign child: %+v", res)
	}
	childRun := f.waitState(child, "running")
	f.tool.Emit(childRun.Terminal.String, adapter.Event{Kind: adapter.Blocked, Detail: "trust?"})
	f.waitState(child, "waiting")
	if got := f.notices(child); len(got) != 0 {
		t.Fatalf("sub-issue notices %+v", got)
	}
}

func fmtNotices(list []notice) string {
	var parts []string
	for _, n := range list {
		parts = append(parts, n.Type+"/"+n.Body+"/"+map[bool]string{true: "terminal", false: "ask"}[n.InTerminal]+"/"+map[bool]string{true: "resolved", false: "open"}[n.Resolved])
	}
	return strings.Join(parts, "; ")
}

// A rework that waits for a run slot keeps the terminal across a runner
// restart and takes it over once it starts; if it is canceled instead, the
// kept terminal is closed.
func TestQueuedReworkKeepsTheTerminal(t *testing.T) {
	for _, tc := range []string{"started later", "canceled while queued"} {
		t.Run(tc, func(t *testing.T) {
			f := newRunnerFixture(t, "review")
			repo, _ := reviewRepo(t)
			f.setRepo(repo)
			stop := f.startRunner([]string{"claude"}, nil)
			issue, _, _, _ := f.toReview("a.txt", "a\n")
			address := f.run(issue).Terminal.String
			f.mutate("setting.set", map[string]any{"key": "max_running", "value": 1})
			other, _, otherToken := f.agentRun()

			f.mutate("issue.rework", map[string]any{"id": issue, "body": "고쳐 주세요"})
			queued := f.waitState(issue, "queued")
			stop()
			f.startRunner([]string{"claude"}, nil)
			time.Sleep(200 * time.Millisecond)
			if !f.terminal(address).Alive {
				t.Fatal("kept terminal closed by the reconnect")
			}

			if tc == "canceled while queued" {
				f.mutate("run.cancel", map[string]any{"id": queued.ID})
				eventually(t, func() bool { return !f.terminal(address).Alive }, func() string { return "kept terminal left running" })
				return
			}
			f.call(http.MethodPost, "/api/agent/fail", otherToken, map[string]string{"body": "그만"}, nil, http.StatusNoContent)
			f.waitState(other, "failed")
			next := f.waitState(issue, "running")
			if next.ID != queued.ID || next.Terminal.String != address {
				t.Fatalf("rework run %+v, want terminal %s", next, address)
			}
			if term := f.terminal(address); !term.Alive || !slices.Equal(term.Delivered, []string{brief.Rework("고쳐 주세요")}) {
				t.Fatalf("terminal %+v", term)
			}
		})
	}
}
