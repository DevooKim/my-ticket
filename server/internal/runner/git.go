package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(environ(ctx), "GIT_TERMINAL_PROMPT=0")
	var out, errout bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errout
	if err := cmd.Run(); err != nil {
		if msg := lastLine(errout.String()); msg != "" {
			return "", &gitError{msg}
		}
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

type gitError struct{ msg string }

func (e *gitError) Error() string { return e.msg }

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// resolved follows symlinks in the longest existing prefix of path.
func resolved(path string) string {
	path = filepath.Clean(path)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolved(parent), filepath.Base(path))
}

func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// commonDir is the git directory a repository and all its worktrees share.
func commonDir(ctx context.Context, dir string) (string, error) {
	out, err := git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return resolved(out), nil
}

// sameRepo fails when an existing run worktree belongs to another repository
// than repo: the project's repository changed after the run started, and
// its branch name may stand for other work there.
func sameRepo(ctx context.Context, repo, worktree string) error {
	if _, err := os.Stat(worktree); err != nil {
		return nil
	}
	want, err := commonDir(ctx, repo)
	if err != nil {
		return fmt.Errorf("저장소 확인 실패: %w", err)
	}
	if got, err := commonDir(ctx, worktree); err != nil || got != want {
		return errors.New("저장소가 바뀜: 워크트리 " + worktree + "가 " + repo + "의 것이 아님")
	}
	return nil
}

// checkRepo returns a failure reason when path is not the top of a git work tree.
func checkRepo(ctx context.Context, path, worktree string) string {
	if path == "" {
		return "저장소 경로 없음"
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "저장소 폴더 없음: " + path
	}
	top, err := git(ctx, path, "rev-parse", "--show-toplevel")
	if err != nil || top == "" {
		return "git 저장소 아님: " + path
	}
	repo := resolved(path)
	if resolved(top) != repo {
		return "git 저장소 최상위 폴더 아님: " + path
	}
	if within(resolved(worktree), repo) {
		return "상태 폴더가 저장소 안에 있음: " + path
	}
	return ""
}

// prepareWorktree makes or reuses the run worktree on its branch and returns a
// failure reason, or "" when it is ready. legacy is set for the default
// runner, which owns the branches made before owners were recorded.
func prepareWorktree(ctx context.Context, repo, worktree, branch, base string, legacy bool) string {
	if branch == "" || base == "" {
		return "브랜치 정보 없음"
	}
	if _, err := os.Stat(worktree); err == nil {
		// A rework reuses the same branch and worktree (SPEC §8.4).
		head, err := git(ctx, worktree, "rev-parse", "--abbrev-ref", "HEAD")
		if err == nil && head == branch {
			if err := sameRepo(ctx, repo, worktree); err != nil {
				return err.Error()
			}
			return ""
		}
		return "워크트리 폴더가 이미 있음: " + worktree
	}
	if _, err := git(ctx, repo, "worktree", "prune"); err != nil {
		return "워크트리 정리 실패: " + err.Error()
	}
	if err := os.MkdirAll(filepath.Dir(worktree), 0o700); err != nil {
		return "워크트리 폴더 만들기 실패: " + err.Error()
	}
	args := []string{"worktree", "add", worktree, branch}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
			return "기준 브랜치 없음: " + base
		}
		args = []string{"worktree", "add", "-b", branch, worktree, base}
	} else if reason := otherOwner(ctx, repo, worktree, branch, legacy); reason != "" {
		return reason
	}
	if _, err := git(ctx, repo, args...); err != nil {
		return "워크트리 만들기 실패: " + err.Error()
	}
	// Recorded so another runner sharing the repository leaves the branch
	// alone; git drops it with the branch.
	if _, err := git(ctx, repo, "config", ownerKey(branch), worktree); err != nil {
		return "브랜치 주인 기록 실패: " + err.Error()
	}
	return ""
}

// ownerKey is the git setting that names the run worktree a branch was made
// for. Two runners on one machine (two profiles) can get the same issue key
// from different servers, and so the same branch name in a shared repository.
func ownerKey(branch string) string { return "branch." + branch + ".my-ticket-worktree" }

// otherOwner returns a failure reason when an existing branch is not this
// runner's: checked out in another worktree, or made for another one. A
// branch with no record was made before runner profiles, so by the default
// runner.
func otherOwner(ctx context.Context, repo, worktree, branch string, legacy bool) string {
	refused := "브랜치가 이미 있음: " + branch
	list, err := git(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "워크트리 목록 실패: " + err.Error()
	}
	path := ""
	for line := range strings.SplitSeq(list, "\n") {
		if value, ok := strings.CutPrefix(line, "worktree "); ok {
			path = value
		} else if line == "branch refs/heads/"+branch && resolved(path) != resolved(worktree) {
			return refused + " (다른 워크트리: " + path + ")"
		}
	}
	owner, err := git(ctx, repo, "config", "--get", ownerKey(branch))
	switch {
	case err == nil && owner != "" && resolved(owner) != resolved(worktree):
		return refused + " (다른 러너의 워크트리: " + owner + ")"
	case (err != nil || owner == "") && !legacy:
		return refused + " (다른 러너가 만든 브랜치일 수 있음)"
	}
	return ""
}

// Merge joins a run branch into its base with a merge commit (SPEC §8.6),
// then removes the run worktree and branch. On a conflict nothing is merged
// and the worktree stays. It never pushes and never switches the branch of
// a checkout.
func Merge(ctx context.Context, repo, worktree, branch, base string) error {
	return mergeThen(ctx, repo, worktree, branch, base, "", nil)
}

// mergeThen merges like Merge and runs after in the checkout that received
// the merge, before a temporary one is removed. With a squash message the
// branch goes in as one commit with that message instead of a merge commit.
// The run worktree and branch are removed even when after fails: the branch
// is merged by then.
func mergeThen(ctx context.Context, repo, worktree, branch, base, squash string, after func(dir string) error) error {
	if branch == "" || base == "" {
		return errors.New("브랜치 정보 없음")
	}
	if changes, err := git(ctx, worktree, "status", "--porcelain", "--untracked-files=all"); err != nil {
		return fmt.Errorf("워크트리 확인 실패: %w", err)
	} else if changes != "" {
		return errors.New("워크트리에 커밋하지 않은 변경 있음")
	}
	target, temporary, err := baseCheckout(ctx, repo, worktree, base)
	if err != nil {
		return err
	}
	if temporary {
		defer func() { _, _ = git(context.WithoutCancel(ctx), repo, "worktree", "remove", "--force", target) }()
	}
	if changes, err := git(ctx, target, "status", "--porcelain", "--untracked-files=no"); err != nil {
		return fmt.Errorf("기준 브랜치 확인 실패: %w", err)
	} else if changes != "" {
		return errors.New("기준 브랜치 " + base + "에 커밋하지 않은 변경 있음: " + target)
	}
	if squash != "" {
		err = squashMerge(ctx, target, branch, squash)
	} else {
		err = mergeCommit(ctx, target, branch)
	}
	if err != nil {
		return err
	}
	var failed error
	if after != nil {
		failed = after(target)
	}
	return joinCleanup(failed, cleanup(ctx, repo, worktree, branch))
}

func mergeCommit(ctx context.Context, target, branch string) error {
	if _, err := git(ctx, target, "merge", "--no-ff", "--no-edit", branch); err != nil {
		conflicts, _ := git(ctx, target, "diff", "--name-only", "--diff-filter=U")
		_, _ = git(ctx, target, "merge", "--abort")
		if conflicts != "" {
			return errors.New("머지 충돌: " + strings.Join(strings.Fields(conflicts), ", "))
		}
		return fmt.Errorf("머지 실패: %w", err)
	}
	return nil
}

// squashMerge brings a branch in as one commit (SPEC §8.6). A squash leaves no
// MERGE_HEAD, so a conflict is undone with reset --merge. Nothing to commit
// means the branch is in already: a finish sent again after a lost report.
func squashMerge(ctx context.Context, target, branch, message string) error {
	if _, err := git(ctx, target, "merge", "--squash", branch); err != nil {
		conflicts, _ := git(ctx, target, "diff", "--name-only", "--diff-filter=U")
		_, _ = git(ctx, target, "reset", "--merge")
		if conflicts != "" {
			return errors.New("머지 충돌: " + strings.Join(strings.Fields(conflicts), ", "))
		}
		return fmt.Errorf("머지 실패: %w", err)
	}
	if _, err := git(ctx, target, "diff", "--cached", "--quiet"); err == nil {
		return nil
	}
	if _, err := git(ctx, target, "commit", "--no-edit", "-m", message); err != nil {
		_, _ = git(ctx, target, "reset", "--merge")
		return fmt.Errorf("머지 실패: %w", err)
	}
	return nil
}

// merged reports whether branch is in base: an ancestor after a merge commit,
// or, after a squash, a branch whose merge would change nothing in base.
func merged(ctx context.Context, repo, branch, base string) bool {
	if _, err := git(ctx, repo, "merge-base", "--is-ancestor", "refs/heads/"+branch, "refs/heads/"+base); err == nil {
		return true
	}
	tree, err := git(ctx, repo, "merge-tree", "--write-tree", "refs/heads/"+base, "refs/heads/"+branch)
	if err != nil {
		return false
	}
	want, err := git(ctx, repo, "rev-parse", "refs/heads/"+base+"^{tree}")
	return err == nil && strings.TrimSpace(strings.SplitN(tree, "\n", 2)[0]) == want
}

// HasBranch reports whether a repository has the branch a run would start
// from, the same way a run's start looks for it (SPEC §8.4).
func HasBranch(ctx context.Context, repo, branch string) bool {
	_, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", branch+"^{commit}")
	return err == nil
}

// baseCheckout finds the checkout that has base checked out, other than the
// run worktree. Without one, it adds a temporary worktree next to the run's.
func baseCheckout(ctx context.Context, repo, worktree, base string) (string, bool, error) {
	list, err := git(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "", false, fmt.Errorf("워크트리 목록 실패: %w", err)
	}
	run := resolved(worktree)
	path := ""
	for line := range strings.SplitSeq(list, "\n") {
		if value, ok := strings.CutPrefix(line, "worktree "); ok {
			path = value
		} else if line == "branch refs/heads/"+base && resolved(path) != run {
			return path, false, nil
		}
	}
	temp := worktree + ".merge"
	_, _ = git(ctx, repo, "worktree", "remove", "--force", temp)
	if err := os.RemoveAll(temp); err != nil {
		return "", false, fmt.Errorf("임시 워크트리 정리 실패: %w", err)
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+base); err != nil {
		return "", false, errors.New("기준 브랜치 없음: " + base)
	}
	if _, err := git(ctx, repo, "worktree", "add", temp, base); err != nil {
		return "", false, fmt.Errorf("임시 워크트리 만들기 실패: %w", err)
	}
	return temp, true, nil
}
