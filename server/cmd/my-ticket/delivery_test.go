package main

import (
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"my-ticket/server/internal/brief"
)

// A terminal that refuses an answer for a moment still gets it, without a reconnect.
func TestRefusedAnswerIsDeliveredAgain(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.hub.RetryAfter = 50 * time.Millisecond
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue, run, token := f.agentRun()
	address := run.Terminal.String
	f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "정렬 기준?"}, nil, http.StatusNoContent)
	f.waitState(issue, "waiting")

	f.tool.FailDeliver(errors.New("terminal is blocked"))
	f.mutate("run.answer", map[string]any{"id": run.ID, "body": "생성일"})
	eventually(t, func() bool {
		return slices.ContainsFunc(f.events(run.ID), func(e string) bool { return strings.Contains(e, "전달 실패") })
	}, func() string { return "no delivery failure in the history" })
	f.tool.FailDeliver(nil)
	f.waitState(issue, "running")
	if delivered := f.terminal(address).Delivered; !slices.Equal(delivered, []string{brief.Answer("생성일")}) {
		t.Fatalf("delivered %q", delivered)
	}
}

func TestRefusedApprovalIsDeliveredAgain(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.hub.RetryAfter = 50 * time.Millisecond
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.deployBot()
	f.startRunner([]string{"claude"}, nil)
	issue, _, _, _ := f.toReview("hello.txt", "hello\n")
	address := f.run(issue).Terminal.String

	f.tool.FailDeliver(errors.New("terminal is blocked"))
	f.mutate("issue.approve", map[string]any{"id": issue})
	time.Sleep(150 * time.Millisecond)
	f.tool.FailDeliver(nil)
	f.waitState(issue, "running")
	eventually(t, func() bool {
		return slices.Contains(f.terminal(address).Delivered, "승인됨. 테스트하고 머지한 뒤 `mt done --summary`를 다시 부른다.")
	}, func() string { return "approval not delivered" })
}

// A terminal that would not close is closed after the runner reconnects.
func TestCancelThatFailedIsTriedAgain(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	stop := f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue, run, _ := f.agentRun()
	address := run.Terminal.String

	f.tool.FailCancel(errors.New("hc is not answering"))
	f.mutate("run.cancel", map[string]any{"id": run.ID})
	f.waitState(issue, "canceled")
	eventually(t, func() bool {
		file, err := f.state.Load(run.ID)
		return err == nil && file.Ended
	}, func() string { return "run file forgotten while its terminal lives" })
	if _, err := f.state.FindByDir(f.state.Worktree("TEST-1")); err == nil {
		t.Fatal("mt still finds the canceled run")
	}

	f.tool.FailCancel(nil)
	stop()
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	eventually(t, func() bool { return !f.terminal(address).Alive }, func() string { return "terminal still alive" })
	eventually(t, func() bool { files, _ := f.state.List(); return len(files) == 0 }, func() string { return "run file kept" })
}

// The project's GitHub repository changed after the pull request was opened:
// the runner keeps following the pull request where it is, and approving it
// fails instead of merging the same number in the other repository.
func TestPullRequestStaysInItsRepository(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	f.startRunner([]string{"claude"}, nil)
	issue, _, worktree, _ := f.pullReady()
	f.setProject(map[string]any{"github_repo": "acme/other"})
	before := gh.viewCalls()
	eventually(t, func() bool { return gh.viewCalls() > before+2 }, func() string { return "pull request not checked" })
	gh.mu.Lock()
	for _, call := range gh.calls {
		if call[1] == "view" && argAfter(call, "--repo") != ghRepo {
			t.Errorf("checked %v", call)
		}
	}
	gh.mu.Unlock()

	f.mutate("issue.approve", map[string]any{"id": issue})
	failed := f.waitState(issue, "failed")
	if !strings.Contains(failed.Error.String, "acme/other") || len(gh.merged) != 0 {
		t.Fatalf("error %q, merged %v", failed.Error.String, gh.merged)
	}
	if _, err := os.Stat(worktree); err != nil {
		t.Fatal(err)
	}
}
