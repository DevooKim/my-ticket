package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"my-ticket/server/internal/github"
	"my-ticket/server/internal/mutate"
)

// fakePR is a pull request on the fake GitHub.
type fakePR struct {
	head   string
	base   string
	state  string
	rollup []map[string]any
}

// fakeGH is the runner machine's gh with a GitHub behind it that holds pull
// requests by number.
type fakeGH struct {
	mu      sync.Mutex
	authErr error
	prs     map[int]*fakePR
	next    int
	calls   [][]string
	titles  []string
	bodies  []string
	merged  []string
	// mergeErr makes `gh pr merge` refuse with this text on stderr; viewErr does the same for `gh pr view`.
	mergeErr string
	viewErr  string
	// onMerge runs when a pull request is merged, with its head branch.
	onMerge func(head string)
}

func newFakeGH() *fakeGH { return &fakeGH{prs: map[int]*fakePR{}, next: 1} }

const ghRepo = "acme/web-app"

func (g *fakeGH) client() *github.Client { return &github.Client{Exec: g.exec} }

func (g *fakeGH) byHead(head string) (int, *fakePR) {
	for n, pr := range g.prs {
		if pr.head == head && pr.state == "OPEN" {
			return n, pr
		}
	}
	return 0, nil
}

// add puts a pull request for head on GitHub, as if a bot had opened it.
func (g *fakeGH) add(head string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := g.next
	g.next++
	g.prs[n] = &fakePR{head: head, base: "main", state: "OPEN"}
	return n
}

// set changes a pull request on GitHub: its state, and the checks it shows.
func (g *fakeGH) set(n int, state string, rollup ...map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if state != "" {
		g.prs[n].state = state
	}
	g.prs[n].rollup = rollup
}

func checkRun(status, conclusion string) map[string]any {
	return namedCheck("check", status, conclusion)
}

func namedCheck(name, status, conclusion string) map[string]any {
	return map[string]any{"__typename": "CheckRun", "name": name, "status": status, "conclusion": conclusion}
}

func (g *fakeGH) exec(_ context.Context, _, stdin string, args ...string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, args)
	switch strings.Join(args[:2], " ") {
	case "auth status":
		return "", g.authErr
	case "pr list":
		var list []map[string]any
		if n, pr := g.byHead(argAfter(args, "--head")); pr != nil {
			list = append(list, map[string]any{"number": n, "url": prURL(n), "state": "OPEN", "baseRefName": pr.base})
		}
		out, err := json.Marshal(list)
		return string(out), err
	case "pr create":
		n := g.next
		g.next++
		g.prs[n] = &fakePR{head: argAfter(args, "--head"), base: argAfter(args, "--base"), state: "OPEN"}
		g.titles = append(g.titles, argAfter(args, "--title"))
		g.bodies = append(g.bodies, stdin)
		return "Creating pull request\n\n" + prURL(n) + "\n", nil
	case "pr view":
		if g.viewErr != "" {
			return "", &github.ExecError{Cmd: "pr", Stderr: g.viewErr, Err: errors.New("exit status 1")}
		}
		n, _ := strconv.Atoi(args[2])
		pr := g.prs[n]
		if pr == nil {
			return "", errors.New("no such pull request")
		}
		out, err := json.Marshal(map[string]any{"state": pr.state, "statusCheckRollup": pr.rollup})
		return string(out), err
	case "pr merge":
		n, _ := strconv.Atoi(args[2])
		pr := g.prs[n]
		if pr == nil || pr.state != "OPEN" {
			return "", errors.New("pull request is not open")
		}
		if g.mergeErr != "" {
			return "", &github.ExecError{Cmd: "pr", Stderr: g.mergeErr + "\nTo have the pull request merged after all the requirements have been met, add the `--auto` flag.", Err: errors.New("exit status 1")}
		}
		pr.state = "MERGED"
		for _, flag := range []string{"--merge", "--squash"} {
			if slices.Contains(args, flag) {
				g.merged = append(g.merged, strings.TrimPrefix(flag, "--"))
			}
		}
		if g.onMerge != nil {
			g.onMerge(pr.head)
		}
		return "", nil
	}
	return "", errors.New("unexpected gh call: " + strings.Join(args, " "))
}

// viewCalls counts the pull request reads so far.
func (g *fakeGH) viewCalls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, call := range g.calls {
		if call[0] == "pr" && call[1] == "view" {
			n++
		}
	}
	return n
}

func (g *fakeGH) created() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.titles)
}

func (g *fakeGH) text() (titles, bodies []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.titles), slices.Clone(g.bodies)
}

func argAfter(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func prURL(n int) string { return fmt.Sprintf("https://github.com/%s/pull/%d", ghRepo, n) }

// githubProject connects the fixture's project to GitHub with a fake gh.
func (f *runnerFixture) githubProject() *fakeGH {
	f.t.Helper()
	g := newFakeGH()
	f.gh = g.client()
	f.setProject(map[string]any{"github_repo": ghRepo, "merge_via": "github", "merge_method": "squash"})
	return g
}

func (f *runnerFixture) pull(run string) (number int64, url, state string) {
	f.t.Helper()
	var n sql.NullInt64
	var u, st sql.NullString
	if err := f.conn.QueryRow(`SELECT pr_number, pr_url, pr_state FROM runs WHERE id = ?`, run).Scan(&n, &u, &st); err != nil {
		f.t.Fatal(err)
	}
	return n.Int64, u.String, st.String
}

func (f *runnerFixture) waitPull(run string) (int64, string, string) {
	f.t.Helper()
	eventually(f.t, func() bool { n, _, _ := f.pull(run); return n != 0 }, func() string { return "no pull request recorded" })
	return f.pull(run)
}

func TestPullRequestOpensAndAReworkAddsCommits(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)

	issue, started, token := f.agentRun()
	worktree := f.state.Worktree("TEST-1")
	hidden := []string{f.server.URL, repo, worktree, "/" + "Users/someone/Dev/app"}
	summary := "썸네일 320px로 변경. 로그: " + hidden[2] + "/out.log, " + hidden[3] + "/x, 서버 " + hidden[0] + "/issue/TEST-1"
	commitFile(t, worktree, "a.txt", "a\n", "add a")
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": summary}, nil)
	f.waitState(issue, "reviewing")

	number, url, state := f.waitPull(started.ID)
	if number != 1 || url != prURL(1) || state != "open" {
		t.Fatalf("pull request %d %q %q", number, url, state)
	}
	titles, bodies := gh.text()
	if len(titles) != 1 || titles[0] != "TEST-1 Fake issue" {
		t.Fatalf("titles %q", titles)
	}
	for _, secret := range hidden {
		if strings.Contains(bodies[0], secret) || strings.Contains(titles[0], secret) {
			t.Errorf("pull request text has %q:\n%s", secret, bodies[0])
		}
	}
	if !strings.Contains(bodies[0], "썸네일 320px로 변경") {
		t.Errorf("body lost the summary: %q", bodies[0])
	}
	if got := gitIn(t, origin, "rev-list", "--count", "main..mt/test-1"); got != "1" {
		t.Fatalf("origin branch has %s commits", got)
	}
	if !hasEvent(f.events(started.ID), "action: ", "PR #1 열림: "+prURL(1)) {
		t.Errorf("events %q", f.events(started.ID))
	}
	// The run keeps waiting for the person, and its worktree stays.
	if run := f.run(issue); run.State != "reviewing" {
		t.Fatalf("state %s", run.State)
	}
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("worktree: %v", err)
	}
	// The runner follows its checks.
	gh.set(1, "", checkRun("IN_PROGRESS", ""))
	f.waitChecks(started.ID, "pending")
	if !hasEvent(f.events(started.ID), "action: ", "PR #1 CI 실행 중") {
		t.Errorf("events %q", f.events(started.ID))
	}

	// A rework adds commits to the same pull request.
	f.mutate("issue.rework", map[string]any{"id": issue, "body": "이름 바꿔 주세요"})
	second := f.waitState(issue, "running")
	secondToken := f.runToken(second.ID)
	commitFile(t, worktree, "b.txt", "b\n", "add b")
	f.call(http.MethodPost, "/api/agent/done", secondToken, map[string]string{"summary": "이름 변경"}, nil)
	f.waitState(issue, "reviewing")
	n2, url2, _ := f.waitPull(second.ID)
	if n2 != 1 || url2 != prURL(1) || gh.created() != 1 {
		t.Fatalf("rework pull request %d %q, created %d", n2, url2, gh.created())
	}
	if got := gitIn(t, origin, "rev-list", "--count", "main..mt/test-1"); got != "2" {
		t.Fatalf("origin branch has %s commits", got)
	}
	if !hasEvent(f.events(second.ID), "action: ", "PR #1에 커밋 추가: "+prURL(1)) {
		t.Errorf("events %q", f.events(second.ID))
	}
}

// prChecks reads what the server keeps of a pull request's checks.
func (f *runnerFixture) prChecks(run string) string {
	f.t.Helper()
	var checks sql.NullString
	if err := f.conn.QueryRow(`SELECT checks FROM runs WHERE id = ?`, run).Scan(&checks); err != nil {
		f.t.Fatal(err)
	}
	return checks.String
}

func (f *runnerFixture) waitChecks(run, want string) {
	f.t.Helper()
	eventually(f.t, func() bool { return f.prChecks(run) == want }, func() string { return "checks " + f.prChecks(run) + ", want " + want })
}

// pullReady brings an issue to review with its pull request open.
func (f *runnerFixture) pullReady() (issue, run, worktree string, number int) {
	f.t.Helper()
	issue, run, _, worktree = f.toReview("a.txt", "a\n")
	n, _, _ := f.waitPull(run)
	return issue, run, worktree, int(n)
}

func (f *runnerFixture) noWorktree(worktree, branch, repo string) {
	f.t.Helper()
	eventually(f.t, func() bool { _, err := os.Stat(worktree); return errors.Is(err, os.ErrNotExist) }, func() string { return "worktree kept" })
	if got := gitIn(f.t, repo, "branch", "--list", branch); got != "" {
		f.t.Fatalf("branch kept: %q", got)
	}
}

func TestApprovingAPullRequestMergesItOnGitHub(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	issue, run, worktree, n := f.pullReady()

	// Approving works whatever the checks say; the runner merges the way the project asks.
	gh.set(n, "", checkRun("IN_PROGRESS", ""))
	f.waitChecks(run, "pending")
	f.mutate("issue.approve", map[string]any{"id": issue})
	f.waitState(issue, "succeeded")
	if gh.merged == nil || gh.merged[0] != "squash" {
		t.Fatalf("merged %v", gh.merged)
	}
	f.noWorktree(worktree, "mt/test-1", repo)
	if got := f.issueStatus(issue); got != "done" {
		t.Fatalf("issue status %s", got)
	}
	if _, _, state := f.pull(run); state != "merged" {
		t.Fatalf("pr state %s", state)
	}
	if !hasEvent(f.events(run), "action: ", "PR #1 머지: 스쿼시") {
		t.Errorf("events %q", f.events(run))
	}
	for _, n := range f.notices(issue) {
		if !n.Resolved {
			t.Errorf("open notice %+v", n)
		}
	}
	// GitHub merged it; nothing was merged locally.
	if _, err := os.Stat(repo + "/a.txt"); err == nil {
		t.Error("merged locally too")
	}
	// Nothing is left to follow.
	before := gh.viewCalls()
	time.Sleep(100 * time.Millisecond)
	if gh.viewCalls() != before {
		t.Error("still checking a merged pull request")
	}
}

func TestApprovingStillMergesWhenTheWorktreeIsGone(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	issue, _, worktree, n := f.pullReady()
	gitIn(t, repo, "worktree", "remove", "--force", worktree)
	gitIn(t, repo, "branch", "-D", "mt/test-1")
	f.mutate("issue.approve", map[string]any{"id": issue})
	f.waitState(issue, "succeeded")
	// The cleanup had nothing left to do, but the pull request must still be merged.
	if len(gh.merged) != 1 || gh.prs[n].state != "MERGED" {
		t.Fatalf("done without merging: %v, %s", gh.merged, gh.prs[n].state)
	}
}

func TestPullRequestMergedOnGitHubCompletesTheIssue(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	issue, run, worktree, n := f.pullReady()
	if len(f.notices(issue)) != 1 || f.notices(issue)[0].Resolved {
		t.Fatalf("notices %+v", f.notices(issue))
	}
	gh.set(n, "MERGED")
	f.waitState(issue, "succeeded")
	f.noWorktree(worktree, "mt/test-1", repo)
	if got := f.issueStatus(issue); got != "done" {
		t.Fatalf("issue status %s", got)
	}
	if len(gh.merged) != 0 {
		t.Fatalf("the runner merged a merged pull request: %v", gh.merged)
	}
	if !hasEvent(f.events(run), "action: ", "PR #1 머지됨") {
		t.Errorf("events %q", f.events(run))
	}
	if notices := f.notices(issue); !notices[0].Resolved {
		t.Errorf("review item still open: %+v", notices)
	}
	if _, _, state := f.pull(run); state != "merged" {
		t.Errorf("pr state %s", state)
	}
}

func TestPullRequestMergedWhileTheRunnerWasAway(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	stop := f.startRunner([]string{"claude"}, nil)
	issue, _, worktree, n := f.pullReady()
	stop()
	gh.set(n, "MERGED")
	time.Sleep(100 * time.Millisecond)
	if got := f.run(issue).State; got != "reviewing" {
		t.Fatalf("state %s while the runner is away", got)
	}
	f.startRunner([]string{"claude"}, nil)
	f.waitState(issue, "succeeded")
	f.noWorktree(worktree, "mt/test-1", repo)
	if got := f.issueStatus(issue); got != "done" {
		t.Fatalf("issue status %s", got)
	}
}

func TestPullRequestClosedWithoutAMergeFails(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	issue, _, worktree, n := f.pullReady()
	gh.set(n, "CLOSED")
	failed := f.waitState(issue, "failed")
	if failed.Error.String != mutate.ReasonPRClosed {
		t.Fatalf("error %q", failed.Error.String)
	}
	notices := f.notices(issue)
	if len(notices) != 2 || !notices[0].Resolved || notices[1].Type != "failed" || notices[1].Body != mutate.ReasonPRClosed || notices[1].Resolved {
		t.Fatalf("notices %+v", notices)
	}
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("worktree: %v", err)
	}
	if got := f.issueStatus(issue); got == "done" {
		t.Fatal("a closed pull request completed the issue")
	}
}

func TestPullRequestMergeRefusedFailsWithGitHubsReason(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	issue, _, worktree, n := f.pullReady()
	gh.mu.Lock()
	gh.mergeErr = "X Pull request acme/web-app#1 is not mergeable: the merge commit cannot be cleanly created."
	gh.mu.Unlock()
	f.mutate("issue.approve", map[string]any{"id": issue})
	failed := f.waitState(issue, "failed")
	if want := "완료 단계 실패: PR 머지 실패: Pull request acme/web-app#1 is not mergeable: the merge commit cannot be cleanly created."; failed.Error.String != want {
		t.Fatalf("error %q", failed.Error.String)
	}
	notices := f.notices(issue)
	if last := notices[len(notices)-1]; last.Type != "failed" || last.Body != failed.Error.String {
		t.Fatalf("notices %+v", notices)
	}
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("worktree: %v", err)
	}
	if gh.prs[n].state != "OPEN" {
		t.Fatal("pull request changed")
	}
}

func TestProjectsThatMergeByThemselvesWaitForTheChecks(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.setProject(map[string]any{"test_cmd": "touch tested.txt"})
	f.startRunner([]string{"claude"}, nil)
	issue, run, worktree, n := f.pullReady()

	// Nobody is asked while the checks run.
	gh.set(n, "", checkRun("IN_PROGRESS", ""))
	f.waitChecks(run, "pending")
	if got := f.run(issue).State; got != "reviewing" || len(f.notices(issue)) != 0 {
		t.Fatalf("state %s, notices %+v", got, f.notices(issue))
	}
	gh.set(n, "", checkRun("COMPLETED", "SUCCESS"), map[string]any{"__typename": "StatusContext", "state": "SUCCESS"})
	f.waitState(issue, "succeeded")
	if len(gh.merged) != 1 || gh.merged[0] != "squash" {
		t.Fatalf("merged %v", gh.merged)
	}
	// The test command ran in the worktree before the merge.
	if !hasEvent(f.events(run), "action: ", "테스트 통과: touch tested.txt") {
		t.Errorf("events %q", f.events(run))
	}
	f.noWorktree(worktree, "mt/test-1", repo)
	if got := f.issueStatus(issue); got != "done" {
		t.Fatalf("issue status %s", got)
	}
	for _, n := range f.notices(issue) {
		t.Errorf("a review item for a merge project: %+v", n)
	}
}

func TestPullRequestIsNotMergedWhenTheTestCommandFails(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.setProject(map[string]any{"test_cmd": "echo broken; exit 3"})
	f.startRunner([]string{"claude"}, nil)
	issue, _, _, n := f.pullReady()
	gh.set(n, "", checkRun("COMPLETED", "SUCCESS"))
	failed := f.waitState(issue, "failed")
	if !strings.Contains(failed.Error.String, "테스트 실패: echo broken; exit 3 (종료 코드 3)") || !strings.Contains(failed.Error.String, "broken") {
		t.Fatalf("error %q", failed.Error.String)
	}
	if len(gh.merged) != 0 || gh.prs[n].state != "OPEN" {
		t.Fatalf("merged %v", gh.merged)
	}
}

func TestFailingChecksAskThePersonInAMergeProject(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	issue, run, _, n := f.pullReady()
	gh.set(n, "", namedCheck("lint", "COMPLETED", "FAILURE"), namedCheck("test", "IN_PROGRESS", ""))
	f.waitChecks(run, "failing")
	eventually(t, func() bool { return len(f.notices(issue)) == 1 }, func() string { return "no review item" })
	if got := f.notices(issue)[0]; got.Type != "review" || got.Resolved {
		t.Fatalf("notice %+v", got)
	}
	if got := f.run(issue).State; got != "reviewing" {
		t.Fatalf("state %s", got)
	}
	// The person decides: approving merges anyway.
	f.mutate("issue.approve", map[string]any{"id": issue})
	f.waitState(issue, "succeeded")
	if len(gh.merged) != 1 {
		t.Fatalf("merged %v", gh.merged)
	}
}

// Without approval, a pull request with no checks at all is merged once the
// runner's test passes, or at once without a test command (SPEC §8.8). It
// never turns into a review request.
func TestPullRequestWithoutChecksMergesWithoutApproval(t *testing.T) {
	for _, tt := range []struct {
		name, test string
		ok         bool
		event      string
	}{
		{"after a passing test", "touch tested.txt", true, "테스트 통과: touch tested.txt"},
		{"at once without a test command", "", true, "테스트 명령 없음"},
		{"not when the test fails", "echo broken; exit 3", false, "테스트 실패: echo broken; exit 3 (종료 코드 3)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t, "merge")
			repo, _ := reviewRepo(t)
			f.setRepo(repo)
			gh := f.githubProject()
			if tt.test != "" {
				f.setProject(map[string]any{"test_cmd": tt.test})
			}
			f.startRunner([]string{"claude"}, nil)
			issue, run, _, n := f.pullReady()
			want := map[bool]string{true: "succeeded", false: "failed"}[tt.ok]
			f.waitState(issue, want)
			if f.prChecks(run) != "none" {
				t.Errorf("checks %q", f.prChecks(run))
			}
			if !hasEvent(f.events(run), "action: ", tt.event) {
				t.Errorf("events %q", f.events(run))
			}
			if merged := len(gh.merged) == 1; merged != tt.ok || (tt.ok && gh.prs[n].state != "MERGED") {
				t.Fatalf("merged %v", gh.merged)
			}
			for _, notice := range f.notices(issue) {
				if notice.Type == "review" {
					t.Errorf("a review item without approval: %+v", notice)
				}
			}
		})
	}
}

func TestDeployProjectDeploysWhatGitHubMerged(t *testing.T) {
	f := newRunnerFixture(t, "deploy")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	gh.onMerge = func(head string) { gitIn(t, origin, "update-ref", "refs/heads/main", "refs/heads/"+head) }
	f.setProject(map[string]any{"deploy_cmd": "cp a.txt deployed.txt"})
	f.startRunner([]string{"claude"}, nil)
	issue, run, _, n := f.pullReady()
	gh.set(n, "", checkRun("COMPLETED", "SUCCESS"))
	f.waitState(issue, "succeeded")
	got, err := os.ReadFile(repo + "/deployed.txt")
	if err != nil || string(got) != "a\n" {
		t.Fatalf("deployed %q %v", got, err)
	}
	if !hasEvent(f.events(run), "action: ", "배포 통과: cp a.txt deployed.txt") {
		t.Errorf("events %q", f.events(run))
	}
}

func TestGitHubRateLimitSlowsTheChecks(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.maxPoll = 400 * time.Millisecond
	f.startRunner([]string{"claude"}, nil)
	_, run, _, n := f.pullReady()
	gh.mu.Lock()
	gh.viewErr = "GraphQL: API rate limit already exceeded for user ID 1."
	gh.mu.Unlock()
	time.Sleep(100 * time.Millisecond)
	before := gh.viewCalls()
	time.Sleep(600 * time.Millisecond)
	// Every 20ms would be thirty calls; backing off to 400ms leaves a handful.
	if got := gh.viewCalls() - before; got > 10 {
		t.Fatalf("%d checks while limited", got)
	}
	gh.mu.Lock()
	gh.viewErr = ""
	gh.mu.Unlock()
	gh.set(n, "", checkRun("COMPLETED", "SUCCESS"))
	f.waitChecks(run, "passing")
}

func TestPullRequestFailsWhenGHIsNotReady(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		reason string
	}{
		{"gh missing", exec.ErrNotFound, "gh 없음: 러너 기기에 gh를 설치하세요 (brew install gh)"},
		{"logged out", errors.New("exit status 1"), "gh 로그인 필요: 러너 기기에서 gh auth login을 실행하세요"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t, "review")
			repo, origin := reviewRepo(t)
			f.setRepo(repo)
			gh := f.githubProject()
			gh.authErr = tt.err
			refs := gitIn(t, origin, "for-each-ref")
			f.startRunner([]string{"claude"}, nil)
			issue, started, token := f.agentRun()
			address := f.run(issue).Terminal.String
			worktree := f.state.Worktree("TEST-1")
			commitFile(t, worktree, "a.txt", "a\n", "add a")
			f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "끝"}, nil)

			failed := f.waitState(issue, "failed")
			if failed.Error.String != tt.reason {
				t.Fatalf("error %q", failed.Error.String)
			}
			notices := f.notices(issue)
			if last := notices[len(notices)-1]; last.Type != "failed" || last.Body != tt.reason || last.Resolved {
				t.Fatalf("notices %+v", notices)
			}
			if gh.created() != 0 || gitIn(t, origin, "for-each-ref") != refs {
				t.Fatal("something was pushed or opened without gh")
			}
			if term := f.terminal(address); term.Alive {
				t.Fatalf("terminal %+v", term)
			}
			if _, err := os.Stat(worktree); err != nil {
				t.Fatalf("worktree: %v", err)
			}
			if _, err := f.state.Load(started.ID); err == nil {
				t.Fatal("run file kept")
			}
		})
	}
}

func TestDeployBotOpensItsOwnPullRequest(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	f.deployBot()
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	issue, started, token := f.agentRun()
	first := f.terminal(f.run(issue).Terminal.String).Job.Message
	for _, want := range []string{
		"브랜치를 push하고 PR을 연 다음 `mt done`을 부른다. 사람이 확인하고 승인하면 러너가 PR을 머지한다.",
		"`git push origin mt/test-1`", "`gh pr create --repo " + ghRepo + " --base main --head mt/test-1 ",
		"머지하지 않고 배포하지 않는다.",
	} {
		if !strings.Contains(first, want) {
			t.Errorf("first message lacks %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, "git merge") {
		t.Errorf("first message tells the bot to merge locally:\n%s", first)
	}
	worktree := f.state.Worktree("TEST-1")
	commitFile(t, worktree, "a.txt", "a\n", "add a")

	// Without a pull request the run fails and says what to do.
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "끝"}, nil)
	failed := f.waitState(issue, "failed")
	if want := "PR을 찾지 못함: mt/test-1 (push하고 gh pr create를 실행한 뒤 mt done)"; failed.Error.String != want {
		t.Fatalf("error %q", failed.Error.String)
	}
	if gh.created() != 0 {
		t.Fatal("runner opened a pull request for a scope deploy bot")
	}

	// With one, the runner records it and does not push or open another.
	f.mutate("run.retry", map[string]any{"id": started.ID})
	second := f.waitState(issue, "running")
	existing := gh.add("mt/test-1")
	refs := gitIn(t, origin, "for-each-ref")
	f.call(http.MethodPost, "/api/agent/done", f.runToken(second.ID), map[string]string{"summary": "PR 열었음"}, nil)
	f.waitState(issue, "reviewing")
	number, url, _ := f.waitPull(second.ID)
	if number != int64(existing) || url != prURL(existing) || gh.created() != 0 || gitIn(t, origin, "for-each-ref") != refs {
		t.Fatalf("pull request %d %q, created %d", number, url, gh.created())
	}
	if !hasEvent(f.events(second.ID), "action: ", fmt.Sprintf("PR #%d 찾음: %s", existing, prURL(existing))) {
		t.Errorf("events %q", f.events(second.ID))
	}
}

// A sub-issue whose parent has no branch to grow from merges into the base
// branch like a top-level issue, so it goes through a pull request too
// (SPEC §8.8). One that grew from its parent's branch merges back locally
// (TestOrchestratorSplitsReviewsAndMerges).
func TestSubIssuesIntoTheBaseBranchGoThroughAPullRequest(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	parent := newID(t)
	f.mutate("issue.create", map[string]any{"id": parent, "project_id": f.project, "title": "목록 개선"})
	f.issues++
	child := newID(t)
	f.mutate("issue.create", map[string]any{"id": child, "project_id": f.project, "title": "정렬 추가", "parent_id": parent,
		"status": "todo", "assignee_id": seedBot})
	f.issues++
	run := f.waitState(child, "running")
	if first := f.terminal(run.Terminal.String).Job.Message; !strings.Contains(first, "러너가 브랜치를 push하고 PR을 연다.") {
		t.Errorf("a sub-issue into main is not told about its pull request:\n%s", first)
	}
	worktree := f.state.Worktree("TEST-2")
	commitFile(t, worktree, "sort.txt", "sort\n", "add sort")
	f.call(http.MethodPost, "/api/agent/done", f.runToken(run.ID), map[string]string{"summary": "정렬 추가"}, nil)
	f.waitState(child, "reviewing")
	number, url, _ := f.waitPull(run.ID)
	if number != 1 || url != prURL(1) || gh.created() != 1 {
		t.Fatalf("pull request %d %q, created %d", number, url, gh.created())
	}
	if got := gitIn(t, origin, "rev-list", "--count", "main..mt/test-2"); got != "1" {
		t.Fatalf("origin branch has %s commits", got)
	}
	f.mutate("issue.approve", map[string]any{"id": child})
	f.waitState(child, "succeeded")
	if len(gh.merged) != 1 || gh.merged[0] != "squash" {
		t.Fatalf("merged %v", gh.merged)
	}
	if _, err := os.Stat(repo + "/sort.txt"); err == nil {
		t.Fatal("sub-issue merged locally as well")
	}
}

func TestProjectGitHubSettings(t *testing.T) {
	f := newRunnerFixture(t, "review")
	reject := func(patch map[string]any) {
		t.Helper()
		res := f.mutateAs(f.human, "project.update", map[string]any{"id": f.project, "patch": patch})
		if res.OK {
			t.Fatalf("accepted %v", patch)
		}
	}
	reject(map[string]any{"merge_via": "github"})
	reject(map[string]any{"github_repo": "not a repo"})
	reject(map[string]any{"github_repo": "acme/web-app.git"})
	reject(map[string]any{"merge_method": "rebase"})
	f.setProject(map[string]any{"github_repo": " " + ghRepo + " ", "merge_via": "github", "merge_method": "squash"})
	var repo, via, method string
	if err := f.conn.QueryRow(`SELECT github_repo, merge_via, merge_method FROM projects WHERE id = ?`, f.project).Scan(&repo, &via, &method); err != nil {
		t.Fatal(err)
	}
	if repo != ghRepo || via != "github" || method != "squash" {
		t.Fatalf("settings %q %q %q", repo, via, method)
	}
	reject(map[string]any{"github_repo": nil})
	f.setProject(map[string]any{"merge_via": "local", "github_repo": nil})
	if res := f.mutateAs(f.human, "project.create", map[string]any{"id": newID(t), "name": "Other", "key": "OTH", "color": "blue", "merge_via": "github"}); res.OK {
		t.Fatal("created a GitHub project without a repository")
	}
}

func TestProjectGitHubOriginSuggestion(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	get := func() string {
		t.Helper()
		var out struct{ Repo string }
		f.call(http.MethodGet, "/api/projects/"+f.project+"/github-origin", f.human, nil, &out)
		return out.Repo
	}
	if got := get(); got != "" {
		t.Fatalf("suggestion without a runner: %q", got)
	}
	f.startRunner([]string{"claude"}, nil)
	if got := get(); got != "" {
		t.Fatalf("suggestion for a local origin: %q", got)
	}
	gitIn(t, repo, "remote", "set-url", "origin", "git@github.com:"+ghRepo+".git")
	if got := get(); got != ghRepo {
		t.Fatalf("suggestion %q", got)
	}
}
