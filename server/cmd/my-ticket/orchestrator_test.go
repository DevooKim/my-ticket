package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/mutate"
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
	// Neither the sub-issue's own bot nor another bot may approve it.
	if res := f.mutateAs(f.runToken(runA.ID), "issue.approve", map[string]any{"id": a}); res.OK {
		t.Fatal("a bot approved a sub-issue the orchestrator reviews")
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

// Sub-issues that had not started stay put once their parent's run is
// canceled: they go back to the backlog, and editing them starts nothing.
func TestCancelingTheOrchestratorHoldsSubIssuesThatHadNotStarted(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.mutate("setting.set", map[string]any{"key": "max_running", "value": 1})
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	token := f.runToken(orch.ID)
	queued := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})
	blocked := f.subIssue(token, map[string]any{"title": "목록 화면", "assignee_id": "claude-opus", "blocked_by": []string{"TEST-2"}})
	if got := f.run(queued).State; got != "queued" {
		t.Fatalf("first child %s while the orchestrator works", got)
	}

	f.mutate("run.cancel", map[string]any{"id": orch.ID})
	f.waitState(parent, "canceled")
	f.waitState(queued, "canceled")
	for _, child := range []string{queued, blocked} {
		if got := f.issueStatus(child); got != "backlog" {
			t.Fatalf("child %s after the parent's cancel", got)
		}
		f.mutate("issue.update", map[string]any{"id": child, "patch": map[string]any{"title": "고친 제목"}})
	}
	f.mutate("issue.update", map[string]any{"id": queued, "patch": map[string]any{"status": "done"}})
	time.Sleep(200 * time.Millisecond)
	if a, b := f.countRuns(queued), f.countRuns(blocked); a != 1 || b != 0 {
		t.Fatalf("runs after edits: %d, %d", a, b)
	}
}

// The runner reports an idle agent twice per idle stretch. When news
// resumes the orchestrator between the two, the second report is stale and
// must not send the run back to waiting_children.
func TestNewsAfterAnIdleReportKeepsTheOrchestratorRunning(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	// Wide enough that the news lands between the two reports.
	f.idleAfter = 300 * time.Millisecond
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	address, token := orch.Terminal.String, f.runToken(orch.ID)
	child := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})
	runChild := f.waitState(child, "running")
	f.endTurn(address)
	f.waitState(parent, "waiting_children")

	f.call(http.MethodPost, "/api/agent/ask", f.runToken(runChild.ID), map[string]string{"body": "정렬 기준?"}, nil, http.StatusNoContent)
	f.heard(address, "하위 이슈 TEST-2 질문: 정렬 기준?")
	f.waitState(parent, "running")
	time.Sleep(2 * f.idleAfter)
	if got := f.run(parent).State; got != "running" {
		t.Fatalf("orchestrator %s after reading news", got)
	}
}

// activities lists what an issue's timeline got: type, who, the sub-issue's key and the note.
func (f *runnerFixture) activities(issue string) []string {
	f.t.Helper()
	rows, err := f.conn.QueryContext(f.t.Context(), `SELECT a.type, a.actor_id, COALESCE(a.from_value, ''), COALESCE(c.number, 0) FROM activities a
		LEFT JOIN issues c ON c.id = a.to_value WHERE a.issue_id = ? AND a.type LIKE 'child_%' ORDER BY a.created_at, a.id`, issue)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var kind, actor, note string
		var number int
		if err := rows.Scan(&kind, &actor, &note, &number); err != nil {
			f.t.Fatal(err)
		}
		who := "person"
		if actor == orchestratorBot {
			who = "orchestrator"
		}
		out = append(out, fmt.Sprintf("%s %s TEST-%d %s", kind, who, number, note))
	}
	return out
}

func TestPersonStepsInOnSubIssues(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.mutate("setting.set", map[string]any{"key": "max_running", "value": 3})
	f.startRunner([]string{"claude"}, nil)

	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	address, token := orch.Terminal.String, f.runToken(orch.ID)
	a := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})
	b := f.subIssue(token, map[string]any{"title": "목록 화면", "assignee_id": "claude-opus"})
	f.endTurn(address)
	f.waitState(parent, "waiting_children")

	// The person sends the first result back and approves the next one; the orchestrator hears both and goes on.
	runA := f.waitState(a, "running")
	f.done(f.runToken(runA.ID), f.state.Worktree("TEST-2"), "api.txt")
	f.waitState(a, "reviewing")
	f.heard(address, "하위 이슈 TEST-2 확인 필요")
	f.waitState(parent, "running")
	f.endTurn(address)
	f.waitState(parent, "waiting_children")
	if res := f.mutateAs(f.human, "issue.rework", map[string]any{"id": a, "body": "빈 목록도"}); !res.OK {
		t.Fatalf("the person's rework: %+v", res)
	}
	if got := f.heard(address, "하위 이슈 TEST-2: 사람이 수정 요청을 했다. 의견: 빈 목록도"); !strings.Contains(got, "`mt rework`를 다시 부르지 않는다") {
		t.Fatalf("rework news %q", got)
	}
	f.waitState(parent, "running")
	retry := f.waitState(a, "running")
	if retry.Attempt != 2 || retry.Feedback.String != "빈 목록도" {
		t.Fatalf("rework attempt %d feedback %q", retry.Attempt, retry.Feedback.String)
	}
	f.done(f.runToken(retry.ID), f.state.Worktree("TEST-2"), "empty.txt")
	f.waitState(a, "reviewing")
	f.heard(address, "하위 이슈 TEST-2 확인 필요")
	if res := f.mutateAs(f.human, "issue.approve", map[string]any{"id": a}); !res.OK {
		t.Fatalf("the person's approve: %+v", res)
	}
	f.heard(address, "하위 이슈 TEST-2: 사람이 승인했다")
	f.waitState(a, "succeeded")
	for _, name := range []string{"api.txt", "empty.txt"} {
		if _, err := os.Stat(filepath.Join(f.state.Worktree("TEST-1"), name)); err != nil {
			t.Fatalf("%s not merged into the parent's worktree: %v", name, err)
		}
	}

	// A failed sub-issue is run again by the person instead of being closed and rebuilt.
	runB := f.waitState(b, "running")
	f.call(http.MethodPost, "/api/agent/fail", f.runToken(runB.ID), map[string]string{"body": "빌드 깨짐"}, nil, http.StatusNoContent)
	f.waitState(b, "failed")
	f.heard(address, "하위 이슈 TEST-3 실패: 빌드 깨짐")
	f.waitState(parent, "running")
	if res := f.mutateAs(f.human, "run.retry", map[string]any{"id": runB.ID}); !res.OK {
		t.Fatalf("the person's retry: %+v", res)
	}
	f.heard(address, "하위 이슈 TEST-3: 사람이 재실행했다")
	runB2 := f.waitState(b, "running")
	if runB2.Attempt != 2 {
		t.Fatalf("retry attempt %d", runB2.Attempt)
	}

	// The person answers its question, and reassigns it to another bot.
	f.call(http.MethodPost, "/api/agent/ask", f.runToken(runB2.ID), map[string]string{"body": "정렬 기준?"}, nil, http.StatusNoContent)
	f.waitState(b, "waiting")
	f.heard(address, "하위 이슈 TEST-3 질문: 정렬 기준?")
	if res := f.mutateAs(f.human, "run.answer", map[string]any{"id": runB2.ID, "body": "생성일"}); !res.OK {
		t.Fatalf("the person's answer: %+v", res)
	}
	f.heard(address, "하위 이슈 TEST-3: 사람이 질문에 답했다. 답: 생성일")
	f.heard(runB2.Terminal.String, brief.Answer("생성일"))
	f.waitState(b, "running")
	worker := newID(t)
	f.mutate("bot.create", map[string]any{"id": worker, "name": "worker", "ade": "claude", "role": "worker", "scope": "commit"})
	f.mutate("issue.update", map[string]any{"id": b, "patch": map[string]any{"assignee_id": worker, "status": "todo", "assign_model": "sonnet"}})
	f.heard(address, "하위 이슈 TEST-3: 사람이 담당을 worker(으)로 바꿨다")
	if got := f.waitState(b, "running"); got.Attempt != 3 || got.Model.String != "sonnet" {
		t.Fatalf("reassigned run attempt %d model %q", got.Attempt, got.Model.String)
	}

	// The parent's timeline keeps what was done to its sub-issues.
	want := []string{"child_rework person TEST-2 빈 목록도", "child_approve person TEST-2 "}
	if got := f.activities(parent); !slices.Equal(got, want) {
		t.Fatalf("parent activities %q, want %q", got, want)
	}
}

// News of sub-issues is lost while the orchestrator's run is failed; the
// next attempt reads where each sub-issue stands in its first message.
func TestRetriedOrchestratorHearsWhereSubIssuesStand(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	token := f.runToken(orch.ID)
	a := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})
	b := f.subIssue(token, map[string]any{"title": "목록 화면", "assignee_id": "claude-opus"})
	f.tool.Exit(orch.Terminal.String)
	f.waitState(parent, "failed")

	runA := f.waitState(a, "running")
	f.done(f.runToken(runA.ID), f.state.Worktree("TEST-2"), "api.txt")
	f.waitState(a, "reviewing")
	runB := f.waitState(b, "running")
	f.call(http.MethodPost, "/api/agent/ask", f.runToken(runB.ID), map[string]string{"body": "정렬 기준?"}, nil, http.StatusNoContent)
	f.waitState(b, "waiting")

	f.mutate("run.retry", map[string]any{"id": orch.ID})
	next := f.waitState(parent, "running")
	first := f.terminal(next.Terminal.String).Job.Message
	for _, want := range []string{
		"## 하위 이슈\n지난 시도 뒤의 하위 이슈 소식은 이 터미널에 오지 않았다.",
		"- TEST-2 목록 API [확인 필요] · 실행: 확인 대기\n  요약: 파일 추가\n  `mt approve TEST-2` 또는 `mt rework TEST-2 \"의견\"`",
		"- TEST-3 목록 화면 [진행 중] · 실행: 답변 대기\n  질문: 정렬 기준?\n  `mt answer TEST-3 \"답\"`",
	} {
		if !strings.Contains(first, want) {
			t.Fatalf("retried orchestrator's first message lacks %q:\n%s", want, first)
		}
	}
}

// Sub-issues nobody runs send no news. The orchestrator hears which ones
// they are when it waits on them; if it stops again on the same picture,
// the person gets a question in the inbox.
func TestOrchestratorHearsThatSubIssuesCannotRun(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	address, token := orch.Terminal.String, f.runToken(orch.ID)
	f.subIssue(token, map[string]any{"title": "디자인 검토", "assignee_id": mutate.SeedActorID})
	unassigned := f.subIssue(token, map[string]any{"title": "목록 화면"})

	f.endTurn(address)
	news := f.heard(address, "하위 이슈가 스스로 진행되지 않는다.")
	for _, want := range []string{"\n- TEST-2 담당자가 사람\n", "\n- TEST-3 담당자 없음\n", "`mt issue update KEY --assign 봇 --status todo`", "`mt ask`"} {
		if !strings.Contains(news, want) {
			t.Fatalf("stall news lacks %q:\n%s", want, news)
		}
	}
	f.waitState(parent, "running")
	if got := f.notices(parent); len(got) != 0 {
		t.Fatalf("the person was asked before the orchestrator: %+v", got)
	}

	// It stops again without changing anything: the person is asked.
	f.endTurn(address)
	f.waitState(parent, "waiting")
	want := []notice{{Type: "question", Body: "진행할 수 없는 하위 이슈:\n- TEST-2 담당자가 사람\n- TEST-3 담당자 없음"}}
	if got := f.notices(parent); !slices.Equal(got, want) {
		t.Fatalf("parent notices %+v", got)
	}
	f.mutate("run.answer", map[string]any{"id": orch.ID, "body": "TEST-2는 내가 한다"})
	f.heard(address, brief.Answer("TEST-2는 내가 한다"))
	f.waitState(parent, "running")
	f.endTurn(address)
	f.waitState(parent, "waiting_children")
	time.Sleep(200 * time.Millisecond)
	if got := f.run(parent).State; got != "waiting_children" {
		t.Fatalf("orchestrator %s after the person heard of it", got)
	}

	// Once a sub-issue moves again, a later stall is news again.
	f.mutate("issue.update", map[string]any{"id": unassigned, "patch": map[string]any{"assignee_id": seedBot, "status": "todo"}})
	child := f.waitState(unassigned, "running")
	f.call(http.MethodPost, "/api/agent/fail", f.runToken(child.ID), map[string]string{"body": "빌드 깨짐"}, nil, http.StatusNoContent)
	f.heard(address, "하위 이슈 TEST-3 실패: 빌드 깨짐")
	f.waitState(parent, "running")
	f.endTurn(address)
	eventually(t, func() bool {
		return slices.ContainsFunc(f.terminal(address).Delivered, func(s string) bool {
			return strings.Contains(s, "이대로는 소식이 오지 않는다.\n- TEST-2 담당자가 사람\n- TEST-3 실패: ")
		})
	}, func() string { return fmt.Sprintf("no second stall news: %q", f.terminal(address).Delivered) })
}

// The cases that leave an orchestrator waiting with nothing to wake it.
func TestOrchestratorHearsOfEachStall(t *testing.T) {
	for _, tc := range []struct {
		name string
		// stall makes the only sub-issue stop moving; it returns the line expected.
		// The agent reads any news it causes before it ends its turn.
		stall func(f *runnerFixture, token, address string) string
	}{
		{"left to the person", func(f *runnerFixture, token, _ string) string {
			f.subIssue(token, map[string]any{"title": "디자인 검토", "assignee_id": mutate.SeedActorID})
			return "- TEST-2 담당자가 사람"
		}},
		{"queued run canceled by the person", func(f *runnerFixture, token, address string) string {
			// The orchestrator holds the only run slot, so the sub-issue waits in the queue.
			child := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})
			if got := f.run(child).State; got != "queued" {
				f.t.Fatalf("child %s", got)
			}
			f.mutate("run.cancel", map[string]any{"id": f.run(child).ID})
			f.heard(address, "하위 이슈 TEST-2: 사람이 실행을 취소했다.")
			return "- TEST-2 실행 취소됨"
		}},
		{"waits for the orchestrator's review", func(f *runnerFixture, token, address string) string {
			f.mutate("setting.set", map[string]any{"key": "max_running", "value": 2})
			child := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})
			run := f.waitState(child, "running")
			f.done(f.runToken(run.ID), f.state.Worktree("TEST-2"), "api.txt")
			f.waitState(child, "reviewing")
			f.heard(address, "하위 이슈 TEST-2 확인 필요")
			return "- TEST-2 확인 대기: `mt approve TEST-2` 또는 `mt rework TEST-2 \"의견\"`"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunnerFixture(t, "review")
			f.setRepo(reviewRepoPath(t))
			f.mutate("setting.set", map[string]any{"key": "max_running", "value": 1})
			f.startRunner([]string{"claude"}, nil)
			parent := f.assign(orchestratorBot)
			orch := f.waitState(parent, "running")
			address := orch.Terminal.String
			want := tc.stall(f, f.runToken(orch.ID), address)
			f.endTurn(address)
			eventually(t, func() bool {
				return slices.ContainsFunc(f.terminal(address).Delivered, func(s string) bool {
					return strings.HasPrefix(s, "하위 이슈가 스스로 진행되지 않는다.") && strings.Contains(s, "\n"+want+"\n")
				})
			}, func() string { return fmt.Sprintf("no stall news with %q: %q", want, f.terminal(address).Delivered) })
		})
	}
}

func reviewRepoPath(t *testing.T) string {
	repo, _ := reviewRepo(t)
	return repo
}

// What mt issue update sends from an orchestrator's worktree: the run token follows the server's rules.
func TestOrchestratorEditsASubIssueDescriptionAndClearsItsAssignee(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, nil)
	parent := f.assign(orchestratorBot)
	token := f.runToken(f.waitState(parent, "running").ID)
	child := f.subIssue(token, map[string]any{"title": "목록 API", "description": "처음 설명", "assignee_id": "claude-opus", "status": "backlog"})

	var row map[string]any
	f.call(http.MethodPatch, "/api/v1/issues/TEST-2", token, map[string]any{"description": "고친 설명\n둘째 줄"}, &row)
	if row["description"] != "고친 설명\n둘째 줄" {
		t.Fatalf("description %v", row["description"])
	}
	f.call(http.MethodPatch, "/api/v1/issues/TEST-2", token, map[string]any{"assignee_id": nil}, &row)
	var assignee sql.NullString
	if err := f.conn.QueryRow(`SELECT assignee_id FROM issues WHERE id = ?`, child).Scan(&assignee); err != nil || assignee.Valid {
		t.Fatalf("assignee %v %v", assignee, err)
	}
	// Moving the sub-issue under another parent is a person's call.
	var refused map[string]any
	f.call(http.MethodPatch, "/api/v1/issues/TEST-2", token, map[string]any{"parent_id": nil}, &refused, http.StatusBadRequest)
}
