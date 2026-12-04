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
	"time"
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

// branchOwner says whose runs a worktree is prepared for: the runner's server,
// whether it is the default runner, and whether the issue had an attempt
// before this one.
type branchOwner struct {
	server     string
	legacy     bool
	prior      bool
	githubRepo string
	// wait is how long to wait for another runner's run to leave the
	// branch's worktree.
	wait time.Duration
}

// prepareWorktree makes or reuses the run worktree on its branch and returns
// whether an existing branch (local or fetched from remote) was carried over,
// plus a failure reason or "" when ready.
func prepareWorktree(ctx context.Context, repo, worktree, branch, base string, owner branchOwner) (bool, string) {
	if branch == "" || base == "" {
		return false, "브랜치 정보 없음"
	}
	if _, err := os.Stat(worktree); err == nil {
		// A rework reuses the same branch and worktree (SPEC §8.4).
		head, err := git(ctx, worktree, "rev-parse", "--abbrev-ref", "HEAD")
		if err == nil && head == branch {
			if err := sameRepo(ctx, repo, worktree); err != nil {
				return false, err.Error()
			}
			return true, ""
		}
		return false, "워크트리 폴더가 이미 있음: " + worktree
	}
	if _, err := git(ctx, repo, "worktree", "prune"); err != nil {
		return false, "워크트리 정리 실패: " + err.Error()
	}
	if err := os.MkdirAll(filepath.Dir(worktree), 0o700); err != nil {
		return false, "워크트리 폴더 만들기 실패: " + err.Error()
	}
	args := []string{"worktree", "add", worktree, branch}
	carried := true
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		// Only an issue with an earlier attempt can have code on the project's
		// remote (SPEC §8.4); a first attempt skips the network.
		fetched := false
		if owner.prior {
			remote := repoRemote(ctx, repo, owner.githubRepo)
			_, fetchErr := git(ctx, repo, "fetch", remote, "refs/heads/"+branch+":refs/heads/"+branch)
			fetched = fetchErr == nil
		}
		if !fetched {
			carried = false
			if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
				return false, "기준 브랜치 없음: " + base
			}
			args = []string{"worktree", "add", "-b", branch, worktree, base}
		}
	} else if reason := claimBranch(ctx, repo, worktree, branch, owner); reason != "" {
		return false, reason
	}
	if _, err := git(ctx, repo, args...); err != nil {
		return false, "워크트리 만들기 실패: " + err.Error()
	}
	// Recorded so another runner sharing the repository recognizes this
	// worktree and its server; git drops both with the branch.
	if _, err := git(ctx, repo, "config", ownerKey(branch), worktree); err != nil {
		return false, "브랜치 주인 기록 실패: " + err.Error()
	}
	if owner.server != "" {
		if _, err := git(ctx, repo, "config", serverKey(branch), owner.server); err != nil {
			return false, "브랜치 주인 기록 실패: " + err.Error()
		}
	}
	return carried, ""
}

// ownerKey is the git setting that names the run worktree a branch was made
// for.
func ownerKey(branch string) string { return "branch." + branch + ".my-ticket-worktree" }

// serverKey is the git setting that names the server whose issue a branch is
// for. Two runners on one machine (two workspaces) can get the same issue key
// from different servers, and so the same branch name in a shared repository.
func serverKey(branch string) string { return "branch." + branch + ".my-ticket-server" }

// claimBranch decides whether an existing branch is this issue's. One made
// for the same server is the same issue, so it is carried over from another
// runner; one made for another server never is. A branch with no server
// record predates 0.4.0 and keeps the earlier rule.
func claimBranch(ctx context.Context, repo, worktree, branch string, owner branchOwner) string {
	recorded, _ := git(ctx, repo, "config", "--get", serverKey(branch))
	switch {
	case recorded != "" && recorded == owner.server:
		return claimExistingBranch(ctx, repo, worktree, branch, owner.wait)
	case recorded != "":
		return "브랜치가 이미 있음: " + branch + " (다른 서버의 러너가 만든 브랜치)"
	}
	return otherOwner(ctx, repo, worktree, branch, owner.legacy)
}

// otherOwner returns a failure reason when an existing branch made before
// 0.4.0 is not this runner's: checked out in another worktree, or made for
// another one. A branch with no record was made before runner workspaces, so
// by the default runner.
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

// claimExistingBranch checks whether an existing local branch can be checked
// out into worktree. If it is not checked out elsewhere it is reused directly.
// If another runner's worktree holds it and has no live run and no uncommitted
// changes, that worktree is removed so this runner can continue on the branch.
func claimExistingBranch(ctx context.Context, repo, worktree, branch string, wait time.Duration) string {
	refused := "브랜치가 이미 있음: " + branch
	list, err := git(ctx, repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "워크트리 목록 실패: " + err.Error()
	}
	path := ""
	otherPath := ""
	for line := range strings.SplitSeq(list, "\n") {
		if value, ok := strings.CutPrefix(line, "worktree "); ok {
			path = value
		} else if line == "branch refs/heads/"+branch && resolved(path) != resolved(worktree) {
			otherPath = path
			break
		}
	}
	if otherPath == "" {
		return ""
	}
	owner, _ := git(ctx, repo, "config", "--get", ownerKey(branch))
	isRunnerWT := (owner != "" && resolved(owner) == resolved(otherPath)) || filepath.Base(filepath.Dir(otherPath)) == "worktrees"
	if !isRunnerWT {
		return refused + " (다른 워크트리: " + otherPath + ". 그 워크트리에서 다른 브랜치로 옮기거나 정리한 뒤 다시 시도하세요)"
	}
	otherState := State{Dir: filepath.Dir(filepath.Dir(otherPath))}
	// The run there is usually the one this start replaces, canceled by the
	// same change: its runner gets to it a moment later.
	deadline := time.Now().Add(wait)
	for liveRun(otherState, otherPath) {
		if time.Now().After(deadline) || ctx.Err() != nil {
			return refused + " (다른 실행이 사용 중: " + otherPath + ". 그 실행이 끝난 뒤 다시 시도하세요)"
		}
		time.Sleep(200 * time.Millisecond)
	}
	held, err := dirty(ctx, otherPath)
	if err != nil {
		return refused + " (워크트리 확인 실패: " + otherPath + ": " + err.Error() + ")"
	}
	if held {
		return refused + " (커밋하지 않은 변경이 남은 워크트리: " + otherPath + ". 변경을 커밋하거나 정리한 뒤 다시 시도하세요)"
	}
	if _, err := git(ctx, repo, "worktree", "remove", otherPath); err != nil {
		return "다른 러너의 워크트리 정리 실패: " + otherPath + ": " + err.Error()
	}
	return ""
}

// liveRun reports whether a run file of state that has not ended works in
// worktree.
func liveRun(state State, worktree string) bool {
	files, err := state.List()
	if err != nil {
		return false
	}
	target := resolved(worktree)
	for _, file := range files {
		if !file.Ended && resolved(file.Worktree) == target {
			return true
		}
	}
	return false
}

// cleanupClosed removes the worktree of a canceled or failed run once its
// issue is done or canceled, and deletes the branch only if it is already
// merged into base (SPEC §8.4, §8.6).
func cleanupClosed(ctx context.Context, repo, worktree, branch, base string) (string, error) {
	if _, err := os.Stat(worktree); err == nil {
		if err := sameRepo(ctx, repo, worktree); err != nil {
			return "", err
		}
		if _, err := git(ctx, repo, "worktree", "remove", "--force", worktree); err != nil {
			return "", &leftover{fmt.Errorf("워크트리 정리 실패: %w", err)}
		}
	}
	if _, err := git(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		return "", nil
	}
	// A squash merge leaves the branch out of base's history, so merged()
	// also asks whether merging it would change nothing.
	if base != "" && merged(ctx, repo, branch, base) {
		if _, err := git(ctx, repo, "branch", "-D", branch); err != nil {
			return "", &leftover{fmt.Errorf("브랜치 정리 실패: %w", err)}
		}
		return "", nil
	}
	return "워크트리 정리됨 (머지되지 않은 브랜치는 남김: " + branch + ")", nil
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
	if ctx.Err() != nil {
		return errFinishCanceled
	}
	noCancel := context.WithoutCancel(ctx)
	if squash != "" {
		err = squashMerge(noCancel, target, branch, squash)
	} else {
		err = mergeCommit(noCancel, target, branch)
	}
	if err != nil {
		return err
	}
	var failed error
	if after != nil {
		failed = after(target)
	}
	return joinCleanup(failed, cleanup(noCancel, repo, worktree, branch))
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
