package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/runner"
)

// agentCommands run inside a run's worktree (SPEC §8.7). Their text is for
// the agent, so it follows the Korean of the first message.
var agentCommands = map[string]bool{"context": true, "log": true, "ask": true, "done": true, "fail": true}

func (c *cli) agent(ctx context.Context, p []string, opts map[string]string, jsonOut bool) error {
	allowed := map[string]bool{}
	if p[0] == "done" {
		allowed["summary"] = true
	}
	for k := range opts {
		if !allowed[k] {
			return fmt.Errorf("unknown option --%s", k)
		}
	}
	usage := map[string]string{
		"context": "mt context", "log": `mt log thought|action "글"`,
		"ask": `mt ask "질문"`, "done": `mt done --summary "요약"`, "fail": `mt fail "이유"`,
	}[p[0]]
	want := map[string]int{"context": 1, "log": 3, "ask": 2, "done": 1, "fail": 2}[p[0]]
	if len(p) != want || p[0] == "log" && p[1] != "thought" && p[1] != "action" || p[0] == "done" && strings.TrimSpace(opts["summary"]) == "" {
		return errors.New("사용법: " + usage)
	}
	file, err := c.findRun()
	if err != nil {
		return err
	}
	cfg := config{URL: file.URL, Token: file.Token}
	var data json.RawMessage
	switch p[0] {
	case "context":
		data, err = c.agentCall(ctx, cfg, "GET", "/api/agent/context", nil)
		if err != nil {
			return err
		}
		if jsonOut {
			return printJSON(c.out, data)
		}
		var b brief.Brief
		if err := json.Unmarshal(data, &b); err != nil {
			return fmt.Errorf("decode context: %w", err)
		}
		_, err = fmt.Fprintln(c.out, brief.Context(b))
		return err
	case "log":
		_, err = c.agentCall(ctx, cfg, "POST", "/api/agent/log", map[string]string{"type": p[1], "body": p[2]})
		return c.agentDone(err, jsonOut, "logged", "기록함")
	case "ask":
		_, err = c.agentCall(ctx, cfg, "POST", "/api/agent/ask", map[string]string{"body": p[1]})
		return c.agentDone(err, jsonOut, "asked", "질문을 남김. 턴을 끝내고 기다린다. 답은 이 터미널에 들어온다.")
	case "fail":
		_, err = c.agentCall(ctx, cfg, "POST", "/api/agent/fail", map[string]string{"body": p[1]})
		return c.agentDone(err, jsonOut, "failed", "실패로 끝냄. 터미널이 닫힌다.")
	}
	if err := uncommitted(ctx, file.Worktree); err != nil {
		return err
	}
	data, err = c.agentCall(ctx, cfg, "POST", "/api/agent/done", map[string]string{"summary": opts["summary"]})
	if err != nil {
		return err
	}
	if jsonOut {
		return printJSON(c.out, data)
	}
	_, err = fmt.Fprintln(c.out, "완료로 알림. 여기서 멈춘다.")
	return err
}

func (c *cli) agentDone(err error, jsonOut bool, status, text string) error {
	if err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(c.out).Encode(map[string]string{"status": status})
	}
	_, err = fmt.Fprintln(c.out, text)
	return err
}

// agentCall uses the run token. It stops working once the run has ended.
func (c *cli) agentCall(ctx context.Context, cfg config, method, path string, body any) (json.RawMessage, error) {
	data, resp, err := c.call(ctx, cfg, method, path, body, nil)
	if resp != nil && resp.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("실행이 이미 끝났다. 이 실행의 토큰은 더 쓸 수 없다")
	}
	if err != nil {
		return nil, fmt.Errorf("서버가 거절함: %w", err)
	}
	return data, nil
}

func printJSON(out interface{ Write([]byte) (int, error) }, data []byte) error {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// findRun finds the run whose worktree holds the current folder. Worktrees
// live at <state>/worktrees/<key>, so the state folder is read from the path
// itself; an agent's terminal may not share the runner's environment. The
// state folders of every runner workspace are looked in too.
func (c *cli) findRun() (runner.RunFile, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return runner.RunFile{}, fmt.Errorf("현재 폴더를 알 수 없음: %w", err)
	}
	dirs := []string{c.stateDir}
	if workspaces, err := filepath.Glob(filepath.Join(c.stateDir, "runners", "*")); err == nil {
		dirs = append(dirs, workspaces...)
	}
	if dir, ok := runState(cwd); ok {
		dirs = append([]string{dir}, dirs...)
	}
	for _, dir := range dirs {
		if file, err := (runner.State{Dir: dir}).FindByDir(cwd); err == nil {
			return file, nil
		}
	}
	return runner.RunFile{}, errors.New("봇 실행의 워크트리 밖이다. mt context, log, ask, done, fail은 실행의 워크트리 안에서 부른다")
}

// runState returns the runner state folder whose worktrees hold dir: a
// <state>/worktrees/<key> folder next to <state>/runs.
func runState(dir string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	for dir := resolved; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(filepath.Dir(dir)) != "worktrees" {
			continue
		}
		state := filepath.Dir(filepath.Dir(dir))
		if info, err := os.Stat(filepath.Join(state, "runs")); err == nil && info.IsDir() {
			return state, true
		}
	}
	return "", false
}

// inRunWorktree reports whether the current folder is inside a run worktree.
func inRunWorktree() bool {
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	_, ok := runState(cwd)
	return ok
}

// errRunGone refuses a board command in a run worktree without a run: the
// person's login must not stand in for a bot whose run has ended.
var errRunGone = errors.New("실행이 이미 끝났거나 실행 정보를 읽지 못했다. 실행의 워크트리 안에서는 mt login 설정을 쓰지 않는다")

// uncommitted refuses mt done while the worktree has changes git would lose
// track of, including new files.
func uncommitted(ctx context.Context, worktree string) error {
	out, err := exec.CommandContext(ctx, "git", "-C", worktree, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		return fmt.Errorf("git status 실패: %w", err)
	}
	var files []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if len(line) > 3 {
			files = append(files, strings.TrimSpace(line[3:]))
		}
	}
	if len(files) == 0 {
		return nil
	}
	shown := files
	if len(shown) > 10 {
		shown = append(shown[:10:10], fmt.Sprintf("외 %d개", len(files)-10))
	}
	return fmt.Errorf("거절함: 커밋하지 않은 변경이 있다 (%s). 변경을 커밋하거나 되돌린 뒤 mt done --summary를 다시 부른다", strings.Join(shown, ", "))
}
