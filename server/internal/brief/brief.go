// Package brief holds what an agent is told: the first message, `mt context`
// and `mt skill` (SPEC §8.7). It is the same for every ADE; only the command
// that starts the ADE differs.
package brief

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Issue is an issue as an agent sees it.
type Issue struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
}

type Comment struct {
	Author string `json:"author"`
	Body   string `json:"body"`
}

// Brief is everything an agent needs to start or resume its run.
type Brief struct {
	Issue    Issue     `json:"issue"`
	Comments []Comment `json:"comments"`
	Parent   *Issue    `json:"parent,omitempty"`
	// Siblings are the parent's other children; only `mt context` shows them.
	Siblings     []Issue `json:"siblings"`
	Bot          string  `json:"bot"`
	Role         string  `json:"role"`
	Scope        string  `json:"scope"`
	Instructions string  `json:"instructions"`
	// Finish is the project's finish mode: review, merge or deploy.
	Finish  string `json:"finish"`
	Attempt int64  `json:"attempt"`
	// Previous is the attempt before this one, if any.
	Previous *Attempt `json:"previous,omitempty"`
	// Feedback is the reviewer's change request that started this attempt.
	Feedback string `json:"feedback,omitempty"`
	// The project's commands and push rule (SPEC §8.6). The runner runs them
	// for a scope `commit` bot; a scope `deploy` bot runs them itself.
	TestCmd   string `json:"test_cmd,omitempty"`
	DeployCmd string `json:"deploy_cmd,omitempty"`
	Push      bool   `json:"push_after_merge"`
	// Where a scope `deploy` bot merges: its branch into Base, in Repo.
	Branch string `json:"branch,omitempty"`
	Base   string `json:"base_branch,omitempty"`
	Repo   string `json:"repo,omitempty"`
	// Approved is set once the reviewer approved a scope `deploy` bot's run.
	Approved bool `json:"approved,omitempty"`
}

// Attempt is how an earlier run of the same issue ended.
type Attempt struct {
	Attempt int64  `json:"attempt"`
	State   string `json:"state"`
	Summary string `json:"summary,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Nudge is sent once when an agent stops without mt done or mt ask (SPEC §8.3).
const Nudge = "끝났으면 `mt done`, 막혔으면 `mt ask`"

// Answer is how a person's answer is typed into the agent's terminal.
func Answer(body string) string { return "답: " + strings.TrimSpace(body) }

// Approval is how an approval is typed into a scope `deploy` bot's terminal.
func Approval(b Brief) string {
	return "승인됨. " + steps(b) + " `mt done --summary`를 다시 부른다."
}

// Rework is how a change request is typed into a terminal that is still open.
func Rework(feedback string) string {
	return "수정 요청: " + strings.TrimSpace(feedback) + "\n고친 뒤 커밋하고 `mt done --summary`를 다시 부른다."
}

// parentLimit keeps the parent summary short; `mt context` has room for the rest.
const parentLimit = 600

var statusNames = map[string]string{
	"backlog": "백로그", "todo": "할 일", "in_progress": "진행 중",
	"in_review": "확인 필요", "done": "완료", "canceled": "취소",
}

func statusName(status string) string {
	if name, ok := statusNames[status]; ok {
		return name
	}
	return status
}

// FirstMessage is the prompt the runner starts an agent with. Its first line
// is "<KEY> <title>": an ADE never reads it as a flag, and the Herdr adapter
// looks for that line on screen before resending.
func FirstMessage(b Brief) string { return b.render(false) }

// Context is what `mt context` prints: the first message plus sibling issues.
func Context(b Brief) string { return b.render(true) }

func (b Brief) render(full bool) string {
	var out strings.Builder
	out.WriteString(b.Issue.Key + " " + oneLine(b.Issue.Title) + "\n")
	if desc := strings.TrimSpace(b.Issue.Description); desc != "" {
		out.WriteString("\n" + desc + "\n")
	}
	if len(b.Comments) > 0 {
		out.WriteString("\n## 댓글\n")
		for _, c := range b.Comments {
			out.WriteString("- " + c.Author + ": " + indent(strings.TrimSpace(c.Body)) + "\n")
		}
	}
	if p := b.Previous; p != nil {
		out.WriteString(fmt.Sprintf("\n## 지난 시도 (시도 %d)\n", p.Attempt))
		switch {
		case p.Error != "":
			out.WriteString("실패: " + indent(strings.TrimSpace(p.Error)) + "\n")
		case p.Summary != "":
			out.WriteString(strings.TrimSpace(p.Summary) + "\n")
		default:
			out.WriteString("요약 없음\n")
		}
	}
	if feedback := strings.TrimSpace(b.Feedback); feedback != "" {
		out.WriteString("\n## 수정 요청\n" + feedback + "\n이 워크트리의 브랜치에서 이어서 고친다.\n")
	}
	if b.Parent != nil {
		out.WriteString("\n## 부모 이슈\n")
		out.WriteString(line(*b.Parent) + "\n")
		desc := strings.TrimSpace(b.Parent.Description)
		if !full {
			desc = clip(desc, parentLimit)
		}
		if desc != "" {
			out.WriteString(desc + "\n")
		}
	}
	if full && len(b.Siblings) > 0 {
		out.WriteString("\n## 형제 이슈\n")
		for _, s := range b.Siblings {
			out.WriteString("- " + line(s) + "\n")
		}
	}
	if text := strings.TrimSpace(b.Instructions); text != "" {
		out.WriteString("\n## 봇 지시문\n" + text + "\n")
	}
	out.WriteString("\n## 어디까지\n" + reach(b) + "\n")
	if b.Scope == "deploy" {
		out.WriteString("\n## 머지와 명령\n")
		for _, item := range commands(b) {
			out.WriteString("- " + item + "\n")
		}
	}
	out.WriteString("\n## 규칙\n")
	for _, rule := range Rules(b) {
		out.WriteString("- " + rule + "\n")
	}
	return strings.TrimRight(out.String(), "\n")
}

// reach says where the agent's part ends (SPEC §8.6).
func reach(b Brief) string {
	if b.Scope == "deploy" {
		switch {
		case b.Finish == "merge" || b.Finish == "deploy":
			return "구현하고 커밋한 뒤 " + steps(b) + " `mt done`을 부른다."
		case b.Approved:
			return "확인자가 승인했다. " + steps(b) + " `mt done`을 부른다."
		}
		return "구현하고 커밋한 뒤 `mt done`을 부른다. 확인자가 승인하면 이 터미널에 \"승인됨\"이 들어온다. 그때 " +
			steps(b) + " `mt done`을 다시 부른다."
	}
	switch b.Finish {
	case "merge":
		return "구현하고 커밋한 뒤 `mt done`을 부른다. 테스트와 머지는 러너가 한다."
	case "deploy":
		return "구현하고 커밋한 뒤 `mt done`을 부른다. 테스트, 머지, 배포는 러너가 한다."
	}
	return "구현하고 커밋한 뒤 `mt done`을 부른다. 사람이 확인하고 승인하면 러너가 머지한다."
}

// Deploys reports whether a scope `deploy` bot deploys: always in a deploy
// project, never in a merge project, and in a review project only when the
// project has a deploy command.
func Deploys(b Brief) bool {
	return b.Finish == "deploy" || (b.Finish == "review" && strings.TrimSpace(b.DeployCmd) != "")
}

// steps are what a scope `deploy` bot does after its implementation, in the
// order the runner would do them for a scope `commit` bot.
func steps(b Brief) string {
	parts := []string{"테스트하고", "머지하고"}
	if b.Push {
		parts = append(parts, "push하고")
	}
	if Deploys(b) {
		parts = append(parts, "배포하고")
	}
	parts[len(parts)-1] = strings.TrimSuffix(parts[len(parts)-1], "하고") + "한 뒤"
	return strings.Join(parts, " ")
}

// commands tell a scope `deploy` bot how to merge and which commands to run.
func commands(b Brief) []string {
	base := orDefault(b.Base, "기준")
	merge := "머지: `" + base + "` 브랜치가 체크아웃된 곳에서 `git merge --no-ff " + orDefault(b.Branch, "<이 브랜치>") + "`."
	if b.Repo != "" {
		merge += " 저장소는 `" + b.Repo + "`."
	}
	items := []string{merge}
	if cmd := strings.TrimSpace(b.TestCmd); cmd != "" {
		items = append(items, "테스트 명령: `"+cmd+"`. 머지하기 전에 이 워크트리에서 돌린다. 실패하면 머지하지 않는다.")
	}
	switch {
	case !Deploys(b):
		items = append(items, "배포하지 않는다.")
	case strings.TrimSpace(b.DeployCmd) != "":
		items = append(items, "배포 명령: `"+strings.TrimSpace(b.DeployCmd)+"`. 머지한 곳에서 돌린다.")
	}
	if b.Push {
		items = append(items, "머지한 뒤 `"+base+"` 브랜치를 push한다.")
	} else {
		items = append(items, "push하지 않는다.")
	}
	return append(items, "워크트리와 브랜치는 지우지 않는다. 머지를 확인한 뒤 러너가 지운다.")
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// Rules are the fixed rules of SPEC §8.7.
func Rules(b Brief) []string {
	first := "이 워크트리 안에서만 작업한다. push하지 않는다."
	if b.Scope == "deploy" {
		// The merge and the push are spelled out under 머지와 명령.
		first = "구현은 이 워크트리 안에서 한다."
	}
	rules := []string{
		first,
		"먼저 `mt skill`을 읽는다. 진행은 `mt log`로 남긴다.",
		"정해야 할 것이 있으면 추측하지 말고 `mt ask`로 묻고 턴을 끝낸다.",
		"끝나면 커밋하고 `mt done --summary`를 부른다.",
		"요약, 질문, 기록은 짧게 쓴다. \"썸네일 320px로 변경. 테스트 통과\"처럼 쓰고 설명조 문장을 늘어놓지 않는다.",
	}
	if b.Role != "orchestrator" {
		rules = append(rules, "다른 에이전트를 띄우지 않는다.")
	}
	return rules
}

func line(i Issue) string {
	return i.Key + " " + oneLine(i.Title) + " [" + statusName(i.Status) + "]"
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// indent keeps a multi-line comment inside its list item.
func indent(s string) string { return strings.ReplaceAll(s, "\n", "\n  ") }

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:n])) + " …"
}

// Skill is the agent manual `mt skill` prints.
const Skill = `# mt 사용 설명서 (에이전트용)

봇 실행의 워크트리 안에서 쓴다. mt는 현재 폴더가 속한 워크트리로 실행을 찾는다.
환경 변수나 로그인은 필요 없다.

## 명령

mt context
  이슈, 댓글, 부모와 형제 이슈, 봇 지시문, 규칙을 다시 본다.

mt log thought "글"
mt log action "글"
  실행 기록을 남긴다. thought는 판단, action은 한 일이다. 남긴 순서대로 쌓인다.

mt ask "질문"
  질문을 남기고 바로 돌아온다. 실행은 답변 대기가 된다.
  묻고 나면 턴을 끝내고 기다린다. 답은 이 터미널에 "답: …"으로 들어온다.

mt done --summary "요약"
  내 몫이 끝났다. 커밋하지 않은 변경이 있으면 거절된다. 커밋한 뒤 다시 부른다.

mt fail "이유"
  더 진행할 수 없을 때 실패로 끝낸다. 터미널은 닫힌다.

mt skill
  이 설명서.

## 흐름

1. mt context로 할 일을 확인한다.
2. 진행은 mt log로 짧게 남긴다.
3. 정해야 할 것이 있으면 추측하지 말고 mt ask로 묻고 턴을 끝낸다.
4. 끝나면 커밋하고 mt done --summary를 부른다.
5. 확인자가 수정 요청을 하면 이 터미널에 "수정 요청: …"으로 들어온다. 같은 브랜치에서
   고치고 커밋한 뒤 mt done --summary를 다시 부른다.
6. 배포까지 수행하는 봇은 첫 메시지의 "어디까지"와 "머지와 명령"대로 테스트, 머지, 배포를
   직접 한다. 승인이 필요한 프로젝트에서는 "승인됨"이 들어온 뒤에 한다.

mt done도 질문도 없이 멈추면 러너가 한 번 "` + Nudge + `"라고 알려 준다.
그 뒤에도 그대로 멈추면 실행은 실패로 끝난다.

## 쓰는 법

요약, 질문, 기록은 짧게 쓴다. 설명조 문장을 늘어놓지 않는다.

  mt log action "썸네일 320px로 변경. 테스트 통과"
  mt ask "목록 정렬 기준: 생성일 또는 우선순위?"
  mt done --summary "썸네일 320px로 변경. 테스트 통과"
`
