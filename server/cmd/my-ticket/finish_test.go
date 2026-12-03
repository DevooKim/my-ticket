package main

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// setProject changes the project, its run fields going to the person's own
// run settings (SPEC §6.1). A finish mode is read as approves does.
func (f *runnerFixture) setProject(patch map[string]any) {
	f.t.Helper()
	common, run := map[string]any{}, map[string]any{}
	for key, value := range patch {
		switch key {
		case "finish":
			run["approve"] = approves(value.(string))
		case "approve", "test_cmd", "deploy_cmd", "push_after_merge":
			run[key] = value
		default:
			common[key] = value
		}
	}
	if len(common) > 0 {
		f.mutate("project.update", map[string]any{"id": f.project, "patch": common})
	}
	if len(run) > 0 {
		f.mutate("run_setting.set", map[string]any{"project_id": f.project, "patch": run})
	}
}

// done commits a file in the run's worktree and calls mt done.
func (f *runnerFixture) done(token, worktree, name string) {
	f.t.Helper()
	commitFile(f.t, worktree, name, name+"\n", "add "+name)
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "파일 추가"}, nil)
}

func hasEvent(events []string, prefix string, parts ...string) bool {
	return slices.ContainsFunc(events, func(event string) bool {
		if !strings.HasPrefix(event, prefix) {
			return false
		}
		for _, part := range parts {
			if !strings.Contains(event, part) {
				return false
			}
		}
		return true
	})
}

func TestRunnerFinishesCommitBotRuns(t *testing.T) {
	tests := []struct {
		name    string
		finish  string
		test    string
		deploy  string
		push    bool
		ok      bool
		events  []string
		notice  string
		deploys bool
	}{
		{name: "merge after a passing test", finish: "merge", test: "echo test ok; test -f made.txt", ok: true,
			events: []string{"action: 테스트 통과: echo test ok; test -f made.txt\ntest ok"}},
		{name: "merge without a test command", finish: "merge", ok: true, events: []string{"action: 테스트 명령 없음"}},
		{name: "failing test keeps the branch", finish: "merge", test: "for i in $(seq 1 30); do echo line $i; done; exit 3",
			events: []string{"action: 테스트 실패: for i in", "(종료 코드 3)", "line 1\n", "line 30"},
			notice: "완료 단계 실패: 테스트 실패: for i in $(seq 1 30); do echo line $i; done; exit 3 (종료 코드 3)\nline 11\n"},
		{name: "deploy in the merged checkout and push", finish: "deploy", test: "true", deploy: "git log -1 --format=%s > \"$OUT\"/deployed.txt",
			push: true, ok: true, deploys: true, events: []string{"action: 테스트 통과: true", "action: push: origin main", "action: 배포 통과: git log"}},
		{name: "failing deploy after the merge", finish: "deploy", deploy: "echo no server; exit 1",
			events: []string{"action: 배포 실패: echo no server; exit 1 (종료 코드 1)\nno server"}, notice: "완료 단계 실패: 배포 실패: echo no server; exit 1 (종료 코드 1)\nno server"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := t.TempDir()
			t.Setenv("OUT", out)
			f := newRunnerFixture(t, tt.finish)
			repo, origin := reviewRepo(t)
			f.setRepo(repo)
			refs := gitIn(t, origin, "for-each-ref")
			patch := map[string]any{"push_after_merge": tt.push, "test_cmd": nil, "deploy_cmd": nil}
			if tt.test != "" {
				patch["test_cmd"] = tt.test
			}
			if tt.deploy != "" {
				patch["deploy_cmd"] = tt.deploy
			}
			f.setProject(patch)
			f.startRunner([]string{"claude"}, nil)
			issue, started, token := f.agentRun()
			worktree := f.state.Worktree(strings.TrimPrefix(started.Branch.String, "mt/"))
			address := f.run(issue).Terminal.String
			f.done(token, worktree, "made.txt")

			merged := tt.ok || tt.deploys || tt.deploy != ""
			want := "succeeded"
			if !tt.ok {
				want = "failed"
			}
			run := f.waitState(issue, want)
			events := f.events(run.ID)
			for _, part := range tt.events {
				if !slices.ContainsFunc(events, func(event string) bool { return strings.Contains(event, part) }) {
					t.Errorf("events lack %q: %q", part, events)
				}
			}
			if _, err := os.Stat(filepath.Join(repo, "made.txt")); (err == nil) != merged {
				t.Errorf("merged = %v, want %v", err == nil, merged)
			}
			if got := f.issueStatus(issue); (got == "done") != tt.ok {
				t.Errorf("issue status %s", got)
			}
			term := f.terminal(address)
			if term.Alive || term.Removed != tt.ok {
				t.Errorf("terminal alive %v removed %v", term.Alive, term.Removed)
			}
			if tt.notice != "" {
				notices := f.notices(issue)
				if len(notices) != 1 || notices[0].Type != "failed" || !strings.HasPrefix(notices[0].Body, tt.notice) {
					t.Fatalf("notices %+v", notices)
				}
				if strings.Contains(notices[0].Body, "line 10\n") {
					t.Errorf("failure reason keeps more than the tail: %q", notices[0].Body)
				}
			}
			if !merged {
				if _, err := os.Stat(worktree); err != nil {
					t.Errorf("worktree removed after a failed test: %v", err)
				}
				gitIn(t, repo, "rev-parse", "--verify", started.Branch.String)
			}
			deployed, err := os.ReadFile(filepath.Join(out, "deployed.txt"))
			if (err == nil) != tt.deploys {
				t.Fatalf("deployed: %q %v", deployed, err)
			}
			if tt.deploys && !strings.HasPrefix(string(deployed), "Merge branch 'mt/test-1'") {
				t.Errorf("deployed before the merge: %q", deployed)
			}
			if tt.push && gitIn(t, origin, "rev-parse", "main") != gitIn(t, repo, "rev-parse", "main") {
				t.Error("main not pushed")
			}
			if !tt.push && gitIn(t, origin, "for-each-ref") != refs {
				t.Error("origin moved without push_after_merge")
			}
		})
	}
}

// deployBot makes the seed bot do its own test, merge and deploy.
func (f *runnerFixture) deployBot() {
	f.t.Helper()
	f.mutate("bot.update", map[string]any{"id": seedBot, "patch": map[string]any{"scope": "deploy"}})
}

func TestDeployBotMergesAfterApproval(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	refs := gitIn(t, origin, "for-each-ref")
	f.deployBot()
	f.setProject(map[string]any{"test_cmd": "make test"})
	f.startRunner([]string{"claude"}, nil)
	issue, run, token, worktree := f.toReview("hello.txt", "hello\n")
	address := f.run(issue).Terminal.String
	first := f.terminal(address).Job.Message
	for _, want := range []string{"\"승인됨\"이 들어온다", "`git merge --no-ff mt/test-1`", "저장소는 `" + repo + "`", "테스트 명령: `make test`", "- push하지 않는다."} {
		if !strings.Contains(first, want) {
			t.Errorf("first message lacks %q:\n%s", want, first)
		}
	}

	f.mutate("issue.approve", map[string]any{"id": issue})
	f.waitState(issue, "running")
	eventually(t, func() bool {
		return slices.Contains(f.terminal(address).Delivered, "승인됨. 테스트하고 머지한 뒤 `mt done --summary`를 다시 부른다.")
	},
		func() string { return "approval not delivered" })
	if got := f.issueStatus(issue); got != "in_review" {
		t.Fatalf("issue status %s while the bot merges", got)
	}
	if got := f.notices(issue); len(got) != 1 || !got[0].Resolved {
		t.Fatalf("notices %+v", got)
	}
	// The runner does not merge for it.
	if _, err := os.Stat(filepath.Join(repo, "hello.txt")); err == nil {
		t.Fatal("runner merged a scope deploy bot's branch")
	}

	gitIn(t, repo, "merge", "--no-ff", "--no-edit", "mt/test-1")
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "머지함"}, nil)
	f.waitState(issue, "succeeded")
	if got := f.issueStatus(issue); got != "done" {
		t.Fatalf("issue status %s", got)
	}
	if _, err := os.Stat(worktree); err == nil {
		t.Fatal("worktree kept")
	}
	if branches := gitIn(t, repo, "branch", "--list", "mt/*"); branches != "" {
		t.Fatalf("branch kept: %s", branches)
	}
	if got := runStates(t, f.conn, run); !slices.Equal(got, []string{"queued", "starting", "running", "reviewing", "running", "finishing", "succeeded"}) {
		t.Fatalf("states %v", got)
	}
	if term := f.terminal(address); term.Alive || !term.Removed {
		t.Fatalf("terminal %+v", term)
	}
	if gitIn(t, origin, "for-each-ref") != refs {
		t.Fatal("origin moved")
	}
}

func TestDeployBotApprovalRestartsAClosedTerminal(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.deployBot()
	f.startRunner([]string{"claude"}, nil)
	issue, run, _, worktree := f.toReview("hello.txt", "hello\n")
	old := f.run(issue).Terminal.String
	f.tool.Exit(old)
	// Let the runner report the exit while the run waits in review; reported after
	// the approval it would fail the run that is running again by then.
	time.Sleep(150 * time.Millisecond)

	f.mutate("issue.approve", map[string]any{"id": issue})
	var address string
	eventually(t, func() bool { address = f.run(issue).Terminal.String; return address != old && address != "" },
		func() string { return "no new terminal" })
	term := f.terminal(address)
	if term.Job.Worktree != worktree || term.Job.Run != run || !strings.Contains(term.Job.Message, "확인자가 승인했다. 테스트하고 머지한 뒤 `mt done`을 부른다.") {
		t.Fatalf("new terminal %+v", term.Job)
	}
	if f.run(issue).State != "running" {
		t.Fatalf("state %s", f.run(issue).State)
	}

	// The bot forgets to merge: the runner keeps the branch and reports it.
	token := f.runToken(run)
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "끝"}, nil)
	failed := f.waitState(issue, "failed")
	if failed.Error.String != "완료 단계 실패: mt/test-1이 main에 머지되지 않음" {
		t.Fatalf("error %q", failed.Error.String)
	}
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("worktree removed: %v", err)
	}
	if notices := f.notices(issue); notices[len(notices)-1].Type != "failed" || notices[len(notices)-1].Resolved {
		t.Fatalf("notices %+v", notices)
	}
}

func (f *runnerFixture) runToken(run string) string {
	f.t.Helper()
	file, err := f.state.Load(run)
	if err != nil {
		f.t.Fatal(err)
	}
	return file.Token
}

// A scope `deploy` bot that goes on without approval is told the owner's
// commands and runs them itself; the runner only checks the merge.
func TestDeployBotRunsTheCommandsItself(t *testing.T) {
	out := t.TempDir()
	f := newRunnerFixture(t, "merge")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.deployBot()
	tested, deployed := filepath.Join(out, "tested.txt"), filepath.Join(out, "deployed.txt")
	f.setProject(map[string]any{"test_cmd": "touch " + tested, "deploy_cmd": "touch " + deployed})
	f.startRunner([]string{"claude"}, nil)
	issue, run, token := f.agentRun()
	address := f.run(issue).Terminal.String
	first := f.terminal(address).Job.Message
	for _, want := range []string{"구현하고 커밋한 뒤 테스트하고 머지하고 배포한 뒤 `mt done`을 부른다.", "테스트 명령: `touch " + tested + "`",
		"배포 명령: `touch " + deployed + "`. 머지한 곳에서 돌린다."} {
		if !strings.Contains(first, want) {
			t.Fatalf("first message lacks %q:\n%s", want, first)
		}
	}
	worktree := f.state.Worktree("TEST-1")
	commitFile(t, worktree, "hello.txt", "hello\n", "add hello")
	gitIn(t, repo, "merge", "--no-ff", "--no-edit", "mt/test-1")
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "머지함"}, nil)
	f.waitState(issue, "succeeded")
	if got := runStates(t, f.conn, run.ID); !slices.Equal(got, []string{"queued", "starting", "running", "finishing", "succeeded"}) {
		t.Fatalf("states %v", got)
	}
	if _, err := os.Stat(worktree); err == nil {
		t.Fatal("worktree kept")
	}
	for _, marker := range []string{tested, deployed} {
		if _, err := os.Stat(marker); err == nil {
			t.Fatal("runner ran a project command for a scope deploy bot")
		}
	}
	if got := f.issueStatus(issue); got != "done" {
		t.Fatalf("issue status %s", got)
	}
}

// A merged run is done even when its worktree will not go; the runner is
// asked for the cleanup again on its next connection (SPEC §8.6).
func TestMergedRunSucceedsWhenCleanupFails(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.setProject(map[string]any{"push_after_merge": false, "test_cmd": nil, "deploy_cmd": nil})
	stop := f.startRunner([]string{"claude"}, nil)
	issue, started, token := f.agentRun()
	worktree := f.state.Worktree(strings.TrimPrefix(started.Branch.String, "mt/"))
	// A locked worktree refuses `git worktree remove --force`.
	gitIn(t, repo, "worktree", "lock", worktree)
	f.done(token, worktree, "made.txt")

	run := f.waitState(issue, "succeeded")
	if got := f.issueStatus(issue); got != "done" {
		t.Fatalf("issue status %s", got)
	}
	if _, err := os.Stat(filepath.Join(repo, "made.txt")); err != nil {
		t.Fatalf("not merged: %v", err)
	}
	if notices := f.notices(issue); slices.ContainsFunc(notices, func(n notice) bool { return n.Type == "failed" }) {
		t.Fatalf("a failed cleanup reached the inbox: %+v", notices)
	}
	if events := f.events(run.ID); !hasEvent(events, "error: 워크트리 정리 실패: ", "다시 시도합니다") {
		t.Fatalf("history lacks the failed cleanup: %q", events)
	}
	// The server confirmed the success, so the runner forgets the run.
	eventually(t, func() bool { _, err := f.state.Load(run.ID); return err != nil }, func() string { return "run file stays" })
	leftovers := func() int {
		var n int
		if err := f.conn.QueryRow(`SELECT COUNT(*) FROM run_leftovers WHERE run_id = ?`, run.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Asked again on this connection, the cleanup still fails and stays owed.
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(worktree); err != nil || leftovers() != 1 {
		t.Fatalf("worktree %v, leftovers %d", err, leftovers())
	}

	gitIn(t, repo, "worktree", "unlock", worktree)
	stop()
	f.startRunner([]string{"claude"}, nil)
	eventually(t, func() bool { return leftovers() == 0 }, func() string { return "cleanup not confirmed" })
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Fatalf("worktree after the cleanup: %v", err)
	}
	if out := gitIn(t, repo, "branch", "--list", started.Branch.String); strings.TrimSpace(out) != "" {
		t.Fatalf("branch after the cleanup: %q", out)
	}
	if events := f.events(run.ID); !hasEvent(events, "action: 워크트리와 브랜치 정리됨") {
		t.Fatalf("history lacks the cleanup: %q", events)
	}
	if run := f.run(issue); run.State != "succeeded" {
		t.Fatalf("run state %s", run.State)
	}
}

// A reopened issue's next run works in the worktree a failed cleanup left;
// the cleanup owed by the earlier run must not take it away.
func TestNextAttemptTakesOverALeftoverWorktree(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.setProject(map[string]any{"push_after_merge": false, "test_cmd": nil, "deploy_cmd": nil})
	stop := f.startRunner([]string{"claude"}, nil)
	issue, started, token := f.agentRun()
	worktree := f.state.Worktree(strings.TrimPrefix(started.Branch.String, "mt/"))
	gitIn(t, repo, "worktree", "lock", worktree)
	f.done(token, worktree, "made.txt")
	first := f.waitState(issue, "succeeded")

	f.mutate("issue.update", map[string]any{"id": issue, "patch": map[string]any{"status": "todo"}})
	if next := f.waitState(issue, "running"); next.ID == first.ID {
		t.Fatal("no new attempt")
	}
	var owed int
	if err := f.conn.QueryRow(`SELECT COUNT(*) FROM run_leftovers`).Scan(&owed); err != nil || owed != 0 {
		t.Fatalf("leftovers after a new attempt: %d %v", owed, err)
	}
	gitIn(t, repo, "worktree", "unlock", worktree)
	stop()
	f.startRunner([]string{"claude"}, nil)
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("the new attempt's worktree: %v", err)
	}
}
