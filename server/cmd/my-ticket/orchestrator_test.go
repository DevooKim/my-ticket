package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/brief"
)

const orchestratorBot = "01938240-6c00-7000-8000-000000000003"

// heard waits until a terminal got a line starting with prefix.
func (f *runnerFixture) heard(address, prefix string) string {
	f.t.Helper()
	var line string
	eventually(f.t, func() bool {
		i := slices.IndexFunc(f.terminal(address).Delivered, func(s string) bool { return strings.HasPrefix(s, prefix) })
		if i >= 0 {
			line = f.terminal(address).Delivered[i]
		}
		return i >= 0
	}, func() string { return fmt.Sprintf("%q not delivered: %q", prefix, f.terminal(address).Delivered) })
	return line
}

// endTurn makes the agent in a terminal work, then stop.
func (f *runnerFixture) endTurn(address string) {
	f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
	f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
}

// subIssue creates a sub-issue as the bot whose run token is given.
func (f *runnerFixture) subIssue(token string, body map[string]any) string {
	f.t.Helper()
	body["project_id"], body["parent_id"], body["status"] = "TEST", "TEST-1", "todo"
	var created struct {
		ID         string `json:"id"`
		CreatedBy  string `json:"created_by"`
		ReviewerID string `json:"reviewer_id"`
	}
	f.call(http.MethodPost, "/api/v1/issues", token, body, &created)
	if created.CreatedBy != orchestratorBot || created.ReviewerID != orchestratorBot {
		f.t.Fatalf("sub-issue made by %s, reviewed by %s", created.CreatedBy, created.ReviewerID)
	}
	f.issues++
	return created.ID
}

func TestOrchestratorSplitsReviewsAndMerges(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	f.setProject(map[string]any{"push_after_merge": true})
	f.mutate("setting.set", map[string]any{"key": "max_running", "value": 1})
	f.mutate("bot.create", map[string]any{"id": newID(t), "name": "worker", "ade": "claude", "role": "worker", "scope": "commit"})
	f.startRunner([]string{"claude"}, nil)

	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	address, token := orch.Terminal.String, f.runToken(orch.ID)
	first := f.terminal(address).Job.Message
	for _, want := range []string{"## 봇 지시문\n이 이슈를 하위 이슈로 나눠", "- 코드를 직접 고치지 않는다.", "`--blocked-by`를 건다.",
		"하위 이슈가 모두 완료되면 전체를 점검하고 `mt done`을 부른다."} {
		if !strings.Contains(first, want) {
			t.Fatalf("orchestrator first message lacks %q:\n%s", want, first)
		}
	}

	a := f.subIssue(token, map[string]any{"title": "목록 API", "description": "정렬 인자를 받는다.", "assignee_id": "claude-opus"})
	b := f.subIssue(token, map[string]any{"title": "목록 화면", "description": "정렬 단추를 단다.", "assignee_id": "worker",
		"assign_model": "sonnet", "assign_effort": "low", "blocked_by": []string{"TEST-2"}})
	if res := f.mutateAs(token, "issue.create", map[string]any{"id": newID(t), "project_id": f.project, "title": "x", "parent_id": a}); res.OK {
		t.Fatal("a sub-issue got a sub-issue")
	}
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "이른 완료"}, nil, http.StatusConflict)

	// With one run slot, the first child waits until the orchestrator ends its turn.
	if got := f.run(a).State; got != "queued" {
		t.Fatalf("first child %s while the orchestrator works", got)
	}
	f.endTurn(address)
	f.waitState(parent, "waiting_children")
	runA := f.waitState(a, "running")
	if runA.BaseBranch.String != "mt/test-1" {
		t.Fatalf("first child grew from %s", runA.BaseBranch.String)
	}
	if msg := f.terminal(runA.Terminal.String).Job.Message; !strings.Contains(msg, "러너가 상위 이슈의 브랜치에 머지한다.") {
		t.Fatalf("child first message:\n%s", msg)
	}
	if n := f.countRuns(b); n != 0 {
		t.Fatalf("blocked child has %d runs", n)
	}

	// Its review request goes to the orchestrator, not to the person.
	f.done(f.runToken(runA.ID), f.state.Worktree("TEST-2"), "api.txt")
	f.waitState(a, "reviewing")
	if got := f.heard(address, "하위 이슈 TEST-2 확인 필요: 파일 추가"); !strings.Contains(got, "`mt approve TEST-2`") || !strings.Contains(got, "`mt/test-2`") {
		t.Fatalf("review news %q", got)
	}
	f.waitState(parent, "running")
	if res := f.mutateAs(f.human, "issue.approve", map[string]any{"id": a}); res.OK {
		t.Fatal("the person approved a sub-issue the orchestrator reviews")
	}
	f.call(http.MethodPost, "/api/v1/issues/TEST-2/approve", token, nil, nil)
	f.endTurn(address)
	f.waitState(a, "succeeded")
	if _, err := os.Stat(filepath.Join(f.state.Worktree("TEST-1"), "api.txt")); err != nil {
		t.Fatalf("not merged into the parent's worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "api.txt")); err == nil {
		t.Fatal("a child reached main")
	}

	// The blocked child starts only now, with the model the orchestrator chose.
	f.waitState(parent, "waiting_children")
	runB := f.waitState(b, "running")
	if runB.Model.String != "sonnet" || runB.Effort.String != "low" {
		t.Fatalf("second child model %q effort %q", runB.Model.String, runB.Effort.String)
	}
	if job := f.terminal(runB.Terminal.String).Job; job.Model != "sonnet" || job.Effort != "low" {
		t.Fatalf("second child started with %q %q", job.Model, job.Effort)
	}

	// A child's question goes to the orchestrator, which answers it.
	f.call(http.MethodPost, "/api/agent/ask", f.runToken(runB.ID), map[string]string{"body": "정렬 기준?"}, nil, http.StatusNoContent)
	f.waitState(b, "waiting")
	if got := f.heard(address, "하위 이슈 TEST-3 질문: 정렬 기준?"); !strings.Contains(got, "`mt answer TEST-3 \"답\"`") {
		t.Fatalf("question news %q", got)
	}
	f.waitState(parent, "running")
	f.call(http.MethodPost, "/api/v1/issues/TEST-3/answer", token, map[string]string{"body": "생성일"}, nil)
	f.heard(runB.Terminal.String, brief.Answer("생성일"))
	f.waitState(b, "running")
	f.endTurn(address)
	f.waitState(parent, "waiting_children")

	// It sends the first result back, then approves the second attempt.
	f.done(f.runToken(runB.ID), f.state.Worktree("TEST-3"), "screen.txt")
	f.waitState(b, "reviewing")
	f.heard(address, "하위 이슈 TEST-3 확인 필요")
	f.waitState(parent, "running")
	f.call(http.MethodPost, "/api/v1/issues/TEST-3/rework", token, map[string]string{"body": "빈 목록도"}, nil)
	f.endTurn(address)
	retry := f.waitState(b, "running")
	if retry.Attempt != 2 || retry.Terminal.String != runB.Terminal.String {
		t.Fatalf("rework attempt %d in %s", retry.Attempt, retry.Terminal.String)
	}
	f.heard(runB.Terminal.String, brief.Rework("빈 목록도"))
	f.done(f.runToken(retry.ID), f.state.Worktree("TEST-3"), "empty.txt")
	f.waitState(b, "reviewing")
	f.waitState(parent, "running")
	f.call(http.MethodPost, "/api/v1/issues/TEST-3/approve", token, nil, nil)
	f.endTurn(address)
	f.waitState(b, "succeeded")

	// The last merge wakes the orchestrator, which hands the whole to the person.
	f.heard(address, brief.NewsAllDone)
	f.waitState(parent, "running")
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "목록 정렬 완료"}, nil)
	f.waitState(parent, "reviewing")
	if got := f.notices(parent); !slices.Equal(got, []notice{{Type: "review", Body: "목록 정렬 완료"}}) {
		t.Fatalf("parent notices %+v", got)
	}
	for _, child := range []string{a, b} {
		if got := f.notices(child); len(got) != 0 {
			t.Fatalf("sub-issue reached the inbox: %+v", got)
		}
	}
	f.mutate("issue.approve", map[string]any{"id": parent})
	f.waitState(parent, "succeeded")
	for _, name := range []string{"api.txt", "screen.txt", "empty.txt"} {
		if _, err := os.Stat(filepath.Join(repo, name)); err != nil {
			t.Fatalf("%s not on main: %v", name, err)
		}
	}
	if refs := gitIn(t, origin, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/main" {
		t.Fatalf("origin refs %q", refs)
	}
	if got := f.issueStatus(parent); got != "done" {
		t.Fatalf("parent %s", got)
	}
}

func (f *runnerFixture) countRuns(issue string) int {
	f.t.Helper()
	var n int
	if err := f.conn.QueryRow(`SELECT count(*) FROM runs WHERE issue_id = ?`, issue).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestCancelingTheOrchestratorCancelsItsChildren(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	token := f.runToken(orch.ID)
	child := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})
	f.waitState(child, "running")
	f.endTurn(orch.Terminal.String)
	f.waitState(parent, "waiting_children")

	f.mutate("run.cancel", map[string]any{"id": orch.ID})
	f.waitState(parent, "canceled")
	f.waitState(child, "canceled")
}
