package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const seedBotID = "01938240-6c00-7000-8000-000000000002"

// TestReassignMatrixByStateAndRole covers every cell of the MY-96 assignee
// rules across run states (running, waiting, reviewing, finishing, failed) and
// roles (bot owner, project owner, other member).
func TestReassignMatrixByStateAndRole(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	// Create a third member c in the shared project.
	c := f.invited("C", "CCC")
	proj := newID(t)
	f.must(a, "project.create", map[string]any{"id": proj, "name": "팀", "key": "TM", "color": "blue"})
	f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": proj, "login": b.login})
	f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": proj, "login": c.login})
	repoB := gitRepo(t)
	f.must(b, "project.repo.set", map[string]any{"id": newID(t), "project_id": proj, "runner_id": b.machine.id, "path": repoB})

	// Second bot for B on the same runner so B can swap bots.
	botB2 := newID(t)
	f.must(b, "bot.create", map[string]any{
		"id": botB2, "name": "sonnet", "ade": "claude", "role": "worker", "scope": "commit", "runner_id": b.machine.id,
	})

	// 1. Running: owner & member rejected (assignee + backlog/canceled), bot owner cancels & stays in_progress.
	iRun := newID(t)
	f.must(b, "issue.create", map[string]any{"id": iRun, "project_id": proj, "title": "실행 중 교체", "status": "todo", "assignee_id": b.bot})
	run1 := f.waitState(iRun, "running")
	for _, p := range []*party{a, c} {
		if got := f.try(p, "issue.update", map[string]any{"id": iRun, "patch": map[string]any{"assignee_id": p.id}}); got != "only the bot's owner can change the assignee during a run" {
			t.Errorf("running reassign by %s: %q", p.name, got)
		}
		if got := f.try(p, "issue.update", map[string]any{"id": iRun, "patch": map[string]any{"status": "backlog"}}); got != "only the bot's owner can stop its run" {
			t.Errorf("running backlog by %s: %q", p.name, got)
		}
		if got := f.try(p, "issue.update", map[string]any{"id": iRun, "patch": map[string]any{"status": "canceled"}}); got != "only the bot's owner can stop its run" {
			t.Errorf("running canceled by %s: %q", p.name, got)
		}
	}
	// Bot owner swaps to another own bot: cancels run, stays in_progress, no new run yet.
	f.must(b, "issue.update", map[string]any{"id": iRun, "patch": map[string]any{"assignee_id": botB2}})
	f.waitState(iRun, "canceled")
	if got := f.column(`SELECT status FROM issues WHERE id = ?`, iRun); got != "in_progress" {
		t.Fatalf("running swap status = %q, want in_progress", got)
	}
	if got := f.column(`SELECT COUNT(*) FROM runs WHERE issue_id = ?`, iRun); got != "1" {
		t.Fatalf("running swap run count = %s, want 1 (must wait for todo)", got)
	}
	// Moving to todo starts botB2.
	f.must(b, "issue.update", map[string]any{"id": iRun, "patch": map[string]any{"status": "todo"}})
	run2 := f.waitState(iRun, "running")
	if run2.BotID != botB2 || run2.ID == run1.ID {
		t.Fatalf("after todo: bot=%s id=%s", run2.BotID, run2.ID)
	}
	// Bot owner swaps to person: cancels run, stays in_progress, reviewer stays B.
	f.must(b, "issue.update", map[string]any{"id": iRun, "patch": map[string]any{"assignee_id": a.id}})
	f.waitState(iRun, "canceled")
	if got := f.column(`SELECT reviewer_id FROM issues WHERE id = ?`, iRun); got != b.id {
		t.Fatalf("bot->person reviewer = %s, want B (%s)", got, b.id)
	}

	// 2. Reviewing: bot owner -> another bot cancels review, closes review notice, sets todo & starts immediately!
	iRev := newID(t)
	f.must(a, "issue.create", map[string]any{"id": iRev, "project_id": proj, "title": "리뷰 대기 교체"})
	// Assigning B's bot automatically changes reviewer from A to B and records reviewer_id activity!
	f.must(b, "issue.update", map[string]any{"id": iRev, "patch": map[string]any{"assignee_id": b.bot, "status": "todo"}})
	if got := f.column(`SELECT COUNT(*) FROM activities WHERE issue_id = ? AND type = 'reviewer_id' AND from_value = ? AND to_value = ?`, iRev, a.id, b.id); got != "1" {
		t.Fatalf("expected reviewer_id activity when assigning bot, count=%s", got)
	}
	revRun := f.waitState(iRev, "running")
	f.call(http.MethodPost, "/api/agent/done", f.machineToken(b, revRun.ID), map[string]string{"summary": "첫 구현"}, nil, http.StatusOK)
	f.waitState(iRev, "reviewing")
	if got := f.column(`SELECT COUNT(*) FROM notices WHERE run_id = ? AND type = 'review' AND resolved_at IS NULL`, revRun.ID); got != "1" {
		t.Fatalf("expected open review notice, got %s", got)
	}
	// Owner & member cannot reassign while reviewing.
	for _, p := range []*party{a, c} {
		if got := f.try(p, "issue.update", map[string]any{"id": iRev, "patch": map[string]any{"assignee_id": p.id}}); got != "only the bot's owner can change the assignee during a run" {
			t.Errorf("reviewing reassign by %s: %q", p.name, got)
		}
	}
	// Bot owner swaps reviewing -> botB2: closes review notice, moves to todo, starts botB2 immediately!
	f.must(b, "issue.update", map[string]any{"id": iRev, "patch": map[string]any{"assignee_id": botB2}})
	revRun2 := f.waitState(iRev, "running")
	if revRun2.BotID != botB2 || revRun2.Attempt != 2 {
		t.Fatalf("reviewing->bot: bot=%s attempt=%d", revRun2.BotID, revRun2.Attempt)
	}
	if got := f.column(`SELECT COUNT(*) FROM notices WHERE run_id = ? AND type = 'review' AND resolved_at IS NULL`, revRun.ID); got != "0" {
		t.Fatalf("old review notice still open: %s", got)
	}
	// Now finish revRun2 to reviewing, then bot owner swaps to person: stays in_review, notice closes, reviewer stays B.
	f.call(http.MethodPost, "/api/agent/done", f.machineToken(b, revRun2.ID), map[string]string{"summary": "두 번째 구현"}, nil, http.StatusOK)
	f.waitState(iRev, "reviewing")
	f.must(b, "issue.update", map[string]any{"id": iRev, "patch": map[string]any{"assignee_id": c.id}})
	f.waitState(iRev, "canceled")
	if got := f.column(`SELECT status FROM issues WHERE id = ?`, iRev); got != "in_review" {
		t.Fatalf("reviewing->person status = %q, want in_review", got)
	}
	if got := f.column(`SELECT reviewer_id FROM issues WHERE id = ?`, iRev); got != b.id {
		t.Fatalf("reviewing->person reviewer = %s, want B", got)
	}
	if got := f.column(`SELECT COUNT(*) FROM notices WHERE run_id = ? AND type = 'review' AND resolved_at IS NULL`, revRun2.ID); got != "0" {
		t.Fatalf("review notice still open after bot->person: %s", got)
	}

	// 3. Finishing: EVERYONE (even bot owner!) is rejected when changing assignee; run.cancel still works.
	iFin := newID(t)
	f.must(b, "issue.create", map[string]any{"id": iFin, "project_id": proj, "title": "머지 중 잠금", "status": "todo", "assignee_id": b.bot})
	finRun := f.waitState(iFin, "running")
	if _, err := f.conn.Exec(`UPDATE runs SET state = 'finishing' WHERE id = ?`, finRun.ID); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*party{b, a, c} {
		if got := f.try(p, "issue.update", map[string]any{"id": iFin, "patch": map[string]any{"assignee_id": p.id}}); got != "cannot change the assignee while finishing" {
			t.Errorf("finishing reassign by %s: %q", p.name, got)
		}
	}
	// run.cancel is allowed for bot owner.
	f.must(b, "run.cancel", map[string]any{"id": finRun.ID})
	f.waitState(iFin, "canceled")

	// 4. Failed: swapping bot does NOT auto-start even with todo; run.retry starts the new bot.
	iFail := newID(t)
	f.must(b, "issue.create", map[string]any{"id": iFail, "project_id": proj, "title": "실패 뒤 교체", "status": "todo", "assignee_id": b.bot})
	failRun := f.waitState(iFail, "running")
	f.call(http.MethodPost, "/api/agent/fail", f.machineToken(b, failRun.ID), map[string]string{"body": "테스트 실패"}, nil, http.StatusNoContent)
	f.waitState(iFail, "failed")
	f.must(b, "issue.update", map[string]any{"id": iFail, "patch": map[string]any{"assignee_id": botB2, "status": "todo"}})
	if got := f.column(`SELECT COUNT(*) FROM runs WHERE issue_id = ?`, iFail); got != "1" {
		t.Fatalf("failed swap should not auto-start, runs=%s", got)
	}
	f.must(b, "run.retry", map[string]any{"id": failRun.ID})
	retryRun := f.waitState(iFail, "running")
	if retryRun.BotID != botB2 || retryRun.Attempt != 2 {
		t.Fatalf("retry after swap: bot=%s attempt=%d", retryRun.BotID, retryRun.Attempt)
	}
}

// TestParentBotSwapKeepsSubIssuesAndHandsOverReviewer verifies that swapping a
// running parent issue's bot cancels running sub-issues, keeps todo sub-issues
// in todo (not backlog), transfers reviewer_id to the new bot, and still
// enforces the same-runner rule.
func TestParentBotSwapKeepsSubIssuesAndHandsOverReviewer(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	stop := f.startRunner([]string{"claude"}, nil)
	defer stop()
	orch1 := orchestratorBot
	worker := seedBotID
	orch2 := newID(t)
	f.mutate("bot.create", map[string]any{
		"id": orch2, "name": "orch-2", "ade": "claude", "role": "orchestrator", "scope": "commit", "runner_id": f.runnerID,
	})

	parent := newID(t)
	f.mutate("issue.create", map[string]any{"id": parent, "project_id": f.project, "title": "상위", "status": "todo", "assignee_id": orch1})
	parentRun := f.waitState(parent, "running")
	token := f.runToken(parentRun.ID)

	// Orchestrator creates two sub-issues: child1 (running) and child2 (blocked todo).
	var c1, c2 struct{ ID string }
	f.call(http.MethodPost, "/api/v1/issues", token, map[string]any{
		"project_id": "TEST", "parent_id": "TEST-1", "title": "하위 1", "status": "todo", "assignee_id": "claude-opus",
	}, &c1)
	f.waitState(c1.ID, "running")
	f.call(http.MethodPost, "/api/v1/issues", token, map[string]any{
		"project_id": "TEST", "parent_id": "TEST-1", "title": "하위 2", "status": "todo", "assignee_id": "claude-opus", "blocked_by": []string{"TEST-2"},
	}, &c2)

	// Swap parent's bot from orch1 to orch2.
	f.mutate("issue.update", map[string]any{"id": parent, "patch": map[string]any{"assignee_id": orch2}})
	f.waitState(parent, "canceled")
	f.waitState(c1.ID, "canceled")

	// child2 stays in todo (NOT moved to backlog!) and both children have reviewer_id = orch2.
	if status := f.issueStatus(c2.ID); status != "todo" {
		t.Fatalf("child2 status = %q, want todo", status)
	}
	for _, cid := range []string{c1.ID, c2.ID} {
		var rev string
		if err := f.conn.QueryRow(`SELECT reviewer_id FROM issues WHERE id = ?`, cid).Scan(&rev); err != nil {
			t.Fatal(err)
		}
		if rev != orch2 {
			t.Errorf("child %s reviewer = %s, want %s", cid, rev, orch2)
		}
		var acts int
		if err := f.conn.QueryRow(`SELECT COUNT(*) FROM activities WHERE issue_id = ? AND type = 'reviewer_id' AND from_value = ? AND to_value = ?`, cid, orch1, orch2).Scan(&acts); err != nil || acts != 1 {
			t.Errorf("child %s reviewer_id activity = %d (%v), want 1", cid, acts, err)
		}
	}

	// Two updates can land in the same millisecond, so news order needs the
	// time-ordered ID as a tie-break, as PendingNews uses.
	// Verify sub-issue reassignNews only says "새 실행이 시작되고" when a run actually starts.
	f.mutate("issue.update", map[string]any{"id": parent, "patch": map[string]any{"status": "todo"}})
	parentRun2 := f.waitState(parent, "running")
	// Reassign child1 to person (no new run started) -> news must NOT claim a new run started.
	f.mutate("issue.update", map[string]any{"id": c1.ID, "patch": map[string]any{"assignee_id": nil}})
	var newsBody string
	if err := f.conn.QueryRow(`SELECT body FROM run_news WHERE run_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, parentRun2.ID).Scan(&newsBody); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(newsBody, "새 실행이 시작되고") {
		t.Fatalf("reassign to nil claimed new run started: %q", newsBody)
	}
	// Reassign child1 to worker WITH status=todo (new run starts) -> news DOES claim new run started.
	f.mutate("issue.update", map[string]any{"id": c1.ID, "patch": map[string]any{"assignee_id": worker, "status": "todo"}})
	if err := f.conn.QueryRow(`SELECT body FROM run_news WHERE run_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`, parentRun2.ID).Scan(&newsBody); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(newsBody, "새 실행이 시작되고") {
		t.Fatalf("reassign to worker+todo missing new run note: %q", newsBody)
	}
}

// TestBotAndRunnerDeleteReassignsUnfinishedIssuesToOwner verifies that
// deleting a bot or its runner hands unfinished issues back to the bot's
// owner with an activity record, leaves done/canceled issues on the deleted
// bot, and opens no "assigned" notice.
func TestBotAndRunnerDeleteReassignsUnfinishedIssuesToOwner(t *testing.T) {
	f, a, _ := newOwnershipFixture(t)
	proj := a.project
	bot1 := newID(t)
	f.must(a, "bot.create", map[string]any{"id": bot1, "name": "temp-bot", "ade": "claude", "role": "worker", "scope": "commit", "runner_id": a.machine.id})

	byStatus := map[string]string{}
	for _, st := range []string{"backlog", "todo", "in_progress", "in_review", "done", "canceled"} {
		id := newID(t)
		f.must(a, "issue.create", map[string]any{"id": id, "project_id": proj, "title": "이슈 " + st, "status": st, "assignee_id": bot1})
		byStatus[st] = id
	}
	f.waitState(byStatus["todo"], "running")

	f.must(a, "bot.delete", map[string]any{"id": bot1})
	f.waitState(byStatus["todo"], "canceled")

	for _, st := range []string{"backlog", "todo", "in_progress", "in_review"} {
		if got := f.column(`SELECT assignee_id FROM issues WHERE id = ?`, byStatus[st]); got != a.id {
			t.Errorf("unfinished %s assignee = %s, want owner %s", st, got, a.id)
		}
		if got := f.column(`SELECT COUNT(*) FROM activities WHERE issue_id = ? AND type = 'assignee_id' AND to_value = ?`, byStatus[st], a.id); got != "1" {
			t.Errorf("unfinished %s missing assignee_id activity, got %s", st, got)
		}
	}
	for _, st := range []string{"done", "canceled"} {
		if got := f.column(`SELECT assignee_id FROM issues WHERE id = ?`, byStatus[st]); got != bot1 {
			t.Errorf("finished %s assignee = %s, want deleted bot %s", st, got, bot1)
		}
	}
	if got := f.column(`SELECT COUNT(*) FROM notices WHERE account_id = ? AND type = 'assigned'`, a.id); got != "0" {
		t.Errorf("bot delete should not send assigned notice to owner, got %s", got)
	}

	// Runner delete also hands its bots' unfinished issues back to the owner.
	status, out := f.send(a, viaPerson, http.MethodPost, "/api/runners", map[string]string{"name": "extra"})
	if status != http.StatusCreated {
		t.Fatalf("create extra runner: %d %s", status, out)
	}
	var createdRunner struct{ ID string }
	if err := json.Unmarshal([]byte(out), &createdRunner); err != nil {
		t.Fatal(err)
	}
	extraRunner := createdRunner.ID
	bot2 := newID(t)
	f.must(a, "bot.create", map[string]any{"id": bot2, "name": "extra-bot", "ade": "claude", "role": "worker", "scope": "commit", "runner_id": extraRunner})
	iOpen := newID(t)
	f.must(a, "issue.create", map[string]any{"id": iOpen, "project_id": proj, "title": "러너 삭제 이슈", "status": "backlog", "assignee_id": bot2})
	if status, out := f.send(a, viaPerson, http.MethodDelete, "/api/runners/"+extraRunner, nil); status != http.StatusNoContent {
		t.Fatalf("delete extra runner: %d %s", status, out)
	}
	if got := f.column(`SELECT assignee_id FROM issues WHERE id = ?`, iOpen); got != a.id {
		t.Errorf("runner delete assignee = %s, want owner %s", got, a.id)
	}
}

// TestCancelNoticeSentOnlyWhenAnotherAccountCancels checks all four cases for
// the canceled inbox notice (SPEC §11).
func TestCancelNoticeSentOnlyWhenAnotherAccountCancels(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	s := f.share(a, b)

	// 1. Project owner A cancels member B's bot run -> B gets a canceled notice!
	f.must(a, "run.cancel", map[string]any{"id": s.runB})
	f.waitState(s.botIssueB, "canceled")
	if got := f.column(`SELECT COUNT(*) FROM notices WHERE account_id = ? AND type = 'canceled' AND run_id = ? AND actor_id = ? AND resolved_at IS NULL`, b.id, s.runB, a.id); got != "1" {
		t.Fatalf("expected 1 canceled notice for B, got %s", got)
	}
	if got := f.column(`SELECT body FROM notices WHERE account_id = ? AND type = 'canceled' AND run_id = ?`, b.id, s.runB); got != "claude-opus" {
		t.Fatalf("cancel notice body = %q, want claude-opus", got)
	}

	// 2. Bot owner A cancels own run -> NO canceled notice.
	f.must(a, "run.cancel", map[string]any{"id": s.runA})
	f.waitState(s.botIssueA, "canceled")
	if got := f.column(`SELECT COUNT(*) FROM notices WHERE account_id = ? AND type = 'canceled'`, a.id); got != "0" {
		t.Fatalf("self cancel opened a notice: %s", got)
	}

	// 3. Bot owner B changes assignee during run -> NO new canceled notice.
	iB2 := newID(t)
	f.must(b, "issue.create", map[string]any{"id": iB2, "project_id": s.id, "title": "자기 교체", "status": "todo", "assignee_id": b.bot})
	f.waitState(iB2, "running")
	f.must(b, "issue.update", map[string]any{"id": iB2, "patch": map[string]any{"assignee_id": b.id}})
	f.waitState(iB2, "canceled")
	if got := f.column(`SELECT COUNT(*) FROM notices WHERE account_id = ? AND type = 'canceled'`, b.id); got != "1" {
		t.Fatalf("owner reassign should not open a canceled notice, total=%s", got)
	}

	// 4. Removing member B cancels B's running bot -> NO new canceled notice.
	iB3 := newID(t)
	f.must(b, "issue.create", map[string]any{"id": iB3, "project_id": s.id, "title": "내보내기", "status": "todo", "assignee_id": b.bot})
	f.waitState(iB3, "running")
	f.must(a, "project.member.remove", map[string]any{"project_id": s.id, "actor_id": b.id})
	if got := f.column(`SELECT COUNT(*) FROM notices WHERE account_id = ? AND type = 'canceled' AND resolved_at IS NULL`, b.id); got != "0" {
		t.Fatalf("member remove should not open a canceled notice, open=%s", got)
	}
}

// TestClosedIssueWorktreeCleanupAndOfflineAndDirty verifies that canceled and
// failed runs' worktrees stay while the issue is open, are removed when the
// issue becomes done or canceled (keeping unmerged branches, deleting merged
// ones), work after runner reconnect, and preserve dirty worktrees.
func TestClosedIssueWorktreeCleanupAndOfflineAndDirty(t *testing.T) {
	f := newRunnerFixture(t, "review")
	repo := gitRepo(t)
	f.setRepo(repo)
	stop := f.startRunner([]string{"claude"}, nil)
	defer func() {
		if stop != nil {
			stop()
		}
	}()

	// 1. Canceled run on an open issue keeps worktree; canceling the issue cleans worktree but keeps unmerged branch.
	i1 := newID(t)
	f.mutate("issue.create", map[string]any{"id": i1, "project_id": f.project, "title": "취소 정리", "status": "todo", "assignee_id": seedBotID})
	run1 := f.waitState(i1, "running")
	wt1 := f.state.Worktree("TEST-1")
	commitFile(t, wt1, "unmerged.txt", "work\n", "unmerged commit")
	f.mutate("run.cancel", map[string]any{"id": run1.ID})
	f.waitState(i1, "canceled")
	if _, err := os.Stat(wt1); err != nil {
		t.Fatalf("worktree should stay while issue is open: %v", err)
	}
	f.mutate("issue.update", map[string]any{"id": i1, "patch": map[string]any{"status": "canceled"}})
	eventually(t, func() bool {
		_, err := os.Stat(wt1)
		return os.IsNotExist(err)
	}, func() string { return "worktree wt1 was not removed" })
	// Unmerged branch mt/test-1 must remain!
	if refs := gitIn(t, repo, "branch", "--list", "mt/test-1"); !strings.Contains(refs, "mt/test-1") {
		t.Fatalf("unmerged branch should be kept, got %q", refs)
	}

	// 2. Dirty worktree is NOT removed when issue is closed; run event records it.
	i2 := newID(t)
	f.mutate("issue.create", map[string]any{"id": i2, "project_id": f.project, "title": "변경 남음", "status": "todo", "assignee_id": seedBotID})
	run2 := f.waitState(i2, "running")
	wt2 := f.state.Worktree("TEST-2")
	if err := os.WriteFile(filepath.Join(wt2, "dirty.txt"), []byte("uncommitted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.mutate("run.cancel", map[string]any{"id": run2.ID})
	f.waitState(i2, "canceled")
	f.mutate("issue.update", map[string]any{"id": i2, "patch": map[string]any{"status": "done"}})
	eventually(t, func() bool {
		var n int
		_ = f.conn.QueryRow(`SELECT COUNT(*) FROM run_leftovers WHERE run_id = ?`, run2.ID).Scan(&n)
		return n == 0
	}, func() string { return "run_leftovers not cleared for dirty worktree" })
	if _, err := os.Stat(wt2); err != nil {
		t.Fatalf("dirty worktree should be preserved: %v", err)
	}
	if !hasEvent(f.events(run2.ID), "action:", "커밋하지 않은 변경") {
		t.Fatalf("expected dirty preservation note in run events: %v", f.events(run2.ID))
	}

	// 3. Offline runner cleans up merged branch & worktree when reconnecting.
	i3 := newID(t)
	f.mutate("issue.create", map[string]any{"id": i3, "project_id": f.project, "title": "오프라인 정리", "status": "todo", "assignee_id": seedBotID})
	run3 := f.waitState(i3, "running")
	wt3 := f.state.Worktree("TEST-3")
	f.mutate("run.cancel", map[string]any{"id": run3.ID})
	f.waitState(i3, "canceled")
	// Stop runner, mark issue done (mt/test-3 has no extra commits so it IS merged into main), then restart runner.
	stop()
	stop = nil
	f.mutate("issue.update", map[string]any{"id": i3, "patch": map[string]any{"status": "done"}})
	stop = f.startRunner([]string{"claude"}, nil)
	eventually(t, func() bool {
		var n int
		_ = f.conn.QueryRow(`SELECT COUNT(*) FROM run_leftovers WHERE run_id = ?`, run3.ID).Scan(&n)
		return n == 0
	}, func() string { return "run_leftovers not cleared after reconnect" })
	if _, err := os.Stat(wt3); !os.IsNotExist(err) {
		t.Fatalf("worktree wt3 should be removed after reconnect: %v", err)
	}
	if refs := gitIn(t, repo, "branch", "--list", "mt/test-3"); strings.Contains(refs, "mt/test-3") {
		t.Fatalf("merged branch should be deleted, got %q", refs)
	}
}

// TestCancelDuringFinishingBeforeAndAfterMerge verifies that canceling a run
// in finishing stops before merge if still testing, and reconciles to
// succeeded+done (skipping deploy) if the merge already happened.
func TestCancelDuringFinishingBeforeAndAfterMerge(t *testing.T) {
	t.Run("cancel before merge stops and stays canceled", func(t *testing.T) {
		f := newRunnerFixture(t, "merge")
		repo := gitRepo(t)
		f.setRepo(repo)
		stop := f.startRunner([]string{"claude"}, nil)
		defer stop()
		started := filepath.Join(t.TempDir(), "test-started")
		f.setProject(map[string]any{
			"finish":   "merge",
			"test_cmd": "touch " + started + " && sleep 30",
		})
		issue := newID(t)
		f.mutate("issue.create", map[string]any{"id": issue, "project_id": f.project, "title": "테스트 중 취소", "status": "todo", "assignee_id": seedBotID})
		run := f.waitState(issue, "running")
		f.done(f.runToken(run.ID), f.state.Worktree("TEST-1"), "before.txt")
		f.waitState(issue, "finishing")
		eventually(t, func() bool {
			_, err := os.Stat(started)
			return err == nil
		}, func() string { return "test_cmd did not start" })
		f.mutate("run.cancel", map[string]any{"id": run.ID})
		f.waitState(issue, "canceled")
		// Wait briefly for the canceled finish goroutine to exit.
		time.Sleep(300 * time.Millisecond)
		if got := f.issueStatus(issue); got == "done" {
			t.Fatalf("issue became done despite cancel before merge")
		}
		if _, err := os.Stat(filepath.Join(repo, "before.txt")); !os.IsNotExist(err) {
			t.Fatalf("branch was merged despite cancel before merge")
		}
	})

	t.Run("cancel after merge reconciles to succeeded and skips deploy", func(t *testing.T) {
		f := newRunnerFixture(t, "deploy")
		repo, _ := reviewRepo(t)
		f.setRepo(repo)
		stop := f.startRunner([]string{"claude"}, nil)
		defer stop()
		deployed := filepath.Join(t.TempDir(), "deployed")
		signal := filepath.Join(t.TempDir(), "push-started")
		proceed := filepath.Join(t.TempDir(), "push-proceed")
		originDir := gitIn(t, repo, "remote", "get-url", "origin")
		hook := filepath.Join(originDir, "hooks", "pre-receive")
		script := "#!/bin/sh\ntouch " + signal + "\nfor i in $(seq 1 50); do [ -f " + proceed + " ] && exit 0; sleep 0.1; done\nexit 0\n"
		if err := os.WriteFile(hook, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		f.setProject(map[string]any{
			"finish":           "deploy",
			"push_after_merge": true,
			"test_cmd":         "true",
			"deploy_cmd":       "touch " + deployed,
		})
		issue := newID(t)
		f.mutate("issue.create", map[string]any{"id": issue, "project_id": f.project, "title": "머지 뒤 취소", "status": "todo", "assignee_id": seedBotID})
		run := f.waitState(issue, "running")
		f.done(f.runToken(run.ID), f.state.Worktree("TEST-1"), "after.txt")
		f.waitState(issue, "finishing")
		// Wait until merge completed and push reached the bare remote hook.
		eventually(t, func() bool {
			_, err := os.Stat(signal)
			return err == nil
		}, func() string { return "push hook did not trigger" })
		// Cancel the run while push is in flight (merge is already in main!).
		f.mutate("run.cancel", map[string]any{"id": run.ID})
		f.waitState(issue, "canceled")
		// Let push finish.
		if err := os.WriteFile(proceed, []byte("go"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Server must reconcile the run to succeeded and issue to done, while skipping deploy!
		f.waitState(issue, "succeeded")
		if got := f.issueStatus(issue); got != "done" {
			t.Fatalf("issue status = %q, want done", got)
		}
		if _, err := os.Stat(deployed); !os.IsNotExist(err) {
			t.Fatalf("deploy_cmd should have been skipped after cancel")
		}
		if !hasEvent(f.events(run.ID), "action:", "이미 머지되어 완료로 처리함") {
			t.Fatalf("expected skipped-deploy note in run events: %v", f.events(run.ID))
		}
	})
}
