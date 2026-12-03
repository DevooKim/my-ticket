package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-ticket/server/internal/db"
)

// noEvent fails when a run's history has a line with all the parts.
func noEvent(t *testing.T, events []string, parts ...string) {
	t.Helper()
	if hasEvent(events, "", parts...) {
		t.Errorf("events have %q: %q", parts, events)
	}
}

// The finish steps of a scope `commit` bot on a local merge (SPEC §8.6): an
// approved run is not tested, a step runs when its command is set, a squash
// makes one commit, and each failure says where it stopped.
func TestFinishStepsOnALocalMerge(t *testing.T) {
	tests := []struct {
		name                  string
		approve, squash, push bool
		test, deploy          string
		conflict, refusePush  bool
		ok, merged, deploys   bool
		has, never            []string
		reason                string
	}{
		{name: "approved: merge, push and deploy without the test", approve: true, push: true,
			test: "touch \"$OUT\"/tested.txt", deploy: "git log -1 --format=%s > \"$OUT\"/deployed.txt",
			ok: true, merged: true, deploys: true, has: []string{"push: origin main", "배포 통과: git log"}, never: []string{"테스트"}},
		{name: "approved without a deploy command only merges", approve: true, ok: true, merged: true, never: []string{"테스트", "배포", "push"}},
		{name: "without approval a squash makes one commit", squash: true, test: "true", ok: true, merged: true,
			has: []string{"테스트 통과: true"}, never: []string{"배포"}},
		{name: "approved squash", approve: true, squash: true, ok: true, merged: true},
		{name: "a squash conflict leaves main as it was", squash: true, conflict: true, reason: "완료 단계 실패: 머지 충돌: made.txt"},
		{name: "a merge conflict leaves main as it was", approve: true, conflict: true, reason: "완료 단계 실패: 머지 충돌: made.txt"},
		{name: "a refused push fails after the merge and skips the deploy", push: true, refusePush: true, deploy: "touch \"$OUT\"/deployed.txt",
			merged: true, reason: "완료 단계 실패: push 실패: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := t.TempDir()
			t.Setenv("OUT", out)
			f := newRunnerFixture(t, map[bool]string{true: "review", false: "merge"}[tt.approve])
			repo, origin := reviewRepo(t)
			f.setRepo(repo)
			patch := map[string]any{"push_after_merge": tt.push, "test_cmd": nil, "deploy_cmd": nil}
			if tt.test != "" {
				patch["test_cmd"] = tt.test
			}
			if tt.deploy != "" {
				patch["deploy_cmd"] = tt.deploy
			}
			if tt.squash {
				patch["merge_method"] = "squash"
			}
			f.setProject(patch)
			if tt.refusePush {
				hook := filepath.Join(origin, "hooks", "pre-receive")
				if err := os.WriteFile(hook, []byte("#!/bin/sh\necho refused by policy >&2\nexit 1\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			f.startRunner([]string{"claude"}, nil)
			issue, started, token := f.agentRun()
			worktree := f.state.Worktree(strings.TrimPrefix(started.Branch.String, "mt/"))
			if tt.conflict {
				commitFile(t, repo, "made.txt", "main's own\n", "main's made.txt")
			}
			before := gitIn(t, repo, "rev-parse", "main")
			f.done(token, worktree, "made.txt")
			if tt.approve {
				f.waitState(issue, "reviewing")
				f.mutate("issue.approve", map[string]any{"id": issue})
			}
			run := f.waitState(issue, map[bool]string{true: "succeeded", false: "failed"}[tt.ok])
			events := f.events(run.ID)
			for _, part := range tt.has {
				if !hasEvent(events, "action: ", part) {
					t.Errorf("events lack %q: %q", part, events)
				}
			}
			for _, part := range tt.never {
				noEvent(t, events, part)
			}
			if tt.reason != "" && !strings.HasPrefix(run.Error.String, tt.reason) {
				t.Errorf("reason %q, want %q", run.Error.String, tt.reason)
			}
			if after := gitIn(t, repo, "rev-parse", "main"); (after != before) != tt.merged {
				t.Errorf("main moved %v, want %v", after != before, tt.merged)
			}
			if tt.conflict {
				if status := gitIn(t, repo, "status", "--porcelain", "--untracked-files=no"); status != "" {
					t.Errorf("main checkout left with %q", status)
				}
				gitIn(t, repo, "rev-parse", "--verify", started.Branch.String)
			}
			if tt.merged {
				parents := strings.Fields(gitIn(t, repo, "log", "-1", "--format=%P", "main"))
				subject := gitIn(t, repo, "log", "-1", "--format=%s", "main")
				if tt.squash && (len(parents) != 1 || subject != "TEST-1 Fake issue") {
					t.Errorf("squash commit %q with parents %v", subject, parents)
				}
				if !tt.squash && len(parents) != 2 {
					t.Errorf("merge commit has parents %v", parents)
				}
				f.noWorktree(worktree, started.Branch.String, repo)
			}
			if tt.push && !tt.refusePush {
				if got := gitIn(t, origin, "rev-parse", "main"); got != gitIn(t, repo, "rev-parse", "main") {
					t.Errorf("origin main %s after the push", got)
				}
			}
			_, err := os.Stat(filepath.Join(out, "deployed.txt"))
			if (err == nil) != tt.deploys {
				t.Errorf("deployed %v, want %v", err == nil, tt.deploys)
			}
			if _, err := os.Stat(filepath.Join(out, "tested.txt")); err == nil {
				t.Error("an approved run was tested")
			}
		})
	}
}

// An approved pull request is merged and then deployed from what GitHub
// merged; the test command does not run (SPEC §8.8).
func TestApprovedPullRequestIsMergedThenDeployed(t *testing.T) {
	out := t.TempDir()
	t.Setenv("OUT", out)
	f := newRunnerFixture(t, "review")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	gh.onMerge = func(head string) { gitIn(t, origin, "update-ref", "refs/heads/main", "refs/heads/"+head) }
	f.setProject(map[string]any{"test_cmd": "touch \"$OUT\"/tested.txt", "deploy_cmd": "cp a.txt deployed.txt"})
	f.startRunner([]string{"claude"}, nil)
	issue, run, worktree, _ := f.pullReady()
	if len(f.notices(issue)) != 1 {
		t.Fatalf("notices %+v", f.notices(issue))
	}
	f.mutate("issue.approve", map[string]any{"id": issue})
	f.waitState(issue, "succeeded")
	if got, err := os.ReadFile(filepath.Join(repo, "deployed.txt")); err != nil || string(got) != "a\n" {
		t.Fatalf("deployed %q %v", got, err)
	}
	events := f.events(run)
	if !hasEvent(events, "action: ", "PR #1 머지: 스쿼시") || !hasEvent(events, "action: ", "배포 통과: cp a.txt deployed.txt") {
		t.Errorf("events %q", events)
	}
	noEvent(t, events, "테스트")
	if _, err := os.Stat(filepath.Join(out, "tested.txt")); err == nil {
		t.Error("an approved pull request was tested")
	}
	f.noWorktree(worktree, "mt/test-1", repo)
}

// A deploy that fails after the runner merged the pull request fails the run;
// the merge stays, and the deploy is not owed again.
func TestDeployFailingAfterAPullRequestMerge(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	repo, origin := reviewRepo(t)
	f.setRepo(repo)
	gh := f.githubProject()
	gh.onMerge = func(head string) { gitIn(t, origin, "update-ref", "refs/heads/main", "refs/heads/"+head) }
	f.setProject(map[string]any{"deploy_cmd": "echo no server; exit 4"})
	f.startRunner([]string{"claude"}, nil)
	issue, run, worktree, n := f.pullReady()
	gh.set(n, "", checkRun("COMPLETED", "SUCCESS"))
	failed := f.waitState(issue, "failed")
	if !strings.HasPrefix(failed.Error.String, "완료 단계 실패: 배포 실패: echo no server; exit 4 (종료 코드 4)\nno server") {
		t.Fatalf("error %q", failed.Error.String)
	}
	if gh.prs[n].state != "MERGED" || len(gh.merged) != 1 {
		t.Fatalf("pull request %s, merged %v", gh.prs[n].state, gh.merged)
	}
	if !hasEvent(f.events(run), "action: ", "배포 실패: echo no server") {
		t.Errorf("events %q", f.events(run))
	}
	f.noWorktree(worktree, "mt/test-1", repo)
	if notices := f.notices(issue); len(notices) != 1 || notices[0].Type != "failed" {
		t.Fatalf("notices %+v", notices)
	}
}

// A scope `deploy` bot tests before it opens its pull request; the runner
// that merges it does not test again (SPEC §8.8).
func TestDeployBotsPullRequestIsTestedOnce(t *testing.T) {
	out := t.TempDir()
	t.Setenv("OUT", out)
	f := newRunnerFixture(t, "merge")
	repo, _ := reviewRepo(t)
	f.setRepo(repo)
	f.deployBot()
	gh := f.githubProject()
	f.setProject(map[string]any{"test_cmd": "touch \"$OUT\"/tested.txt"})
	f.startRunner([]string{"claude"}, nil)
	issue, started, token := f.agentRun()
	first := f.terminal(f.run(issue).Terminal.String).Job.Message
	for _, want := range []string{"테스트 명령: `touch \"$OUT\"/tested.txt`. PR을 열기 전에", "CI가 통과하면(CI가 없으면 바로) 러너가 PR을 머지한다."} {
		if !strings.Contains(first, want) {
			t.Errorf("first message lacks %q:\n%s", want, first)
		}
	}
	commitFile(t, f.state.Worktree("TEST-1"), "a.txt", "a\n", "add a")
	n := gh.add("mt/test-1")
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "PR 열었음"}, nil)
	f.waitPull(started.ID)
	gh.set(n, "", checkRun("COMPLETED", "SUCCESS"))
	f.waitState(issue, "succeeded")
	noEvent(t, f.events(started.ID), "테스트")
	if _, err := os.Stat(filepath.Join(out, "tested.txt")); err == nil {
		t.Error("the runner ran the test command of a scope deploy bot")
	}
	if len(gh.merged) != 1 {
		t.Fatalf("merged %v", gh.merged)
	}
}

// A scope `deploy` bot in a squash project squashes by itself; the runner
// sees the branch is in main although it is no ancestor (SPEC §8.6).
func TestDeployBotSquashesAndTheRunnerChecks(t *testing.T) {
	for _, squashed := range []bool{true, false} {
		t.Run(fmt.Sprintf("squashed %v", squashed), func(t *testing.T) {
			f := newRunnerFixture(t, "merge")
			repo, _ := reviewRepo(t)
			f.setRepo(repo)
			f.deployBot()
			f.setProject(map[string]any{"merge_method": "squash"})
			f.startRunner([]string{"claude"}, nil)
			issue, run, token := f.agentRun()
			first := f.terminal(f.run(issue).Terminal.String).Job.Message
			if want := "`git merge --squash mt/test-1` 뒤 `git commit -m \"TEST-1 Fake issue\"`"; !strings.Contains(first, want) {
				t.Fatalf("first message lacks %q:\n%s", want, first)
			}
			worktree := f.state.Worktree("TEST-1")
			commitFile(t, worktree, "hello.txt", "hello\n", "add hello")
			commitFile(t, worktree, "more.txt", "more\n", "add more")
			if squashed {
				gitIn(t, repo, "merge", "--squash", "mt/test-1")
				gitIn(t, repo, "commit", "-q", "-m", "TEST-1 Fake issue")
			}
			f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "머지함"}, nil)
			if !squashed {
				failed := f.waitState(issue, "failed")
				if failed.Error.String != "완료 단계 실패: mt/test-1이 main에 머지되지 않음" {
					t.Fatalf("error %q", failed.Error.String)
				}
				gitIn(t, repo, "rev-parse", "--verify", "mt/test-1")
				return
			}
			f.waitState(issue, "succeeded")
			f.noWorktree(worktree, "mt/test-1", repo)
			if got := runStates(t, f.conn, run.ID); !slices.Equal(got, []string{"queued", "starting", "running", "finishing", "succeeded"}) {
				t.Fatalf("states %v", got)
			}
		})
	}
}

// upgradeFrom030 puts the project's run settings back the way 0.3.0 kept them
// and upgrades the database again, as a server that moves to 0.4.0 does.
func (f *runnerFixture) upgradeFrom030(finish, test, deploy string, push bool) {
	f.t.Helper()
	for _, query := range []string{
		`DELETE FROM goose_db_version WHERE version_id >= 26`,
		`ALTER TABLE project_repos DROP COLUMN branch_found`,
		`ALTER TABLE project_repos DROP COLUMN branch_checked`,
		`ALTER TABLE run_settings ADD COLUMN finish TEXT NOT NULL DEFAULT 'review' CHECK (finish IN ('review', 'merge', 'deploy'))`,
		`ALTER TABLE run_settings DROP COLUMN approve`,
	} {
		if _, err := f.conn.ExecContext(f.t.Context(), query); err != nil {
			f.t.Fatal(err)
		}
	}
	nullable := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	if _, err := f.conn.ExecContext(f.t.Context(), `UPDATE run_settings SET finish = ?, test_cmd = ?, deploy_cmd = ?, push_after_merge = ? WHERE project_id = ?`,
		finish, nullable(test), nullable(deploy), push, f.project); err != nil {
		f.t.Fatal(err)
	}
	if err := db.MigrateTo(f.t.Context(), f.conn, 26); err != nil {
		f.t.Fatal(err)
	}
}

// A 0.3.0 database keeps each finish mode's flow after the upgrade (SPEC §6.4
// 0.4.0): the commands a mode never ran are gone and the rest still run.
func TestUpgradeKeepsEachFinishModesFlow(t *testing.T) {
	const test, deploy = "touch \"$OUT\"/tested.txt", "touch \"$OUT\"/deployed.txt"
	for _, tt := range []struct {
		finish            string
		github, deployBot bool
		tested, deploys   bool
		keptDeploy        bool
	}{
		{finish: "review"},
		{finish: "merge", tested: true},
		{finish: "deploy", tested: true, deploys: true, keptDeploy: true},
		{finish: "review", github: true},
		{finish: "merge", github: true, tested: true},
		{finish: "deploy", github: true, tested: true, deploys: true, keptDeploy: true},
		// A scope deploy bot deployed after the approval on a local merge, so that command stays.
		{finish: "review", deployBot: true, keptDeploy: true},
	} {
		name := fmt.Sprintf("%s github %v deploy bot %v", tt.finish, tt.github, tt.deployBot)
		t.Run(name, func(t *testing.T) {
			out := t.TempDir()
			t.Setenv("OUT", out)
			f := newRunnerFixture(t, "review")
			repo, origin := reviewRepo(t)
			f.setRepo(repo)
			var gh *fakeGH
			if tt.github {
				gh = f.githubProject()
				gh.onMerge = func(head string) { gitIn(t, origin, "update-ref", "refs/heads/main", "refs/heads/"+head) }
			}
			if tt.deployBot {
				f.deployBot()
			}
			f.upgradeFrom030(tt.finish, test, deploy, false)
			var approve bool
			var kept *string
			if err := f.conn.QueryRow(`SELECT approve, deploy_cmd FROM run_settings WHERE project_id = ?`, f.project).Scan(&approve, &kept); err != nil {
				t.Fatal(err)
			}
			if approve != (tt.finish == "review") || (kept != nil) != tt.keptDeploy {
				t.Fatalf("after the upgrade approve %v, deploy command %v", approve, kept)
			}
			f.startRunner([]string{"claude"}, nil)
			issue, started, token := f.agentRun()
			if tt.deployBot {
				first := f.terminal(f.run(issue).Terminal.String).Job.Message
				if !strings.Contains(first, "그때 테스트하고 머지하고 배포한 뒤") || !strings.Contains(first, "배포 명령: `"+deploy+"`") {
					t.Fatalf("a deploy bot no longer deploys after the approval:\n%s", first)
				}
				return
			}
			worktree := f.state.Worktree("TEST-1")
			f.done(token, worktree, "a.txt")
			switch {
			case tt.github && tt.finish == "review":
				f.waitState(issue, "reviewing")
				f.waitPull(started.ID)
				f.mutate("issue.approve", map[string]any{"id": issue})
			case tt.github:
				n, _, _ := f.waitPull(started.ID)
				gh.set(int(n), "", checkRun("COMPLETED", "SUCCESS"))
			case tt.finish == "review":
				f.waitState(issue, "reviewing")
				f.mutate("issue.approve", map[string]any{"id": issue})
			}
			f.waitState(issue, "succeeded")
			for file, want := range map[string]bool{"tested.txt": tt.tested, "deployed.txt": tt.deploys} {
				if _, err := os.Stat(filepath.Join(out, file)); (err == nil) != want {
					t.Errorf("%s made %v, want %v", file, err == nil, want)
				}
			}
		})
	}
}

// A 0.3.0 device still sends a finish mode; the server stores what it means
// now, by the rule of the upgrade (SPEC §6.4 0.4.0, §7.3).
func TestLegacyFinishModeIsTranslated(t *testing.T) {
	f := newRunnerFixture(t, "review")
	row := func() string {
		t.Helper()
		var got string
		if err := f.conn.QueryRow(`SELECT approve || ' ' || COALESCE(test_cmd, '-') || ' ' || COALESCE(deploy_cmd, '-') FROM run_settings
			WHERE project_id = ?`, f.project).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, tt := range []struct {
		patch map[string]any
		want  string
	}{
		{map[string]any{"finish": "deploy", "test_cmd": "make test", "deploy_cmd": "make deploy"}, "0 make test make deploy"},
		{map[string]any{"finish": "merge"}, "0 make test -"},
		{map[string]any{"deploy_cmd": "make deploy"}, "0 make test make deploy"},
		{map[string]any{"finish": "review", "deploy_cmd": "make deploy"}, "1 make test -"},
		{map[string]any{"approve": false, "deploy_cmd": "make deploy"}, "0 make test make deploy"},
	} {
		f.mutate("run_setting.set", map[string]any{"project_id": f.project, "patch": tt.patch})
		if got := row(); got != tt.want {
			t.Errorf("%v: %s, want %s", tt.patch, got, tt.want)
		}
	}
	if res := f.mutateAs(f.human, "run_setting.set", map[string]any{"project_id": f.project, "patch": map[string]any{"finish": "ship"}}); res.OK || res.Error != "invalid finish" {
		t.Fatalf("an unknown finish mode: %+v", res)
	}
}

// The runner says whether a repository has the project's default branch when
// its path is saved and when the owner changes the branch (SPEC §8.4).
func TestDefaultBranchIsChecked(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo := gitRepo(t)
	branch := func() string {
		t.Helper()
		var got string
		if err := f.conn.QueryRow(`SELECT COALESCE(branch_checked, '-') || ' ' || COALESCE(branch_found, '-') FROM project_repos
			WHERE project_id = ? AND deleted_at IS NULL`, f.project).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	wait := func(want string) {
		t.Helper()
		eventually(t, func() bool { return branch() == want }, func() string { return "branch check " + branch() + ", want " + want })
	}
	// A runner that is away checks once it connects.
	f.setRepo(repo)
	if got := branch(); got != "- -" {
		t.Fatalf("checked without a runner: %s", got)
	}
	stop := f.startRunner([]string{"claude"}, nil)
	wait("main 1")
	f.mutate("project.update", map[string]any{"id": f.project, "patch": map[string]any{"default_branch": "trunk"}})
	wait("trunk 0")
	gitIn(t, repo, "branch", "trunk")
	// A new path drops the last answer, and the runner looks again.
	other := gitRepo(t)
	gitIn(t, other, "branch", "-m", "main", "trunk")
	f.setRepo(other)
	wait("trunk 1")
	// Changing the default branch back asks again on the same connection.
	f.mutate("project.update", map[string]any{"id": f.project, "patch": map[string]any{"default_branch": "main"}})
	wait("main 0")
	f.mutate("project.update", map[string]any{"id": f.project, "patch": map[string]any{"default_branch": "trunk"}})
	wait("trunk 1")
	stop()
	f.mutate("project.update", map[string]any{"id": f.project, "patch": map[string]any{"default_branch": "main"}})
	f.startRunner([]string{"claude"}, nil)
	wait("main 0")
}
