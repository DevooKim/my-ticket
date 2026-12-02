package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"my-ticket/server/internal/github"
)

// Pull request steps (SPEC §8.8). They run after mt done, while the run waits
// in review: the branch goes to GitHub and the run records its pull request.

// repoRemote picks the remote that points at repo; origin when none does.
func repoRemote(ctx context.Context, dir, repo string) string {
	list, err := git(ctx, dir, "remote")
	if err == nil {
		for name := range strings.FieldsSeq(list) {
			if url, err := git(ctx, dir, "remote", "get-url", name); err == nil && strings.EqualFold(github.ParseRemote(url), repo) {
				return name
			}
		}
	}
	return "origin"
}

// originRepo reads `owner/name` from the origin of the repository at path, or
// returns "" when there is no GitHub origin.
func originRepo(ctx context.Context, path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	url, err := git(ctx, path, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return github.ParseRemote(url)
}

// pullRequest pushes the run branch and makes sure one open pull request has
// it as its head: a rework finds the one its first attempt opened and only
// adds commits. A scope `deploy` bot pushed and opened it itself, so the
// runner only looks it up. The returned note is for the run history.
func (r *Runner) pullRequest(ctx context.Context, job Job, worktree, summary string) (*github.PR, string, error) {
	b := job.Brief
	if !b.PullRequest || b.GithubRepo == "" {
		return nil, "", errors.New("GitHub 저장소 설정 없음")
	}
	if job.Branch == "" || job.BaseBranch == "" {
		return nil, "", errors.New("브랜치 정보 없음")
	}
	if err := r.GitHub.Check(ctx); err != nil {
		return nil, "", err
	}
	if b.Scope == "deploy" {
		pr, err := r.GitHub.Find(ctx, b.GithubRepo, job.Branch)
		if err != nil {
			return nil, "", err
		}
		if pr == nil {
			return nil, "", errors.New("PR을 찾지 못함: " + job.Branch + " (push하고 gh pr create를 실행한 뒤 mt done)")
		}
		return pr, fmt.Sprintf("PR #%d 찾음: %s", pr.Number, pr.URL), nil
	}
	remote := repoRemote(ctx, worktree, b.GithubRepo)
	// No force: a rework only adds commits to the branch.
	if _, err := git(ctx, worktree, "push", remote, "refs/heads/"+job.Branch+":refs/heads/"+job.Branch); err != nil {
		return nil, "", fmt.Errorf("push 실패: %w", err)
	}
	pr, err := r.GitHub.Find(ctx, b.GithubRepo, job.Branch)
	if err != nil {
		return nil, "", err
	}
	if pr != nil {
		return pr, fmt.Sprintf("PR #%d에 커밋 추가: %s", pr.Number, pr.URL), nil
	}
	hide := r.hidden(job, worktree)
	pr, err = r.GitHub.Create(ctx, b.GithubRepo, job.Branch, job.BaseBranch,
		github.Redact(github.Title(job.Issue, job.Title), hide), github.Redact(strings.TrimSpace(summary), hide))
	if err != nil {
		return nil, "", err
	}
	return pr, fmt.Sprintf("PR #%d 열림: %s", pr.Number, pr.URL), nil
}

// hidden lists what must not appear in a pull request: the server address and
// the paths on this machine.
func (r *Runner) hidden(job Job, worktree string) []string {
	paths := []string{job.Repo, worktree, r.State.Dir}
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, home)
	}
	return github.Hidden(r.URL, paths...)
}

// openPR runs the pull request step in the background, so a slow GitHub does
// not stall the socket. A failure ends the run with the reason, which says
// how to fix it; the terminal is closed like for any other failure.
func (s *session) openPR(job Job, summary string) {
	r := s.r
	r.mu.Lock()
	if r.publishing == nil {
		r.publishing = map[string]bool{}
	}
	busy := r.publishing[job.Run]
	r.publishing[job.Run] = true
	r.mu.Unlock()
	if busy {
		return
	}
	go func() {
		defer func() {
			r.mu.Lock()
			delete(r.publishing, job.Run)
			r.mu.Unlock()
		}()
		ctx := s.base
		pr, note, err := r.pullRequest(ctx, job, r.State.Worktree(job.Issue), summary)
		if err != nil {
			r.Log.Warn("open pull request", "run", job.Run, "error", err)
			r.report(Message{T: TypeState, Run: job.Run, State: "failed", Error: err.Error()})
			s.drop(ctx, job.Run)
			return
		}
		r.report(Message{T: TypePR, Run: job.Run, Body: note, PR: &PullRequest{Number: int64(pr.Number), URL: pr.URL, State: pr.State}})
	}()
}

// drop closes the terminal of a run that failed on the runner's side and
// forgets it; the worktree stays for a retry.
func (s *session) drop(ctx context.Context, run string) {
	s.unwatch(run)
	file, err := s.r.State.Load(run)
	if err != nil {
		return
	}
	if file.Terminal != "" {
		if err := s.r.Adapter.Cancel(ctx, file.Terminal); err != nil {
			s.r.Log.Warn("cancel terminal", "run", run, "error", err)
		}
	}
	if err := s.r.State.Remove(run); err != nil {
		s.r.Log.Warn("remove run file", "run", run, "error", err)
	}
}

// remote answers which GitHub repository a path's origin points at.
func (s *session) remote(msg Message) {
	s.report(Message{T: TypeRemote, ID: msg.ID, Body: originRepo(s.ctx, msg.Body)})
}
