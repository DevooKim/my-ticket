package main

import (
	"strings"
	"testing"
)

// The new-issue form sends the description in the same issue.create as the bot and the todo status,
// so the bot's first message must already carry it.
func TestFirstMessageCarriesDescriptionGivenAtCreate(t *testing.T) {
	f := newRunnerFixture(t, "merge")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, nil)

	issue := newID(t)
	description := "로그인 실패 안내가 바로 사라짐.\n\n1. 비밀번호를 틀리게 입력\n2. 안내가 1초 뒤에 사라지는지 확인"
	f.mutate("issue.create", map[string]any{
		"id": issue, "project_id": f.project, "title": "Fake issue", "description": description,
		"status": "todo", "assignee_id": seedBot,
	})

	run := f.waitState(issue, "running")
	message := f.terminal(run.Terminal.String).Job.Message
	for _, want := range []string{"TEST-1 Fake issue", description} {
		if !strings.Contains(message, want) {
			t.Errorf("first message lacks %q:\n%s", want, message)
		}
	}
}
