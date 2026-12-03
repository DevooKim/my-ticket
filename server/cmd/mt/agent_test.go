package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/runner"
	"my-ticket/server/internal/skill"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func TestAgentCommands(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	revoked := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if revoked || r.Header.Get("Authorization") != "Bearer run-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		requests = append(requests, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/context":
			_ = json.NewEncoder(w).Encode(brief.Brief{
				Issue:    brief.Issue{Key: "TEST-1", Title: "정렬 추가", Status: "in_progress"},
				Parent:   &brief.Issue{Key: "TEST-0", Title: "목록 개선", Status: "in_progress"},
				Siblings: []brief.Issue{{Key: "TEST-2", Title: "캐시 추가", Status: "todo"}},
				Role:     "worker", Finish: "review",
			})
		case "/api/agent/done":
			_, _ = io.WriteString(w, `{"state":"reviewing"}`)
		case "/api/v1/issues":
			_, _ = io.WriteString(w, `{"key":"TEST-2","title":"정렬 화면","status":"todo"}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()

	// The runner's state folder is not the default one; mt finds it from the path.
	stateDir := t.TempDir()
	state := runner.State{Dir: stateDir}
	worktree := state.Worktree("TEST-1")
	if err := os.MkdirAll(filepath.Join(worktree, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, worktree, "init", "-q", "-b", "main")
	git(t, worktree, "commit", "-q", "--allow-empty", "-m", "init")
	run := "0193a000-0000-7000-8000-000000000001"
	if err := state.Save(runner.RunFile{Run: run, Issue: "TEST-1", URL: server.URL, Token: "run-token", Worktree: worktree}); err != nil {
		t.Fatal(err)
	}
	c, out := runnerCLI(t, server)
	ctx := context.Background()

	// Outside a worktree the agent is told so, before anything is sent.
	t.Chdir(t.TempDir())
	if err := c.run(ctx, []string{"log", "action", "x"}); err == nil || !strings.Contains(err.Error(), "워크트리 밖") {
		t.Fatalf("outside a worktree: %v", err)
	}
	out.Reset()
	if err := c.run(ctx, []string{"skill"}); err != nil || out.String() != skill.Manual {
		t.Fatalf("skill outside a run: %v %q", err, out.String())
	}

	t.Chdir(filepath.Join(worktree, "src"))
	out.Reset()
	if err := c.run(ctx, []string{"skill"}); err != nil || out.String() != brief.Skill {
		t.Fatalf("skill in a run: %v %q", err, out.String())
	}
	// A run worktree gets the bot's manual even when its run file is gone.
	if err := os.Remove(filepath.Join(stateDir, "runs", run+".json")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := c.run(ctx, []string{"skill"}); err != nil || out.String() != brief.Skill {
		t.Fatalf("skill in an ended run: %v %q", err, out.String())
	}
	if err := state.Save(runner.RunFile{Run: run, Issue: "TEST-1", URL: server.URL, Token: "run-token", Worktree: worktree}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args    []string
		request string
		output  string
	}{
		{[]string{"log", "thought", "목록 API부터 본다"}, `POST /api/agent/log {"body":"목록 API부터 본다","type":"thought"}`, "기록함"},
		{[]string{"log", "action", "정렬 함수 추가"}, `POST /api/agent/log {"body":"정렬 함수 추가","type":"action"}`, "기록함"},
		{[]string{"ask", "정렬 기준?"}, `POST /api/agent/ask {"body":"정렬 기준?"}`, "턴을 끝내고 기다린다"},
		{[]string{"context"}, `GET /api/agent/context `, "## 형제 이슈\n- TEST-2 캐시 추가 [할 일]"},
	} {
		out.Reset()
		mu.Lock()
		requests = nil
		mu.Unlock()
		if err := c.run(ctx, tt.args); err != nil {
			t.Fatalf("%v: %v", tt.args, err)
		}
		mu.Lock()
		got := strings.Join(requests, "\n")
		mu.Unlock()
		if got != tt.request || !strings.Contains(out.String(), tt.output) {
			t.Fatalf("%v: request %q output %q", tt.args, got, out.String())
		}
	}
	// Board commands in a run act as the run's bot, without mt login: a
	// sub-issue it makes is reviewed by it, and it approves, reworks and answers.
	for _, tt := range []struct {
		args    []string
		request string
		output  string
	}{
		{[]string{"issue", "create", "--project", "TEST", "--parent", "TEST-1", "--title", "정렬 화면", "--assign", "worker", "--model", "sonnet", "--blocked-by", "TEST-3"},
			`POST /api/v1/issues {"assign_model":"sonnet","assignee_id":"worker","blocked_by":["TEST-3"],"parent_id":"TEST-1","project_id":"TEST","title":"정렬 화면"}`, "TEST-2"},
		{[]string{"approve", "TEST-2"}, "GET /api/sync/bootstrap \nPOST /api/v1/issues/TEST-2/approve ", "TEST-2 승인함"},
		{[]string{"rework", "TEST-2", "빈 목록도 처리"}, `POST /api/v1/issues/TEST-2/rework {"body":"빈 목록도 처리"}`, "TEST-2 수정 요청함"},
		{[]string{"answer", "TEST-2", "생성일 기준"}, `POST /api/v1/issues/TEST-2/answer {"body":"생성일 기준"}`, "TEST-2 답함"},
	} {
		out.Reset()
		mu.Lock()
		requests = nil
		mu.Unlock()
		if err := c.run(ctx, tt.args); err != nil {
			t.Fatalf("%v: %v", tt.args, err)
		}
		mu.Lock()
		got := strings.Join(requests, "\n")
		mu.Unlock()
		if got != tt.request || !strings.Contains(out.String(), tt.output) {
			t.Fatalf("%v: request %q output %q", tt.args, got, out.String())
		}
	}
	// The inbox is the person's, so a bot's run refuses it before asking the server.
	mu.Lock()
	requests = nil
	mu.Unlock()
	if err := c.run(ctx, []string{"inbox"}); err == nil || !strings.Contains(err.Error(), "확인함은 사람의 것") || len(requests) != 0 {
		t.Fatalf("inbox in a run: %v %q", err, requests)
	}
	for _, args := range [][]string{{"approve"}, {"rework", "TEST-2"}, {"rework", "TEST-2", " "}, {"answer", "TEST-2", "a", "b"}} {
		if err := c.run(ctx, args); err == nil || !strings.Contains(err.Error(), "사용법") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"log", "result", "x"}, {"done"}, {"ask"}, {"done", "--summary", "s", "--force", "x"}} {
		if err := c.run(ctx, args); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}

	// mt done refuses uncommitted work and says what to do; nothing reaches the server.
	if err := os.WriteFile(filepath.Join(worktree, "src", "sort.go"), []byte("package src\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	requests = nil
	mu.Unlock()
	err := c.run(ctx, []string{"done", "--summary", "정렬 추가"})
	if err == nil || !strings.Contains(err.Error(), "커밋하지 않은 변경") || !strings.Contains(err.Error(), "src/sort.go") || !strings.Contains(err.Error(), "커밋") {
		t.Fatalf("uncommitted done: %v", err)
	}
	if len(requests) != 0 {
		t.Fatalf("refused done reached the server: %q", requests)
	}
	git(t, worktree, "add", ".")
	git(t, worktree, "commit", "-q", "-m", "add sort")
	out.Reset()
	if err := c.run(ctx, []string{"done", "--summary", "정렬 추가"}); err != nil || !strings.Contains(out.String(), "완료로 알림") {
		t.Fatalf("done: %v %q", err, out.String())
	}
	if requests[0] != `POST /api/agent/done {"summary":"정렬 추가"}` {
		t.Fatalf("done request %q", requests)
	}

	// After the run ends its token is gone.
	mu.Lock()
	revoked = true
	mu.Unlock()
	if err := c.run(ctx, []string{"log", "action", "x"}); err == nil || !strings.Contains(err.Error(), "실행이 이미 끝났다") {
		t.Fatalf("ended run: %v", err)
	}
}

// In a run worktree whose run file is gone (the run ended, or the file is
// unreadable) mt must not fall back to the person's login.
func TestRunWorktreeNeverUsesThePersonsLogin(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Header.Get("Authorization")+" "+r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	c, _ := runnerCLI(t, server)
	if err := c.save(config{URL: server.URL, Token: "human-token"}); err != nil {
		t.Fatal(err)
	}
	state := runner.State{Dir: t.TempDir()}
	worktree := state.Worktree("TEST-1")
	if err := os.MkdirAll(filepath.Join(state.Dir, "runs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(worktree, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t.Chdir(filepath.Join(worktree, "src"))
	for _, args := range [][]string{{"approve", "TEST-2"}, {"issue", "list"}} {
		if err := c.run(ctx, args); err == nil || !strings.Contains(err.Error(), "mt login 설정을 쓰지 않는다") {
			t.Errorf("%v: %v", args, err)
		}
	}
	// A folder that merely sits in some worktrees folder is not a run worktree.
	other := filepath.Join(t.TempDir(), "worktrees", "app")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(other)
	if err := c.run(ctx, []string{"approve", "TEST-2"}); err != nil {
		t.Fatalf("outside a run worktree: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	// It reads what the approval sets off first, as the same person.
	if len(requests) != 2 || requests[0] != "Bearer human-token /api/sync/bootstrap" || requests[1] != "Bearer human-token /api/v1/issues/TEST-2/approve" {
		t.Fatalf("requests %q", requests)
	}
}
