package steps

import (
	"encoding/json"
	"testing"
)

// The same cases are in web/src/finish-steps.test.ts and the Mac app's
// view.rs, which say the same words (SPEC §10.6).
func TestApprovalLine(t *testing.T) {
	for _, tt := range []struct {
		a    Approval
		want string
	}{
		{Approval{Base: "main"}, "승인하면 main에 머지합니다"},
		{Approval{Base: "main", Deploy: true}, "승인하면 main에 머지하고 배포합니다"},
		{Approval{Base: "main", Push: true, Deploy: true}, "승인하면 main에 머지하고 push한 뒤 배포합니다"},
		{Approval{Base: "trunk", Squash: true}, "승인하면 trunk에 스쿼시 머지합니다"},
		{Approval{PullRequest: true, PRNumber: 18, Squash: true}, "승인하면 PR #18을 스쿼시 머지합니다"},
		{Approval{PullRequest: true, PRNumber: 12, Deploy: true}, "승인하면 PR #12를 머지하고 배포합니다"},
		{Approval{PullRequest: true}, "승인하면 PR을 머지합니다"},
		{Approval{PullRequest: true, PRNumber: 3, Push: true}, "승인하면 PR #3을 머지합니다"},
		{Approval{IntoParent: true, Base: "mt/web-40", Deploy: true}, "승인하면 상위 이슈의 브랜치에 머지합니다"},
		{Approval{Base: "main", BotMerges: true, Deploy: true}, "승인하면 봇이 main에 머지하고 배포합니다"},
		{Approval{PullRequest: true, PRNumber: 7, Test: true}, "승인하면 테스트하고 PR #7을 머지합니다"},
		{Approval{PullRequest: true, PRNumber: 9, Test: true, Deploy: true}, "승인하면 테스트하고 PR #9를 머지한 뒤 배포합니다"},
		{Approval{PullRequest: true, PRNumber: 10}, "승인하면 PR #10을 머지합니다"},
	} {
		if got := tt.a.Line(); got != tt.want {
			t.Errorf("%+v: %q, want %q", tt.a, got, tt.want)
		}
	}
}

func TestSummary(t *testing.T) {
	for _, tt := range []struct {
		approve, github, deploy bool
		want                    string
	}{
		{true, false, false, "승인 후 머지 · 로컬"},
		{false, true, true, "승인 없이 머지 · GitHub PR · 배포"},
		{true, true, false, "승인 후 머지 · GitHub PR"},
		{false, false, true, "승인 없이 머지 · 로컬 · 배포"},
	} {
		if got := Summary(tt.approve, tt.github, tt.deploy); got != tt.want {
			t.Errorf("Summary(%v, %v, %v) = %q, want %q", tt.approve, tt.github, tt.deploy, got, tt.want)
		}
	}
}

// A snapshot names the run, its issue, project, bot and the reader's own run
// settings; numbers come as JSON numbers.
func TestApprovalOfSnapshot(t *testing.T) {
	var rows Rows
	if err := json.Unmarshal([]byte(`{
		"projects": [{"id": "p1", "default_branch": "main", "merge_via": "local", "merge_method": "squash"},
			{"id": "p2", "default_branch": "main", "merge_via": "github", "github_repo": "acme/web", "merge_method": "merge"}],
		"run_settings": [{"project_id": "p1", "approve": true, "deploy_cmd": "make deploy", "push_after_merge": true},
			{"project_id": "p2", "approve": false, "test_cmd": "make test"}],
		"bots": [{"actor_id": "b1", "scope": "commit"}, {"actor_id": "b2", "scope": "deploy"}],
		"issues": [{"id": "i1", "project_id": "p1"}, {"id": "i2", "project_id": "p1", "parent_id": "i1"},
			{"id": "i3", "project_id": "p2"}, {"id": "i4", "project_id": "p2", "parent_id": "i3"}],
		"runs": [{"id": "r1", "issue_id": "i1", "bot_id": "b1", "base_branch": "main"},
			{"id": "r2", "issue_id": "i2", "bot_id": "b1", "base_branch": "mt/web-1"},
			{"id": "r3", "issue_id": "i3", "bot_id": "b1", "base_branch": "main", "pr_number": 18},
			{"id": "r4", "issue_id": "i4", "bot_id": "b2", "base_branch": "main"},
			{"id": "r5", "issue_id": "i1", "bot_id": "b2", "base_branch": "main"},
			{"id": "r6", "issue_id": "i1", "bot_id": "theirs", "base_branch": "main"}]
	}`), &rows); err != nil {
		t.Fatal(err)
	}
	for run, want := range map[string]string{
		"r1": "승인하면 main에 스쿼시 머지하고 push한 뒤 배포합니다",
		"r2": "승인하면 상위 이슈의 브랜치에 머지합니다",
		"r3": "승인하면 테스트하고 PR #18을 머지합니다",
		// A sub-issue whose parent had no branch merges into main through a PR.
		"r4": "승인하면 PR을 머지합니다",
		"r5": "승인하면 봇이 main에 스쿼시 머지하고 push한 뒤 배포합니다",
		"r6": "승인하면 main에 스쿼시 머지합니다",
	} {
		a, ok := ApprovalOf(rows, run)
		if got := a.Line(); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", run, got, ok, want)
		}
	}
	if _, ok := ApprovalOf(rows, "missing"); ok {
		t.Error("a missing run has an approval line")
	}
	if got := ProjectSummary(rows, rows.Projects[1]); got != "승인 없이 머지 · GitHub PR" {
		t.Errorf("summary %q", got)
	}
}
