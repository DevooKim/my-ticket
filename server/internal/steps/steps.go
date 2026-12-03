// Package steps says in words what a project's finish steps do (SPEC §8.6,
// §10.6): the one-line summary of a project's run settings and what an
// approval sets off. `mt` and MCP read them from a sync snapshot; the web and
// the Mac app say the same with their own copies of these rules.
package steps

import (
	"fmt"
	"strings"
)

// Approval is what happens when a run waiting for review is approved.
type Approval struct {
	// IntoParent: a sub-issue merging back into its parent's branch.
	IntoParent bool
	// PullRequest merges on GitHub; PRNumber is 0 until the PR is open.
	PullRequest bool
	PRNumber    int64
	Squash      bool
	Base        string
	// BotMerges: a scope `deploy` bot merges a local run by itself.
	BotMerges bool
	// Test: the runner tests first (a run that went on without approval
	// and came to review because its checks failed).
	Test   bool
	Push   bool
	Deploy bool
}

// Line is the sentence next to 승인: "승인하면 main에 머지하고 배포합니다".
func (a Approval) Line() string {
	if a.IntoParent {
		return "승인하면 상위 이슈의 브랜치에 머지합니다"
	}
	merge := "머지"
	if a.Squash {
		merge = "스쿼시 머지"
	}
	var verbs []string
	if a.Test {
		verbs = append(verbs, "테스트")
	}
	switch {
	case a.PullRequest && a.PRNumber > 0:
		verbs = append(verbs, fmt.Sprintf("PR #%d%s %s", a.PRNumber, Object(a.PRNumber), merge))
	case a.PullRequest:
		verbs = append(verbs, "PR을 "+merge)
	default:
		verbs = append(verbs, cmpOr(a.Base, "기본 브랜치")+"에 "+merge)
	}
	if a.Push && !a.PullRequest {
		verbs = append(verbs, "push")
	}
	if a.Deploy {
		verbs = append(verbs, "배포")
	}
	who := ""
	if a.BotMerges {
		who = "봇이 "
	}
	return "승인하면 " + who + chain(verbs)
}

// chain joins steps in order: "머지합니다", "머지하고 배포합니다",
// "머지하고 push한 뒤 배포합니다".
func chain(verbs []string) string {
	var out strings.Builder
	for i, verb := range verbs {
		out.WriteString(verb)
		switch {
		case i == len(verbs)-1:
			out.WriteString("합니다")
		case i == len(verbs)-2 && len(verbs) > 2:
			out.WriteString("한 뒤 ")
		default:
			out.WriteString("하고 ")
		}
	}
	return out.String()
}

// Object is the object particle after a number as Korean reads it: 을 after
// a final consonant (일, 삼, 육, 칠, 팔, 영, 십, 백), 를 after a vowel (이, 사, 오, 구).
func Object(n int64) string {
	switch n % 10 {
	case 2, 4, 5, 9:
		return "를"
	}
	return "을"
}

// Summary is a project's one line in the lists (SPEC §10.2): whether it
// waits for approval, how it merges and whether it deploys.
func Summary(approve, github, deploy bool) string {
	parts := []string{"승인 없이 머지"}
	if approve {
		parts[0] = "승인 후 머지"
	}
	if github {
		parts = append(parts, "GitHub PR")
	} else {
		parts = append(parts, "로컬")
	}
	if deploy {
		parts = append(parts, "배포")
	}
	return strings.Join(parts, " · ")
}

func cmpOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// Rows are the parts of a sync snapshot (SPEC §7.2) these words come from.
type Rows struct {
	Projects    []map[string]any `json:"projects"`
	RunSettings []map[string]any `json:"run_settings"`
	Bots        []map[string]any `json:"bots"`
	Issues      []map[string]any `json:"issues"`
	Runs        []map[string]any `json:"runs"`
}

func find(rows []map[string]any, key string, value any) map[string]any {
	if value == nil {
		return nil
	}
	for _, r := range rows {
		if r[key] == value && r["deleted_at"] == nil {
			return r
		}
	}
	return nil
}

func text(row map[string]any, key string) string {
	s, _ := row[key].(string)
	return strings.TrimSpace(s)
}

// Settings are the account's own run settings for a project: its row, or
// the defaults (approval, no commands, no push).
type Settings struct {
	Approve bool
	Test    string
	Deploy  string
	Push    bool
}

// SettingsOf reads the account's run settings for a project from the
// snapshot, which holds only the account's own rows (SPEC §7.6).
func SettingsOf(rows Rows, project any) Settings {
	s := Settings{Approve: true}
	row := find(rows.RunSettings, "project_id", project)
	if row == nil {
		return s
	}
	if approve, ok := row["approve"].(bool); ok {
		s.Approve = approve
	}
	s.Test, s.Deploy = text(row, "test_cmd"), text(row, "deploy_cmd")
	s.Push = row["push_after_merge"] == true
	return s
}

// ProjectSummary is Summary for a project of the snapshot.
func ProjectSummary(rows Rows, project map[string]any) string {
	s := SettingsOf(rows, project["id"])
	return Summary(s.Approve, pullRequests(project), s.Deploy != "")
}

func pullRequests(project map[string]any) bool {
	return project["merge_via"] == "github" && text(project, "github_repo") != ""
}

// ApprovalOf says what approving a run of the snapshot does. The run
// settings are the bot owner's, which the snapshot has when the reader owns
// the bot, as the reviewer of a bot's issue does; for another's bot only the
// merge is told.
func ApprovalOf(rows Rows, runID any) (Approval, bool) {
	run := find(rows.Runs, "id", runID)
	if run == nil {
		return Approval{}, false
	}
	issue := find(rows.Issues, "id", run["issue_id"])
	if issue == nil {
		return Approval{}, false
	}
	project := find(rows.Projects, "id", issue["project_id"])
	if project == nil {
		return Approval{}, false
	}
	base := text(run, "base_branch")
	a := Approval{Base: cmpOr(base, text(project, "default_branch")), Squash: project["merge_method"] == "squash"}
	if issue["parent_id"] != nil && base != "" && base != text(project, "default_branch") {
		a.IntoParent = true
		return a, true
	}
	a.PullRequest = pullRequests(project)
	if n, ok := run["pr_number"].(float64); ok {
		a.PRNumber = int64(n)
	}
	bot := find(rows.Bots, "actor_id", run["bot_id"])
	if bot == nil {
		return a, true
	}
	s := SettingsOf(rows, project["id"])
	deployBot := bot["scope"] == "deploy"
	a.BotMerges = deployBot && !a.PullRequest
	a.Test = !s.Approve && !deployBot && s.Test != ""
	a.Push = s.Push
	a.Deploy = s.Deploy != ""
	return a, true
}
