package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"my-ticket/server/internal/brief"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// workOn prepares the run worktree of issue on its branch with one commit.
func workOn(t *testing.T, repo string, state State, issue string) (worktree, branch string) {
	t.Helper()
	worktree, branch = state.Worktree(issue), "mt/"+strings.ToLower(issue)
	if _, reason := prepareWorktree(t.Context(), repo, worktree, branch, "main", testOwner); reason != "" {
		t.Fatal(reason)
	}
	if err := os.WriteFile(filepath.Join(worktree, strings.ToLower(issue)+".txt"), []byte(issue+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, worktree, "add", ".")
	gitIn(t, worktree, "commit", "-q", "-m", issue)
	return worktree, branch
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func hasBranch(t *testing.T, repo, branch string) bool {
	t.Helper()
	return exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func TestVerifyKeepsAWorktreeWithUncommittedWork(t *testing.T) {
	repo := gitRepo(t)
	state := State{Dir: t.TempDir()}
	worktree, branch := workOn(t, repo, state, "TEST-1")
	gitIn(t, repo, "merge", "-q", "--no-ff", "--no-edit", branch)
	notes := filepath.Join(worktree, "notes.txt")
	if err := os.WriteFile(notes, []byte("not committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var lines []string
	if err := Verify(t.Context(), repo, worktree, branch, "main", func(s string) { lines = append(lines, s) }); err != nil {
		t.Fatalf("Verify = %v", err)
	}
	if !exists(notes) || !hasBranch(t, repo, branch) {
		t.Fatal("uncommitted work was removed with its worktree")
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "커밋하지 않은 변경") {
		t.Fatalf("history = %q", lines)
	}
}

func TestCleanupRemovesAWorktreeWithOnlyIgnoredFiles(t *testing.T) {
	repo := gitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("build/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", ".gitignore")
	gitIn(t, repo, "commit", "-q", "-m", "ignore")
	state := State{Dir: t.TempDir()}
	worktree, branch := workOn(t, repo, state, "TEST-2")
	gitIn(t, repo, "merge", "-q", "--no-ff", "--no-edit", branch)
	if err := os.MkdirAll(filepath.Join(worktree, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, "build", "out"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Verify(t.Context(), repo, worktree, branch, "main", func(string) {}); err != nil {
		t.Fatalf("Verify = %v", err)
	}
	if exists(worktree) || hasBranch(t, repo, branch) {
		t.Fatal("a worktree with only ignored files was kept")
	}
}

// A run's repository mapping changed after it started: the finish must not
// merge or delete in the other repository, which has a branch of that name.
func TestFinishRefusesAWorktreeOfAnotherRepository(t *testing.T) {
	first, second := gitRepo(t), gitRepo(t)
	state := State{Dir: t.TempDir()}
	worktree, branch := workOn(t, first, state, "TEST-3")
	gitIn(t, second, "branch", branch)
	gitIn(t, second, "merge", "-q", "--no-ff", "--no-edit", branch)
	r := &Runner{State: state, Finish: Finish}
	r.defaults()
	job := Job{Run: "01938240-6c00-7000-8000-0000000000a3", Issue: "TEST-3", Repo: second, Branch: branch, BaseBranch: "main",
		Brief: brief.Brief{Scope: "deploy", Finish: "merge"}}
	if err := r.runFinish(t.Context(), job, func(string) {}); err == nil || !strings.Contains(err.Error(), "저장소가 바뀜") {
		t.Fatalf("finish = %v", err)
	}
	if !hasBranch(t, second, branch) || !exists(worktree) {
		t.Fatal("the other repository's branch or the run worktree was removed")
	}
	if _, reason := prepareWorktree(t.Context(), second, worktree, branch, "main", testOwner); !strings.Contains(reason, "저장소가 바뀜") {
		t.Fatalf("reuse = %q", reason)
	}
}

// A sub-issue finish sent again after its report was lost finds nothing to merge.
func TestSubIssueFinishRunsTwice(t *testing.T) {
	repo := gitRepo(t)
	state := State{Dir: t.TempDir()}
	worktree, branch := workOn(t, repo, state, "TEST-4")
	job := Job{Repo: repo, Branch: branch, BaseBranch: "main", Brief: brief.Brief{IntoParent: true}}
	for i := range 2 {
		if err := Finish(t.Context(), job, worktree, func(string) {}); err != nil {
			t.Fatalf("finish %d = %v", i+1, err)
		}
	}
}

// A failure after the merge removed the branch; a finish sent again after
// the failed report was lost must fail the same way, not succeed.
func TestFinishReplaysAFailureAfterALostReport(t *testing.T) {
	repo := gitRepo(t)
	state := State{Dir: t.TempDir()}
	_, branch := workOn(t, repo, state, "TEST-5")
	r := &Runner{State: state, Finish: Finish}
	r.defaults()
	run := "01938240-6c00-7000-8000-0000000000a5"
	if err := state.Save(RunFile{Run: run, Issue: "TEST-5", Repo: repo, Worktree: state.Worktree("TEST-5"), Branch: branch, Terminal: "fake/1"}); err != nil {
		t.Fatal(err)
	}
	// No remote, so the push after the merge fails.
	job := Job{Run: run, Issue: "TEST-5", Repo: repo, Branch: branch, BaseBranch: "main", Brief: brief.Brief{Finish: "review", Push: true}}
	first := r.runFinish(t.Context(), job, func(string) {})
	if first == nil || !strings.Contains(first.Error(), "push 실패") {
		t.Fatalf("first finish = %v", first)
	}
	second := r.runFinish(t.Context(), job, func(string) {})
	if second == nil || second.Error() != first.Error() {
		t.Fatalf("second finish = %v, want %v", second, first)
	}
	file, err := state.Load(run)
	if err != nil || file.Terminal != "" {
		t.Fatalf("run file after failure: %+v %v", file, err)
	}
}

// A finish sent again after its success report was lost repeats the
// success; it does not merge or deploy a second time, even though a failed
// cleanup left the worktree and branch behind.
func TestFinishReplaysASuccessAfterALostReport(t *testing.T) {
	for _, tc := range []struct {
		name, leftover string
		lock           bool
	}{
		{name: "cleaned up"},
		{name: "cleanup failed", lock: true, leftover: "워크트리 정리 실패: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitRepo(t)
			state := State{Dir: t.TempDir()}
			worktree, branch := workOn(t, repo, state, "TEST-8")
			if tc.lock {
				gitIn(t, repo, "worktree", "lock", worktree)
			}
			r := &Runner{State: state, Finish: Finish}
			r.defaults()
			run := "01938240-6c00-7000-8000-0000000000a8"
			deploys := filepath.Join(t.TempDir(), "deploys")
			job := Job{Run: run, Issue: "TEST-8", Repo: repo, Branch: branch, BaseBranch: "main",
				Brief: brief.Brief{Finish: "deploy", DeployCmd: "echo deployed >> " + deploys}}
			for attempt := range 2 {
				err := r.runFinish(t.Context(), job, func(string) {})
				left, ok := onlyLeftover(err)
				switch {
				case tc.leftover == "" && err != nil:
					t.Fatalf("finish %d = %v", attempt, err)
				case tc.leftover != "" && (!ok || !strings.HasPrefix(left.Error(), tc.leftover)):
					t.Fatalf("finish %d = %v, want a leftover %q", attempt, err, tc.leftover)
				}
			}
			if out, err := os.ReadFile(deploys); err != nil || string(out) != "deployed\n" {
				t.Fatalf("deploys: %q %v", out, err)
			}
			if merges := gitIn(t, repo, "rev-list", "--merges", "--count", "main"); merges != "1" {
				t.Fatalf("merges on main: %s", merges)
			}
			if file, err := state.Load(run); err != nil || !file.Succeeded || !file.Ended || file.Terminal != "" {
				t.Fatalf("run file after success: %+v %v", file, err)
			}
			if exists(worktree) != tc.lock {
				t.Fatalf("worktree exists = %v", exists(worktree))
			}
		})
	}
}

// Two approved runs of one repository merge into the same checkout; their
// finish steps must not overlap.
func TestFinishesOfOneRepositoryTakeTurns(t *testing.T) {
	repo := gitRepo(t)
	state := State{Dir: t.TempDir()}
	lock := filepath.Join(t.TempDir(), "lock")
	deploy := "mkdir " + lock + " || exit 1; sleep 0.3; rmdir " + lock
	r := &Runner{State: state, Finish: Finish}
	r.defaults()
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, issue := range []string{"TEST-6", "TEST-7"} {
		_, branch := workOn(t, repo, state, issue)
		job := Job{Run: "01938240-6c00-7000-8000-0000000000b" + string(rune('0'+i)), Issue: issue, Repo: repo, Branch: branch, BaseBranch: "main",
			Brief: brief.Brief{Finish: "deploy", DeployCmd: deploy}}
		wg.Go(func() { errs[i] = r.runFinish(context.Background(), job, func(string) {}) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatalf("finishes = %v", err)
	}
}

// A squash sent again after it went in commits nothing more, and a squashed
// branch reads as merged though it is no ancestor of main (SPEC §8.6).
func TestSquashIsSafeToRepeat(t *testing.T) {
	repo := gitRepo(t)
	gitIn(t, repo, "config", "user.name", "Test")
	gitIn(t, repo, "config", "user.email", "test@example.invalid")
	state := State{Dir: t.TempDir()}
	_, branch := workOn(t, repo, state, "TEST-1")
	if merged(t.Context(), repo, branch, "main") {
		t.Fatal("an unmerged branch reads as merged")
	}
	for range 2 {
		if err := squashMerge(t.Context(), repo, branch, "TEST-1 첫 일"); err != nil {
			t.Fatal(err)
		}
	}
	if got := gitIn(t, repo, "log", "--format=%s", "main"); got != "TEST-1 첫 일\ninit" {
		t.Fatalf("main log %q", got)
	}
	if !merged(t.Context(), repo, branch, "main") {
		t.Fatal("a squashed branch does not read as merged")
	}
	if !HasBranch(t.Context(), repo, "main") || HasBranch(t.Context(), repo, "trunk") {
		t.Fatal("HasBranch")
	}
}
