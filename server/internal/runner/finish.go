package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"my-ticket/server/internal/brief"
)

// errFinishCanceled marks a finish step stopped before merging because the
// run was canceled (SPEC §8.6).
var errFinishCanceled = errors.New("실행 취소됨")

const finishCanceledAfterMerge = "실행이 취소되었으나 이미 머지되어 완료로 처리함 (남은 배포 단계를 건너뜀)"

// FinishFunc runs the finish steps (test, merge, push, deploy) of a run.
// output adds a line to the run history.
type FinishFunc func(ctx context.Context, job Job, worktree string, output func(string)) error

// CommandTimeout bounds a project's test or deploy command.
const CommandTimeout = 30 * time.Minute

// Output kept from a command: the run history gets a long tail, a failure
// reason (shown in the inbox) a short one. Both stay far below the socket's
// 1 MiB frame limit.
const (
	historyLines, historyBytes = 100, 8000
	reasonLines, reasonBytes   = 20, 1500
)

// Finish runs what the runner owns after mt done or an approval (SPEC §8.6).
// A scope `commit` bot leaves everything to the runner: the test command in
// the worktree when the run goes on without approval, the merge (a merge
// commit or one squashed commit), the push when the owner asks for it, and
// the deploy command where the base branch was merged when the owner set
// one. A scope `deploy` bot did all that itself, so the runner only checks
// that its branch reached the base branch and cleans up.
func Finish(ctx context.Context, job Job, worktree string, output func(string)) error {
	b := job.Brief
	if b.IntoParent {
		// A sub-issue goes back into its parent's branch, checked out in the
		// parent's worktree; the parent's own finish tests, pushes and deploys.
		if finished(ctx, job.Repo, worktree, job.Branch) {
			return nil
		}
		return Merge(ctx, job.Repo, worktree, job.Branch, job.BaseBranch)
	}
	if b.PullRequest {
		// A pull request is opened by openPR and merged on GitHub. Merging
		// here would skip the review it exists for.
		return errors.New("PR은 GitHub에서 머지함")
	}
	if b.Scope == "deploy" {
		return Verify(ctx, job.Repo, worktree, job.Branch, job.BaseBranch, output)
	}
	if finished(ctx, job.Repo, worktree, job.Branch) {
		// A finish sent again after a reconnect: the last one got as far as
		// the cleanup, which comes after every other step.
		return nil
	}
	// An approved run is not tested here: the person saw the work (SPEC §8.6).
	if b.SkipApproval {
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
	squash := ""
	if b.Squash {
		squash = squashMessage(job)
	}
	return mergeThen(ctx, job.Repo, worktree, job.Branch, job.BaseBranch, squash, func(dir string) error {
		if ctx.Err() != nil {
			if b.Push || brief.Deploys(b) {
				output(finishCanceledAfterMerge)
			}
			return nil
		}
		if b.Push {
			if err := push(ctx, dir, job.BaseBranch, output); err != nil {
				if ctx.Err() != nil {
					output(finishCanceledAfterMerge)
					return nil
				}
				return err
			}
		}
		if ctx.Err() != nil {
			if brief.Deploys(b) {
				output(finishCanceledAfterMerge)
			}
			return nil
		}
		if brief.Deploys(b) {
			if err := step(ctx, dir, "배포", b.DeployCmd, output); err != nil {
				if ctx.Err() != nil {
					output(finishCanceledAfterMerge)
					return nil
				}
				return err
			}
		}
		return nil
	})
}

// squashMessage names a squashed commit like GitHub names a squashed pull
// request: the issue key and title.
func squashMessage(job Job) string {
	return strings.Join(strings.Fields(job.Issue+" "+job.Title), " ")
}

// finished reports whether a run's worktree and branch are both gone.
func finished(ctx context.Context, repo, worktree, branch string) bool {
	if _, err := os.Stat(worktree); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	_, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return err != nil
}

// step runs a project command with sh in dir. An empty command is skipped:
// project settings warn about it, and the history says so.
func step(ctx context.Context, dir, name, command string, output func(string)) error {
	command = strings.TrimSpace(command)
	if command == "" {
		output(name + " 명령 없음")
		return nil
	}
	out, err := shell(ctx, dir, command)
	if err == nil {
		output(join(name+" 통과: "+command, tail(out, historyLines, historyBytes)))
		return nil
	}
	head := name + " 실패: " + command
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() >= 0 {
		head += fmt.Sprintf(" (종료 코드 %d)", exit.ExitCode())
	} else {
		head += " (" + err.Error() + ")"
	}
	output(join(head, tail(out, historyLines, historyBytes)))
	return errors.New(join(head, tail(out, reasonLines, reasonBytes)))
}

// shell runs command in its own process group, so a timeout or a stopped
// runner ends the processes it started as well.
func shell(ctx context.Context, dir, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = append(environ(ctx), "GIT_TERMINAL_PROMPT=0")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if ctx.Err() != nil && err != nil {
		err = fmt.Errorf("%w: %w", context.Cause(ctx), err)
	}
	return out.String(), err
}

// push sends the base branch to its upstream remote, or origin.
func push(ctx context.Context, dir, base string, output func(string)) error {
	remote, err := git(ctx, dir, "config", "--get", "branch."+base+".remote")
	if err != nil || remote == "" || remote == "." {
		remote = "origin"
	}
	if _, err := git(ctx, dir, "push", remote, base); err != nil {
		return fmt.Errorf("push 실패: %w", err)
	}
	output("push: " + remote + " " + base)
	return nil
}

// Verify checks that a scope `deploy` bot merged its branch into the base
// branch, with a merge commit or squashed, then removes the run worktree and branch (SPEC §8.6). A branch that
// did not get there stays, with its worktree, for a retry.
func Verify(ctx context.Context, repo, worktree, branch, base string, output func(string)) error {
	if branch == "" || base == "" {
		return errors.New("브랜치 정보 없음")
	}
	if finished(ctx, repo, worktree, branch) {
		return nil
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return errors.New("브랜치 없음: " + branch)
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+base); err != nil {
		return errors.New("기준 브랜치 없음: " + base)
	}
	if !merged(ctx, repo, branch, base) {
		return errors.New(branch + "이 " + base + "에 머지되지 않음")
	}
	if found, err := dirty(ctx, worktree); err != nil {
		return err
	} else if found {
		keep(worktree, output)
		return nil
	}
	return cleanup(ctx, repo, worktree, branch)
}

// dirty reports whether a run worktree holds work that is not committed.
// A missing worktree holds none.
func dirty(ctx context.Context, worktree string) (bool, error) {
	if _, err := os.Stat(worktree); err != nil {
		return false, nil
	}
	changes, err := git(ctx, worktree, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return false, fmt.Errorf("워크트리 확인 실패: %w", err)
	}
	return changes != "", nil
}

// keep says why a merged run's worktree and branch stay: the merge did not
// take its uncommitted work, and removing the worktree would lose it.
func keep(worktree string, output func(string)) {
	output("워크트리에 커밋하지 않은 변경이 있어 워크트리와 브랜치를 남김: " + worktree)
}

// leftover is a cleanup that failed after the branch was merged. The run
// still succeeded: the server records it and asks for the cleanup again
// (SPEC §8.6).
type leftover struct{ err error }

func (l *leftover) Error() string { return l.err.Error() }
func (l *leftover) Unwrap() error { return l.err }

// onlyLeftover reports whether err is nothing but a failed cleanup, which
// does not fail the run. Joined with a push or deploy failure it does.
func onlyLeftover(err error) (*leftover, bool) {
	l, ok := errors.AsType[*leftover](err)
	return l, ok && error(l) == err
}

// cleanup removes a merged run's worktree and branch. Callers check first
// that the worktree holds no uncommitted work of the agent's; what is left
// by then came from the finish steps (test output) and may go.
func cleanup(ctx context.Context, repo, worktree, branch string) error {
	if _, err := os.Stat(worktree); err == nil {
		if _, err := git(ctx, repo, "worktree", "remove", "--force", worktree); err != nil {
			return &leftover{fmt.Errorf("워크트리 정리 실패: %w", err)}
		}
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		if _, err := git(ctx, repo, "branch", "-D", branch); err != nil {
			return &leftover{fmt.Errorf("브랜치 정리 실패: %w", err)}
		}
	}
	return nil
}

// joinCleanup adds a failed cleanup to the finish result. Alone it stays a
// leftover, so the run succeeds.
func joinCleanup(failed, err error) error {
	if err == nil {
		return failed
	}
	if failed == nil {
		return err
	}
	return errors.Join(failed, err)
}

func join(head, body string) string {
	if body == "" {
		return head
	}
	return head + "\n" + body
}

// tail keeps the last lines of command output within a byte budget.
func tail(out string, lines, size int) string {
	all := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	text := strings.TrimSpace(strings.Join(all, "\n"))
	if len(text) > size {
		text = text[len(text)-size:]
		// Start on a whole line, and never inside a UTF-8 sequence.
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
		text = strings.ToValidUTF8(text, "")
	}
	return text
}
