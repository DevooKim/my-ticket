package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/github"
)

// Pull request steps (SPEC §8.8). They run after mt done, while the run waits
// in review: the branch goes to GitHub and the run records its pull request.

// repoRemote picks the remote that points at repo; origin when none does.
func repoRemote(ctx context.Context, dir, repo string) string {
	if repo != "" {
		list, err := git(ctx, dir, "remote")
		if err == nil {
			for name := range strings.FieldsSeq(list) {
				if url, err := git(ctx, dir, "remote", "get-url", name); err == nil && strings.EqualFold(github.ParseRemote(url), repo) {
					return name
				}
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
		pr, err := r.GitHub.Find(ctx, b.GithubRepo, job.Branch, job.BaseBranch)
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
	pr, err := r.GitHub.Find(ctx, b.GithubRepo, job.Branch, job.BaseBranch)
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

// methodNames are the merge methods as the settings screen calls them.
var methodNames = map[string]string{"merge": "머지 커밋", "squash": "스쿼시"}

// finishPullRequest merges the pull request of a run on GitHub and cleans up
// (SPEC §8.8). It is safe to run again after a lost report: a pull request
// that is already merged only needs the cleanup, so a missing worktree or
// branch says nothing about whether it was merged. A run that goes on without
// approval tests the branch first, and a deploy command deploys what the
// merge brought in. A pull request merged on GitHub by a person is not
// deployed; one this runner merged is, even when the runner stopped in
// between.
func (r *Runner) finishPullRequest(ctx context.Context, job Job, worktree string, output func(string)) error {
	b := job.Brief
	if job.PR == nil || job.PR.Number <= 0 || b.GithubRepo == "" {
		return errors.New("PR 정보 없음")
	}
	repo, number := b.GithubRepo, int(job.PR.Number)
	if !github.ValidURL(job.PR.URL, repo, number) {
		// The project's repository changed after the pull request was opened;
		// the same number there is someone else's pull request.
		return fmt.Errorf("PR이 프로젝트의 GitHub 저장소 %s에 없음: %s", repo, job.PR.URL)
	}
	if err := r.GitHub.Check(ctx); err != nil {
		return err
	}
	status, err := r.GitHub.View(ctx, repo, number)
	if err != nil {
		return err
	}
	file := r.runFile(job)
	owed := file.Deploy
	// Checked before the test command, whose output may land in the worktree.
	held, err := dirty(ctx, worktree)
	if err != nil {
		return err
	}
	switch status.State {
	case "closed":
		return fmt.Errorf("PR #%d이 머지되지 않고 닫힘", number)
	case "open":
		if held {
			// As for a local merge (SPEC §8.6): the work would not be in it.
			return errors.New("워크트리에 커밋하지 않은 변경 있음")
		}
		// Without approval the runner tests before it merges. A scope
		// `deploy` bot tested before it opened the pull request (SPEC §8.8).
		if b.SkipApproval && b.Scope != "deploy" {
			if err := step(ctx, worktree, "테스트", b.TestCmd, output); err != nil {
				if ctx.Err() != nil {
					return errFinishCanceled
				}
				return err
			}
		}
		if ctx.Err() != nil {
			return errFinishCanceled
		}
		// Only the commit pushed from here, and tested here, may be merged.
		// Without the branch (cleaned up by hand) GitHub's head is taken as is.
		noCancel := context.WithoutCancel(ctx)
		head, _ := git(noCancel, job.Repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+job.Branch)
		if brief.Deploys(b) {
			// A crash between the merge and the deploy must not lose the deploy.
			file.Deploy = true
			if err := r.State.Save(file); err != nil {
				return fmt.Errorf("상태 파일 쓰기 실패: %w", err)
			}
			owed = true
		}
		if err := r.GitHub.Merge(noCancel, repo, number, job.MergeMethod, head); err != nil {
			return err
		}
		output(fmt.Sprintf("PR #%d 머지: %s", number, methodNames[job.MergeMethod]))
	}
	var failed error
	if owed && brief.Deploys(b) {
		if ctx.Err() != nil {
			output(finishCanceledAfterMerge)
		} else {
			failed = r.deployMerged(ctx, job, worktree, repo, output)
			if failed != nil && ctx.Err() != nil {
				output(finishCanceledAfterMerge)
				failed = nil
			}
		}
	}
	if held {
		keep(worktree, output)
		return failed
	}
	return joinCleanup(failed, cleanup(context.WithoutCancel(ctx), job.Repo, worktree, job.Branch))
}

// deployMerged brings the base branch up to what GitHub merged and runs the
// deploy command where it is checked out.
func (r *Runner) deployMerged(ctx context.Context, job Job, worktree, repo string, output func(string)) error {
	remote := repoRemote(ctx, worktree, repo)
	if _, err := git(ctx, job.Repo, "fetch", remote, job.BaseBranch); err != nil {
		return fmt.Errorf("배포 준비 실패: 기준 브랜치를 받지 못함: %w", err)
	}
	// FETCH_HEAD is shared by the whole repository; pin what was fetched.
	fetched, err := git(ctx, job.Repo, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return fmt.Errorf("배포 준비 실패: 받은 커밋을 읽지 못함: %w", err)
	}
	target, temporary, err := baseCheckout(ctx, job.Repo, worktree, job.BaseBranch)
	if err != nil {
		return err
	}
	if temporary {
		defer func() { _, _ = git(context.WithoutCancel(ctx), job.Repo, "worktree", "remove", "--force", target) }()
	}
	if changes, err := git(ctx, target, "status", "--porcelain", "--untracked-files=no"); err != nil {
		return fmt.Errorf("기준 브랜치 확인 실패: %w", err)
	} else if changes != "" {
		return errors.New("기준 브랜치 " + job.BaseBranch + "에 커밋하지 않은 변경 있음: " + target)
	}
	if _, err := git(ctx, target, "merge", "--ff-only", fetched); err != nil {
		return fmt.Errorf("배포 준비 실패: 기준 브랜치를 갱신하지 못함: %w", err)
	}
	return step(ctx, target, "배포", job.Brief.DeployCmd, output)
}

// hidden lists what must not appear in a pull request: the server address,
// the paths on this machine and the tokens the runner and the run hold.
func (r *Runner) hidden(job Job, worktree string) []string {
	values := []string{job.Repo, worktree, r.State.Dir, r.Token}
	if home, err := os.UserHomeDir(); err == nil {
		values = append(values, home)
	}
	if file, err := r.State.Load(job.Run); err == nil {
		values = append(values, file.Token)
	}
	return github.Hidden(r.URL, values...)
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
	s.r.end(ctx, run)
}

// remote answers which GitHub repository a path's origin points at.
func (s *session) remote(msg Message) {
	s.report(Message{T: TypeRemote, ID: msg.ID, Body: originRepo(s.ctx, msg.Body)})
}

// watchPullRequests takes the list of pull requests to check and checks them now.
func (s *session) watchPullRequests(list []WatchedPR) {
	s.mu.Lock()
	s.pulls = list
	s.mu.Unlock()
	select {
	case s.pullKick <- struct{}{}:
	default:
	}
}

// pollPullRequests checks the open pull requests on GitHub every PollEvery
// (SPEC §8.8): the server cannot receive webhooks. A new list, which also
// arrives after a reconnect, is checked at once, so a pull request merged
// while the runner was away shows up as soon as it is back. With no open
// pull request nothing is called, and GitHub's rate limit stretches the wait.
func (s *session) pollPullRequests() {
	r := s.r
	delay := r.PollEvery
	timer := time.NewTimer(delay)
	defer timer.Stop()
	// Checks GitHub has not registered yet look like no checks at all, so a
	// pull request that shows none counts as having none only after it has
	// kept showing none for a whole poll interval.
	empty := map[string]time.Time{}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.pullKick:
		case <-timer.C:
		}
		s.mu.Lock()
		list := s.pulls
		s.mu.Unlock()
		if len(list) == 0 {
			delay = r.PollEvery
			timer.Reset(delay)
			continue
		}
		if s.checkPullRequests(list, empty) {
			delay = min(delay*2, r.MaxPollEvery)
			r.Log.Warn("GitHub rate limit; checking pull requests less often", "every", delay)
		} else {
			delay = r.PollEvery
		}
		timer.Reset(delay)
	}
}

// checkPullRequests reads each pull request and reports it. It stops early
// and returns true when GitHub limits the calls.
func (s *session) checkPullRequests(list []WatchedPR, empty map[string]time.Time) (limited bool) {
	for _, w := range list {
		if s.ctx.Err() != nil {
			return false
		}
		if !github.ValidRepo(w.Repo) || w.Number <= 0 {
			continue
		}
		status, err := s.r.GitHub.View(s.ctx, w.Repo, int(w.Number))
		if err != nil {
			s.r.Log.Warn("check pull request", "run", w.Run, "error", err)
			if github.RateLimited(err) {
				return true
			}
			continue
		}
		checks := status.Checks
		if checks == github.ChecksNone {
			since, seen := empty[w.Run]
			if !seen {
				empty[w.Run] = time.Now()
			}
			if !seen || time.Since(since) < s.r.PollEvery {
				checks = ""
			}
		} else {
			delete(empty, w.Run)
		}
		s.report(Message{T: TypePRStatus, Run: w.Run, PR: &PullRequest{Number: w.Number, State: status.State, Checks: checks}})
	}
	return false
}
