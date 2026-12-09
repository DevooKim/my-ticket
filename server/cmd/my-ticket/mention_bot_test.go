package main

import (
	"strings"
	"testing"
)

// A person who mentions their own bot on a waiting issue starts its run, and the
// comment is in what the bot reads. Nothing else starts one (MY-112).
func TestMentioningOwnBotStartsItsRun(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	newIssue := func(status string) string {
		issue := newID(t)
		f.mutate("issue.create", map[string]any{"id": issue, "project_id": f.project, "title": "답을 달 이슈", "status": status})
		f.issues++
		return issue
	}
	assignee := func(issue string) string {
		var id *string
		if err := f.conn.QueryRowContext(t.Context(), `SELECT assignee_id FROM issues WHERE id = ?`, issue).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if id == nil {
			return ""
		}
		return *id
	}
	comment := func(issue, body string) {
		f.mutate("comment.create", map[string]any{"id": newID(t), "issue_id": issue, "body": body})
	}

	// Plain text, an unknown name, code and a done issue are only comments.
	waiting := newIssue("backlog")
	comment(waiting, "claude-opus 가 아니라 그냥 글")
	comment(waiting, "@nobody 이름이 없다")
	comment(waiting, "`@claude-opus` 코드 안")
	done := newIssue("done")
	comment(done, "@claude-opus 끝난 이슈")
	if assignee(waiting) != "" || assignee(done) != "" {
		t.Fatal("a mention that names no waiting issue's own bot assigned it")
	}

	// A disabled bot is not started.
	f.mutate("bot.update", map[string]any{"id": seedBot, "patch": map[string]any{"enabled": false}})
	comment(waiting, "@claude-opus 꺼져 있다")
	if assignee(waiting) != "" {
		t.Fatal("a disabled bot was assigned")
	}
	f.mutate("bot.update", map[string]any{"id": seedBot, "patch": map[string]any{"enabled": true}})

	comment(waiting, "@claude-opus 이 이슈의 원인을 찾아서 답해줘")
	if assignee(waiting) != seedBot {
		t.Fatal("the mentioned bot was not assigned")
	}
	run := f.waitState(waiting, "running")
	if message := f.terminal(run.Terminal.String).Job.Message; !strings.Contains(message, "원인을 찾아서 답해줘") {
		t.Fatalf("the bot was not told the comment: %q", message)
	}
}
