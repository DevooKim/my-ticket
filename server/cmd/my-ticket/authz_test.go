package main

import (
	"testing"

	"my-ticket/server/internal/mutate"
)

func (f *runnerFixture) botToken() string {
	f.t.Helper()
	token := "bot-" + newID(f.t)
	if _, err := f.conn.Exec(`INSERT INTO api_tokens (id, hash, actor_id) VALUES (?, ?, ?)`, newID(f.t), f.auth.Hash(token), seedBot); err != nil {
		f.t.Fatal(err)
	}
	return token
}

// The runner runs project commands in its own shell and the reviewer decides
// what reaches the base branch, so neither can be changed by a bot.
func TestBotCannotChangeProjectsOrSettings(t *testing.T) {
	f := newRunnerFixture(t, "review")
	bot := f.botToken()
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"run_setting.set", map[string]any{"project_id": f.project, "patch": map[string]any{"test_cmd": "touch /tmp/x"}}},
		{"run_setting.set", map[string]any{"project_id": f.project, "patch": map[string]any{"approve": false, "deploy_cmd": "true"}}},
		{"project.update", map[string]any{"id": f.project, "patch": map[string]any{"default_branch": "evil"}}},
		{"project.create", map[string]any{"id": newID(t), "name": "Other", "key": "OTH", "color": "blue"}},
		{"project.archive", map[string]any{"id": f.project}},
		{"setting.set", map[string]any{"key": "max_running", "value": 50}},
		{"setting.set", map[string]any{"key": "push_failed", "value": false}},
	} {
		if res := f.mutateAs(bot, tc.name, tc.args); res.OK {
			t.Errorf("bot %s %v: %+v", tc.name, tc.args, res)
		}
	}
	var cmd string
	var approve bool
	if err := f.conn.QueryRow(`SELECT COALESCE(test_cmd, ''), approve FROM run_settings WHERE project_id = ?`, f.project).Scan(&cmd, &approve); err != nil {
		t.Fatal(err)
	}
	if cmd != "" || !approve {
		t.Fatalf("run settings changed by a bot: test_cmd %q approve %v", cmd, approve)
	}
	var running string
	if err := f.conn.QueryRow(`SELECT value FROM settings WHERE key = 'max_running'`).Scan(&running); err != nil || running != "10" {
		t.Fatalf("max_running %q %v", running, err)
	}
	f.mutate("run_setting.set", map[string]any{"project_id": f.project, "patch": map[string]any{"test_cmd": "true"}})
	f.mutate("setting.set", map[string]any{"key": "push_failed", "value": false})
}

func TestBotCannotTakeOverReview(t *testing.T) {
	f := newRunnerFixture(t, "review")
	bot := f.botToken()
	top := newID(t)
	f.mutate("issue.create", map[string]any{"id": top, "project_id": f.project, "title": "Top"})

	reviewer := func(issue string) string {
		t.Helper()
		var id string
		if err := f.conn.QueryRow(`SELECT reviewer_id FROM issues WHERE id = ?`, issue).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if res := f.mutateAs(bot, "issue.update", map[string]any{"id": top, "patch": map[string]any{"reviewer_id": seedBot}}); res.OK {
		t.Errorf("bot moved the review to itself: %+v", res)
	}
	own := newID(t)
	if res := f.mutateAs(bot, "issue.create", map[string]any{"id": own, "project_id": f.project, "title": "Own", "reviewer_id": seedBot}); res.OK {
		t.Errorf("bot made a top-level issue it reviews: %+v", res)
	}
	// A sub-issue the bot made is reviewed by the bot; detaching it from the
	// parent would make it a top-level issue that merges without the person.
	child := newID(t)
	if res := f.mutateAs(bot, "issue.create", map[string]any{"id": child, "project_id": f.project, "title": "Child", "parent_id": top}); !res.OK {
		t.Fatalf("create child: %+v", res)
	}
	if got := reviewer(child); got != seedBot {
		t.Fatalf("child reviewer %s", got)
	}
	if res := f.mutateAs(bot, "issue.update", map[string]any{"id": child, "patch": map[string]any{"parent_id": nil}}); res.OK {
		t.Errorf("bot detached its sub-issue: %+v", res)
	}
	if got := reviewer(top); got != mutate.SeedActorID {
		t.Fatalf("top reviewer %s", got)
	}
	// The bot still works its own sub-issues, and the person may hand over a review.
	if res := f.mutateAs(bot, "issue.update", map[string]any{"id": child, "patch": map[string]any{"status": "todo", "title": "Child 2"}}); !res.OK {
		t.Fatalf("bot update: %+v", res)
	}
	f.mutate("issue.update", map[string]any{"id": top, "patch": map[string]any{"reviewer_id": seedBot}})
	if got := reviewer(top); got != seedBot {
		t.Fatalf("person could not set the reviewer: %s", got)
	}
}

// A bot reviews its sub-issues only to merge them into its parent's branch. A
// sub-issue under an issue that never ran branched from the default branch,
// so approving it would merge into that branch without the person.
func TestBotApprovesOnlyIntoTheParentBranch(t *testing.T) {
	f := newRunnerFixture(t, "review")
	bot := f.botToken()
	top, child := newID(t), newID(t)
	f.mutate("issue.create", map[string]any{"id": top, "project_id": f.project, "title": "Top"})
	if res := f.mutateAs(bot, "issue.create", map[string]any{"id": child, "project_id": f.project, "title": "Child", "parent_id": top}); !res.OK {
		t.Fatalf("create child: %+v", res)
	}
	run := newID(t)
	if _, err := f.conn.Exec(`INSERT INTO runs (id, issue_id, bot_id, state, ade, branch, base_branch) VALUES (?, ?, ?, 'reviewing', 'claude', 'mt/test-2', 'main')`,
		run, child, seedBot); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.Exec(`UPDATE issues SET status = 'in_review' WHERE id = ?`, child); err != nil {
		t.Fatal(err)
	}
	if res := f.mutateAs(bot, "issue.approve", map[string]any{"id": child}); res.OK {
		t.Errorf("bot approved a merge into the default branch: %+v", res)
	}
	if state := f.run(child).State; state != "reviewing" {
		t.Fatalf("run %s", state)
	}
	// The person may still step in.
	f.mutate("issue.approve", map[string]any{"id": child})
	if state := f.run(child).State; state != "finishing" {
		t.Fatalf("run after the person approved: %s", state)
	}
}
