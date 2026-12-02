package runner

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"my-ticket/server/internal/brief"
)

// fakeGH answers gh for one pull request in the given state.
type fakeGH struct {
	mu    sync.Mutex
	state string
	calls [][]string
}

func (g *fakeGH) exec(_ context.Context, _, _ string, args ...string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, args)
	switch strings.Join(args[:2], " ") {
	case "pr view":
		return `{"state":"` + g.state + `","statusCheckRollup":[]}`, nil
	case "pr merge":
		g.state = "MERGED"
	}
	return "", nil
}

func (g *fakeGH) merges() [][]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out [][]string
	for _, call := range g.calls {
		if call[0] == "pr" && call[1] == "merge" {
			out = append(out, call)
		}
	}
	return out
}

func prRunner(t *testing.T, state State, ghState string) (*Runner, *fakeGH) {
	t.Helper()
	g := &fakeGH{state: ghState}
	r := &Runner{State: state}
	r.defaults()
	r.GitHub.Exec = g.exec
	return r, g
}

func prJob(run, issue, repo, branch, url string, b brief.Brief) Job {
	b.PullRequest = true
	if b.GithubRepo == "" {
		b.GithubRepo = "acme/web"
	}
	return Job{Run: run, Issue: issue, Repo: repo, Branch: branch, BaseBranch: "main", MergeMethod: "merge",
		PR: &PullRequest{Number: 7, URL: url}, Brief: b}
}

// The project's GitHub repository changed after the pull request was opened:
// number 7 there is another pull request.
func TestPullRequestOfAnotherRepositoryIsNotMerged(t *testing.T) {
	repo := gitRepo(t)
	state := State{Dir: t.TempDir()}
	worktree, branch := workOn(t, repo, state, "TEST-11")
	r, g := prRunner(t, state, "OPEN")
	job := prJob("01938240-6c00-7000-8000-0000000000c1", "TEST-11", repo, branch, "https://github.com/acme/old/pull/7", brief.Brief{GithubRepo: "acme/new", Finish: "review"})
	if err := r.finishPullRequest(t.Context(), job, worktree, func(string) {}); err == nil || !strings.Contains(err.Error(), "acme/new") {
		t.Fatalf("finish = %v", err)
	}
	if len(g.merges()) != 0 || !exists(worktree) {
		t.Fatalf("merged %v", g.merges())
	}
}

func TestPullRequestMergesOnlyTheCommitItHas(t *testing.T) {
	repo := gitRepo(t)
	state := State{Dir: t.TempDir()}
	worktree, branch := workOn(t, repo, state, "TEST-12")
	head := gitIn(t, repo, "rev-parse", "refs/heads/"+branch)
	r, g := prRunner(t, state, "OPEN")
	job := prJob("01938240-6c00-7000-8000-0000000000c2", "TEST-12", repo, branch, "https://github.com/acme/web/pull/7", brief.Brief{Finish: "review"})
	if err := r.finishPullRequest(t.Context(), job, worktree, func(string) {}); err != nil {
		t.Fatal(err)
	}
	merges := g.merges()
	if len(merges) != 1 || !slices.Equal(merges[0][len(merges[0])-2:], []string{"--match-head-commit", head}) {
		t.Fatalf("merge calls %v, want head %s", merges, head)
	}
}

// The runner merged on GitHub and stopped before it deployed: the finish
// sent again deploys. A pull request a person merged on GitHub is not deployed.
func TestDeployOwedAfterAMergeSurvivesARestart(t *testing.T) {
	for _, tt := range []struct {
		name   string
		owed   bool
		deploy bool
	}{
		{"merged by this runner", true, true},
		{"merged by a person", false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := gitRepo(t)
			remote := t.TempDir()
			gitIn(t, remote, "init", "-q", "--bare")
			gitIn(t, repo, "remote", "add", "origin", remote)
			gitIn(t, repo, "push", "-q", "origin", "main")
			state := State{Dir: t.TempDir()}
			worktree, branch := workOn(t, repo, state, "TEST-13")
			run := "01938240-6c00-7000-8000-0000000000c3"
			if err := state.Save(RunFile{Run: run, Issue: "TEST-13", Repo: repo, Worktree: worktree, Branch: branch, Deploy: tt.owed}); err != nil {
				t.Fatal(err)
			}
			mark := filepath.Join(t.TempDir(), "deployed")
			r, g := prRunner(t, state, "MERGED")
			job := prJob(run, "TEST-13", repo, branch, "https://github.com/acme/web/pull/7", brief.Brief{Finish: "deploy", DeployCmd: "touch " + mark})
			if err := r.finishPullRequest(t.Context(), job, worktree, func(string) {}); err != nil {
				t.Fatal(err)
			}
			if exists(mark) != tt.deploy || len(g.merges()) != 0 {
				t.Fatalf("deployed %v, merges %v", exists(mark), g.merges())
			}
		})
	}
}

func TestDeployOwedIsWrittenBeforeTheMerge(t *testing.T) {
	repo := gitRepo(t)
	state := State{Dir: t.TempDir()}
	worktree, branch := workOn(t, repo, state, "TEST-14")
	run := "01938240-6c00-7000-8000-0000000000c4"
	r, g := prRunner(t, state, "OPEN")
	owed := false
	exec := g.exec
	r.GitHub.Exec = func(ctx context.Context, dir, stdin string, args ...string) (string, error) {
		if args[1] == "merge" {
			file, err := state.Load(run)
			owed = err == nil && file.Deploy
			// The runner stops right after GitHub merged.
			_, _ = exec(ctx, dir, stdin, args...)
			return "", context.Canceled
		}
		return exec(ctx, dir, stdin, args...)
	}
	job := prJob(run, "TEST-14", repo, branch, "https://github.com/acme/web/pull/7", brief.Brief{Finish: "deploy", DeployCmd: "true"})
	_ = r.finishPullRequest(t.Context(), job, worktree, func(string) {})
	if !owed {
		t.Fatal("the deploy was not recorded before the merge")
	}
	if err := os.Remove(filepath.Join(state.Dir, "runs", run+".json")); err != nil {
		t.Fatal(err)
	}
}

// Uncommitted work in the worktree is not merged away, nor removed with the
// worktree once a person merged on GitHub.
func TestPullRequestKeepsUncommittedWork(t *testing.T) {
	for _, tt := range []struct {
		name, state string
		fails       bool
	}{
		{"open", "OPEN", true},
		{"merged on GitHub", "MERGED", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := gitRepo(t)
			state := State{Dir: t.TempDir()}
			worktree, branch := workOn(t, repo, state, "TEST-15")
			notes := filepath.Join(worktree, "notes.txt")
			if err := os.WriteFile(notes, []byte("not committed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			r, g := prRunner(t, state, tt.state)
			job := prJob("01938240-6c00-7000-8000-0000000000c5", "TEST-15", repo, branch, "https://github.com/acme/web/pull/7", brief.Brief{Finish: "review"})
			var lines []string
			err := r.finishPullRequest(t.Context(), job, worktree, func(s string) { lines = append(lines, s) })
			if (err != nil) != tt.fails {
				t.Fatalf("finish = %v", err)
			}
			if tt.fails && len(g.merges()) != 0 {
				t.Fatalf("merged with uncommitted work: %v", g.merges())
			}
			if !exists(notes) || !hasBranch(t, repo, branch) {
				t.Fatal("uncommitted work removed")
			}
			if !tt.fails && (len(lines) != 1 || !strings.Contains(lines[0], "커밋하지 않은 변경")) {
				t.Fatalf("history %q", lines)
			}
		})
	}
}

func TestPullRequestTextHidesTokens(t *testing.T) {
	state := State{Dir: t.TempDir()}
	run := "01938240-6c00-7000-8000-0000000000c6"
	if err := state.Save(RunFile{Run: run, Issue: "TEST-16", Token: "run-secret-token"}); err != nil {
		t.Fatal(err)
	}
	r := &Runner{State: state, URL: "https://fake.example", Token: "runner-secret-token"}
	job := Job{Run: run, Issue: "TEST-16", Repo: "/srv/repo"}
	hide := r.hidden(job, state.Worktree("TEST-16"))
	for _, secret := range []string{"run-secret-token", "runner-secret-token"} {
		if !slices.Contains(hide, secret) {
			t.Errorf("%s not hidden: %q", secret, hide)
		}
	}
}
