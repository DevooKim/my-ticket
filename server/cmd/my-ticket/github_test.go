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
	"strings"
	"sync"
	"testing"

	"my-ticket/server/internal/github"
)

// fakeGH is the runner machine's gh with a GitHub behind it that holds pull
// requests by head branch.
type fakeGH struct {
	mu      sync.Mutex
	authErr error
	prs     map[string]int
	next    int
	calls   [][]string
	titles  []string
	bodies  []string
}

func newFakeGH() *fakeGH { return &fakeGH{prs: map[string]int{}, next: 1} }

const ghRepo = "acme/web-app"

func (g *fakeGH) client() *github.Client { return &github.Client{Exec: g.exec} }

func (g *fakeGH) exec(_ context.Context, _, stdin string, args ...string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, args)
	switch strings.Join(args[:2], " ") {
	case "auth status":
		return "", g.authErr
	case "pr list":
		var list []map[string]any
		if n, ok := g.prs[argAfter(args, "--head")]; ok {
			list = append(list, map[string]any{"number": n, "url": prURL(n), "state": "OPEN"})
		}
		out, err := json.Marshal(list)
		return string(out), err
	case "pr create":
		n := g.next
		g.next++
		g.prs[argAfter(args, "--head")] = n
		g.titles = append(g.titles, argAfter(args, "--title"))
		g.bodies = append(g.bodies, stdin)
		return "Creating pull request\n\n" + prURL(n) + "\n", nil
	}
	return "", errors.New("unexpected gh call: " + strings.Join(args, " "))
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
	// The pull request is merged on GitHub, so approving does not merge here.
	var out struct {
		Results []struct {
			OK    bool
			Error string
		}
	}
	f.call(http.MethodPost, "/api/mutations", f.human, map[string]any{"mutations": []any{
		map[string]any{"id": newID(t), "name": "issue.approve", "args": map[string]any{"id": issue}},
	}}, &out)
	if len(out.Results) != 1 || out.Results[0].OK || !strings.Contains(out.Results[0].Error, "merged on GitHub") {
		t.Fatalf("approve: %+v", out.Results)
	}
	if got := f.run(issue).State; got != "reviewing" {
		t.Fatalf("state after approve %s", got)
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
		"브랜치를 push하고 PR을 연 다음 `mt done`을 부른다. 머지는 GitHub에서 한다.",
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
	gh.mu.Lock()
	gh.prs["mt/test-1"] = 9
	gh.mu.Unlock()
	refs := gitIn(t, origin, "for-each-ref")
	f.call(http.MethodPost, "/api/agent/done", f.runToken(second.ID), map[string]string{"summary": "PR 열었음"}, nil)
	f.waitState(issue, "reviewing")
	number, url, _ := f.waitPull(second.ID)
	if number != 9 || url != prURL(9) || gh.created() != 0 || gitIn(t, origin, "for-each-ref") != refs {
		t.Fatalf("pull request %d %q, created %d", number, url, gh.created())
	}
	if !hasEvent(f.events(second.ID), "action: ", "PR #9 찾음: "+prURL(9)) {
		t.Errorf("events %q", f.events(second.ID))
	}
}

func TestSubIssuesMergeLocallyInAGitHubProject(t *testing.T) {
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
	if strings.Contains(f.terminal(run.Terminal.String).Job.Message, "PR") {
		t.Errorf("a sub-issue is told about pull requests:\n%s", f.terminal(run.Terminal.String).Job.Message)
	}
	worktree := f.state.Worktree("TEST-2")
	commitFile(t, worktree, "sort.txt", "sort\n", "add sort")
	f.call(http.MethodPost, "/api/agent/done", f.runToken(run.ID), map[string]string{"summary": "정렬 추가"}, nil)
	f.waitState(child, "reviewing")
	f.mutate("issue.approve", map[string]any{"id": child})
	f.waitState(child, "succeeded")
	if _, err := os.Stat(repo + "/sort.txt"); err != nil {
		t.Fatalf("sub-issue not merged locally: %v", err)
	}
	if len(gh.calls) != 0 || gitIn(t, origin, "branch", "--list", "mt/*") != "" {
		t.Fatalf("gh calls %v", gh.calls)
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
