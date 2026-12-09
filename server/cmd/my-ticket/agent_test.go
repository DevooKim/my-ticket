package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
)

// agentRun starts a run for a new issue and returns it with its run token.
func (f *runnerFixture) agentRun() (issue string, run db.Run, token string) {
	f.t.Helper()
	issue = f.assign(seedBot)
	run = f.waitState(issue, "running")
	file, err := f.state.FindByDir(f.state.Worktree(fmt.Sprintf("TEST-%d", f.issues)))
	if err != nil || file.Run != run.ID {
		f.t.Fatalf("run file: %+v %v", file, err)
	}
	return issue, run, file.Token
}

func (f *runnerFixture) events(run string) []string {
	f.t.Helper()
	rows, err := f.conn.QueryContext(f.t.Context(), `SELECT type || ': ' || body FROM run_events WHERE run_id = ? ORDER BY n`, run)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var events []string
	for rows.Next() {
		var event string
		if err := rows.Scan(&event); err != nil {
			f.t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

func (f *runnerFixture) waitEvents(run string, n int) []string {
	f.t.Helper()
	var events []string
	eventually(f.t, func() bool { events = f.events(run); return len(events) >= n },
		func() string { return fmt.Sprintf("run events %q, want %d", events, n) })
	return events
}

func count(list []string, value string) int {
	n := 0
	for _, v := range list {
		if v == value {
			n++
		}
	}
	return n
}

func TestAgentLogsAskAndHearsTheAnswer(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	stop := f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue, run, token := f.agentRun()
	address := run.Terminal.String

	f.call(http.MethodPost, "/api/agent/log", token, map[string]string{"type": "thought", "body": "목록 API부터 본다"}, nil, http.StatusNoContent)
	f.call(http.MethodPost, "/api/agent/log", token, map[string]string{"type": "action", "body": "정렬 함수 추가"}, nil, http.StatusNoContent)
	f.call(http.MethodPost, "/api/agent/log", token, map[string]string{"type": "result", "body": "x"}, nil, http.StatusUnprocessableEntity)
	f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "정렬 기준: 생성일 또는 우선순위?"}, nil, http.StatusNoContent)
	f.waitState(issue, "waiting")

	// The agent ends its turn: an idle or working terminal must not end the ask.
	f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
	f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
	// A dialog during the wait is recorded; clearing it still leaves the ask open.
	f.tool.Emit(address, adapter.Event{Kind: adapter.Blocked, Detail: "Allow this command?"})
	f.waitEvents(run.ID, 4)
	f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
	f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
	time.Sleep(10 * idleAfter)
	if got := f.run(issue).State; got != "waiting" {
		t.Fatalf("ask wait ended by the terminal: %s", got)
	}
	// Nor does a reconnect, which reports every held run as running.
	stop()
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	time.Sleep(10 * idleAfter)
	if got := f.run(issue).State; got != "waiting" {
		t.Fatalf("ask wait ended by a reconnect: %s", got)
	}
	if delivered := f.terminal(address).Delivered; len(delivered) != 0 {
		t.Fatalf("delivered while waiting for an answer: %q", delivered)
	}

	// The web answer is typed into the terminal and the run goes on.
	f.mutate("run.answer", map[string]any{"id": run.ID, "body": "생성일"})
	f.waitState(issue, "running")
	if delivered := f.terminal(address).Delivered; !slices.Equal(delivered, []string{brief.Answer("생성일")}) {
		t.Fatalf("delivered %q", delivered)
	}
	want := []string{
		"thought: 목록 API부터 본다", "action: 정렬 함수 추가", "question: 정렬 기준: 생성일 또는 우선순위?",
		"question: Allow this command?", "answer: 생성일",
	}
	if got := f.events(run.ID); !slices.Equal(got, want) {
		t.Fatalf("run events %q", got)
	}
	var out struct{ Results []mutate.Result }
	f.call(http.MethodPost, "/api/mutations", f.human, map[string]any{"mutations": []any{map[string]any{
		"id": newID(t), "name": "run.answer", "args": map[string]any{"id": run.ID, "body": "again"},
	}}}, &out)
	if len(out.Results) != 1 || out.Results[0].OK {
		t.Fatalf("answered a running run: %+v", out.Results)
	}
}

func TestAgentAnswerToTerminalDialogIsRefused(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue, run, _ := f.agentRun()
	f.tool.Emit(run.Terminal.String, adapter.Event{Kind: adapter.Blocked, Detail: "trust this folder"})
	f.waitState(issue, "waiting")
	var out struct{ Results []mutate.Result }
	f.call(http.MethodPost, "/api/mutations", f.human, map[string]any{"mutations": []any{map[string]any{
		"id": newID(t), "name": "run.answer", "args": map[string]any{"id": run.ID, "body": "yes"},
	}}}, &out)
	if len(out.Results) != 1 || out.Results[0].OK || out.Results[0].Error != "run is not waiting for an answer" {
		t.Fatalf("answered a terminal dialog: %+v", out.Results)
	}
	// The person answers in the terminal; it works again and so does the run.
	f.tool.Emit(run.Terminal.String, adapter.Event{Kind: adapter.Working})
	f.waitState(issue, "running")
}

func TestAgentDoneAndFail(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))

	// A review project parks the run for the reviewer.
	issue, run, token := f.agentRun()
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": " "}, nil, http.StatusConflict)
	var done struct{ State string }
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "썸네일 320px로 변경. 테스트 통과"}, &done)
	if done.State != "reviewing" {
		t.Fatalf("done state %q", done.State)
	}
	got := f.waitState(issue, "reviewing")
	if got.Summary.String != "썸네일 320px로 변경. 테스트 통과" {
		t.Fatalf("summary %q", got.Summary.String)
	}
	var status string
	if err := f.conn.QueryRow(`SELECT status FROM issues WHERE id = ?`, issue).Scan(&status); err != nil || status != "in_review" {
		t.Fatalf("issue status %q: %v", status, err)
	}
	if events := f.events(run.ID); !slices.Equal(events, []string{"result: 썸네일 320px로 변경. 테스트 통과"}) {
		t.Fatalf("run events %q", events)
	}
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "again"}, nil, http.StatusConflict)
	// The agent quitting after mt done does not fail the run.
	f.tool.Exit(run.Terminal.String)
	time.Sleep(10 * idleAfter)
	if got := f.run(issue).State; got != "reviewing" {
		t.Fatalf("reviewing run after exit: %s", got)
	}

	// mt done while an ask waits is refused.
	issue, _, token = f.agentRun()
	f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "q"}, nil, http.StatusNoContent)
	f.waitState(issue, "waiting")
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "s"}, nil, http.StatusConflict)

	// mt fail ends the run with its reason and closes the terminal.
	issue, run, token = f.agentRun()
	f.call(http.MethodPost, "/api/agent/fail", token, map[string]string{"body": "저장소에 빌드 설정 없음"}, nil, http.StatusNoContent)
	if got := f.waitState(issue, "failed"); got.Error.String != "저장소에 빌드 설정 없음" {
		t.Fatalf("fail reason %q", got.Error.String)
	}
	eventually(t, func() bool { return !f.terminal(run.Terminal.String).Alive }, func() string { return "failed terminal still alive" })
	// Its token ended with the run.
	f.call(http.MethodPost, "/api/agent/log", token, map[string]string{"type": "action", "body": "x"}, nil, http.StatusUnauthorized)
	// Only run tokens reach the agent endpoints.
	f.call(http.MethodGet, "/api/agent/context", f.human, nil, nil, http.StatusForbidden)
}

func TestAgentContextAndFirstMessage(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	f.setRepo(gitRepo(t))
	f.mutate("bot.update", map[string]any{"id": seedBot, "patch": map[string]any{"instructions": "테스트를 먼저 쓴다."}})
	parent, sibling := newID(t), newID(t)
	f.mutate("issue.create", map[string]any{"id": parent, "project_id": f.project, "title": "목록 개선", "description": "목록을 빠르게 만든다."})
	f.mutate("issue.create", map[string]any{"id": sibling, "project_id": f.project, "title": "캐시 추가", "parent_id": parent})
	f.issues = 2
	child := newID(t)
	f.mutate("issue.create", map[string]any{"id": child, "project_id": f.project, "title": "정렬 추가", "description": "생성일 순으로 정렬한다.", "parent_id": parent})
	f.mutate("comment.create", map[string]any{"id": newID(t), "issue_id": child, "body": "내림차순으로."})
	f.issues++
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	f.mutate("issue.update", map[string]any{"id": child, "patch": map[string]any{"assignee_id": seedBot, "status": "todo"}})
	run := f.waitState(child, "running")

	message := f.terminal(run.Terminal.String).Job.Message
	first, _, _ := strings.Cut(message, "\n")
	if first != "TEST-3 정렬 추가" {
		t.Fatalf("first line %q", first)
	}
	for _, want := range []string{
		"TEST-3 정렬 추가\n작성: 나\n\n생성일 순으로 정렬한다.", "## 댓글\n- 나: 내림차순으로.",
		"## 부모 이슈\nTEST-1 목록 개선 [백로그]\n작성: 나\n목록을 빠르게 만든다.",
		"## 봇 지시문\n테스트를 먼저 쓴다.", "테스트와 머지는 러너가 한다.", "- 이 워크트리 안에서만 작업한다. push하지 않는다.",
		"- 다른 에이전트를 띄우지 않는다.",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("first message lacks %q:\n%s", want, message)
		}
	}
	if strings.Contains(message, "형제 이슈") || strings.Contains(message, "배포까지") {
		t.Fatalf("first message has context-only or deploy parts:\n%s", message)
	}

	file, err := f.state.FindByDir(f.state.Worktree("TEST-3"))
	if err != nil {
		t.Fatal(err)
	}
	var b brief.Brief
	f.call(http.MethodGet, "/api/agent/context", file.Token, nil, &b)
	if b.Issue.Key != "TEST-3" || b.Parent == nil || b.Parent.Key != "TEST-1" || len(b.Siblings) != 1 || b.Siblings[0].Key != "TEST-2" ||
		len(b.Comments) != 1 || b.Bot != "claude-opus" || b.Finish != "merge" || b.Scope != "commit" {
		t.Fatalf("context: %+v", b)
	}
	if text := brief.Context(b); !strings.Contains(text, "## 형제 이슈\n- TEST-2 캐시 추가 [백로그]") {
		t.Fatalf("context text:\n%s", text)
	}
}

func TestAgentIdleReminder(t *testing.T) {
	tests := []struct {
		name string
		// act drives the terminal after the run starts; it returns the
		// state the run must end in ("" for any) and how many reminders it got.
		act func(f *runnerFixture, issue, address, token string) (string, int)
	}{
		{"idle before any work is the ADE starting", func(f *runnerFixture, _, address, _ string) (string, int) {
			f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
			return "running", 0
		}},
		{"reminds once, then fails when it stops again", func(f *runnerFixture, issue, address, _ string) (string, int) {
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
			f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
			f.waitNudges(address, 1)
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
			f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
			f.waitState(issue, "failed")
			return "failed", 1
		}},
		{"fails when the reminder gets no reaction", func(f *runnerFixture, issue, address, _ string) (string, int) {
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
			f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
			f.waitState(issue, "failed")
			return "failed", 1
		}},
		{"waiting for an answer is not a stop", func(f *runnerFixture, issue, address, token string) (string, int) {
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
			f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "q"}, nil, http.StatusNoContent)
			f.waitState(issue, "waiting")
			f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
			return "waiting", 0
		}},
		{"mt done is not a stop", func(f *runnerFixture, issue, address, token string) (string, int) {
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
			f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "s"}, nil)
			f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
			return "reviewing", 0
		}},
		{"an answer earns a new reminder", func(f *runnerFixture, issue, address, token string) (string, int) {
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
			f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
			f.waitNudges(address, 1)
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
			f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "q"}, nil, http.StatusNoContent)
			f.waitState(issue, "waiting")
			run := f.run(issue)
			f.mutate("run.answer", map[string]any{"id": run.ID, "body": "a"})
			f.waitState(issue, "running")
			f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
			f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
			// A second reminder, not a failure. What follows depends on
			// whether the agent reacts in time, which other cases cover.
			f.waitNudges(address, 2)
			return "", 2
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRunnerFixture(t, "review")
			f.setRepo(gitRepo(t))
			f.startRunner([]string{"claude"}, make(chan finishCall, 1))
			issue, run, token := f.agentRun()
			state, nudges := tt.act(f, issue, run.Terminal.String, token)
			// Several idle periods pass; nothing more may happen.
			time.Sleep(10 * idleAfter)
			got := f.run(issue)
			if state != "" && got.State != state {
				t.Fatalf("run state %s (%s), want %s", got.State, got.Error.String, state)
			}
			if state == "failed" && got.Error.String != mutate.ReasonStalled {
				t.Fatalf("fail reason %q", got.Error.String)
			}
			if n := count(f.terminal(run.Terminal.String).Delivered, brief.Nudge); n != nudges {
				t.Fatalf("reminders %d, want %d: %q", n, nudges, f.terminal(run.Terminal.String).Delivered)
			}
		})
	}
}

func (f *runnerFixture) waitNudges(address string, n int) {
	f.t.Helper()
	eventually(f.t, func() bool { return count(f.terminal(address).Delivered, brief.Nudge) >= n },
		func() string { return fmt.Sprintf("reminders %q, want %d", f.terminal(address).Delivered, n) })
}

func TestRunScreenIsRelayedOnChangeAndOnlyWhileWorking(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.idleAfter = time.Minute
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	_, run, _ := f.agentRun()
	address := run.Terminal.String
	screen := func(want string) {
		t.Helper()
		var got string
		eventually(t, func() bool { got = f.store.Screen(run.ID); return got == want }, func() string { return fmt.Sprintf("screen %q, want %q", got, want) })
	}

	f.tool.SetScreen(address, "building  \n")
	f.tool.Emit(address, adapter.Event{Kind: adapter.Working})
	screen("building")
	f.tool.SetScreen(address, "building\ntests pass")
	screen("building\ntests pass")
	// Idle sends one last look; after it the screen is no longer read.
	f.tool.SetScreen(address, "done")
	f.tool.Emit(address, adapter.Event{Kind: adapter.Idle})
	screen("done")
	f.tool.SetScreen(address, "typed by someone")
	time.Sleep(10 * screenEvery)
	if got := f.store.Screen(run.ID); got != "done" {
		t.Fatalf("screen read while idle: %q", got)
	}
	// A run that ended keeps no screen.
	f.tool.Exit(address)
	screen("")
}
