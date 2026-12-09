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
	// Author wrote the issue; Editors are the others who changed its
	// description since, latest last (SPEC §8.7). The issue's text is the
	// bot's instruction, so the bot is told whose it is.
	Author  *Person  `json:"author,omitempty"`
	Editors []Person `json:"editors,omitempty"`
	// Run is how a sub-issue's latest run stands, for the bot that reviews it.
	Run *IssueRun `json:"run,omitempty"`
}

// Person is who wrote something an agent reads: a person by name and login,
// a bot by its name.
type Person struct {
	Name  string `json:"name"`
	Login string `json:"login,omitempty"`
	Bot   bool   `json:"bot,omitempty"`
}

// String is "민지 (@minji)", or "orchestrator (봇)" for a bot. An account
// that has no login yet goes by its name alone.
func (p Person) String() string {
	switch {
	case p.Bot:
		return p.Name + " (봇)"
	case p.Login != "":
		return p.Name + " (@" + p.Login + ")"
	}
	return p.Name
}

// byline is the line under an issue's first line: who wrote it, and who
// else changed its description.
func (i Issue) byline() string {
	if i.Author == nil {
		return ""
	}
	text := "작성: " + i.Author.String()
	if len(i.Editors) > 0 {
		names := make([]string, len(i.Editors))
		for n, editor := range i.Editors {
			names[n] = editor.String()
		}
		text += " · 설명 고침: " + strings.Join(names, ", ")
	}
	return text
}

// IssueRun is the latest run of a sub-issue: its state, what it reported,
// and the question it waits on, if any.
type IssueRun struct {
	State    string `json:"state"`
	Summary  string `json:"summary,omitempty"`
	Error    string `json:"error,omitempty"`
	Question string `json:"question,omitempty"`
}

type Comment struct {
	Author string `json:"author"`
	Login  string `json:"login,omitempty"`
	Bot    bool   `json:"bot,omitempty"`
	Body   string `json:"body"`
}

// Brief is everything an agent needs to start or resume its run.
type Brief struct {
	Issue    Issue     `json:"issue"`
	Comments []Comment `json:"comments"`
	Parent   *Issue    `json:"parent,omitempty"`
	// Siblings are the parent's other children; only `mt context` shows them.
	Siblings []Issue `json:"siblings"`
	// Children are the issue's own sub-issues, for the bot that split it.
	Children     []Issue `json:"children"`
	Bot          string  `json:"bot"`
	Role         string  `json:"role"`
	Scope        string  `json:"scope"`
	Instructions string  `json:"instructions"`
	// ProjectInstructions is what the project owner tells every bot in the project.
	ProjectInstructions string `json:"project_instructions,omitempty"`
	// SkipApproval is set when the bot owner's run settings go on without
	// an approval (SPEC §8.6). Its zero value waits for the reviewer, so a
	// brief that misses it never merges unreviewed work.
	SkipApproval bool `json:"skip_approval,omitempty"`
	// Finish is the finish mode as runners before 0.4.0 read it: review,
	// merge or deploy, made from SkipApproval and DeployCmd (FinishMode).
	Finish  string `json:"finish"`
	Attempt int64  `json:"attempt"`
	// Previous is the attempt before this one, if any.
	Previous *Attempt `json:"previous,omitempty"`
	// CodeMissing is set when a previous attempt existed but its branch could
	// not be carried over to this machine, so the run starts fresh from Base.
	CodeMissing bool `json:"code_missing,omitempty"`
	// Feedback is the reviewer's change request that started this attempt.
	Feedback string `json:"feedback,omitempty"`
	// The project's commands and push rule (SPEC §8.6). The runner runs them
	// for a scope `commit` bot; a scope `deploy` bot runs them itself.
	TestCmd   string `json:"test_cmd,omitempty"`
	DeployCmd string `json:"deploy_cmd,omitempty"`
	Push      bool   `json:"push_after_merge"`
	// Squash is set when the project merges with `squash` (SPEC §8.8): a
	// local merge then makes one commit named after the issue.
	Squash bool `json:"squash,omitempty"`
	// Where a scope `deploy` bot merges: its branch into Base, in Repo.
	Branch string `json:"branch,omitempty"`
	Base   string `json:"base_branch,omitempty"`
	Repo   string `json:"repo,omitempty"`
	// Approved is set once the reviewer approved a scope `deploy` bot's run.
	Approved bool `json:"approved,omitempty"`
	// IntoParent is set when the run's branch grew from the parent issue's
	// branch: it is merged back there and nothing else (SPEC §9).
	IntoParent bool `json:"into_parent,omitempty"`
	// PullRequest is set for a top-level issue of a project that merges on
	// GitHub (SPEC §8.8): the work goes out as a pull request on GithubRepo,
	// not as a local merge. Sub-issues still merge locally into their parent.
	PullRequest bool   `json:"pull_request,omitempty"`
	GithubRepo  string `json:"github_repo,omitempty"`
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

// News of a sub-issue is typed into the terminal of the bot that reviews it
// (SPEC §9). Each line names the command that handles it.

// NewsReview says a sub-issue called mt done and waits for its reviewer.
func NewsReview(key, branch, summary string) string {
	text := "하위 이슈 " + key + " 확인 필요: " + strings.TrimSpace(summary)
	if branch != "" {
		text += "\n브랜치 `" + branch + "`."
	}
	return text + "\n승인은 `mt approve " + key + "`, 수정 요청은 `mt rework " + key + " \"의견\"`."
}

// NewsFailed says a sub-issue's run failed.
func NewsFailed(key, reason string) string {
	return "하위 이슈 " + key + " 실패: " + strings.TrimSpace(reason) +
		"\n다시 맡기려면 `mt issue update " + key + " --status canceled`로 닫고 새 하위 이슈를 만든다. 정할 수 없으면 `mt ask`로 사람에게 묻는다."
}

// NewsQuestion relays a sub-issue's mt ask.
func NewsQuestion(key, question string) string {
	return "하위 이슈 " + key + " 질문: " + strings.TrimSpace(question) +
		"\n답은 `mt answer " + key + " \"답\"`. 답할 수 없으면 `mt ask`로 사람에게 묻는다."
}

// NewsDialog says a sub-issue's terminal waits on a dialog that only a
// person can answer there.
func NewsDialog(key, body string) string {
	const wait = "터미널에서 확인 필요"
	text := "하위 이슈 " + key + " " + wait
	if body = strings.TrimSpace(body); body != "" && body != wait {
		text += ": " + body
	}
	return text + "\n사람이 그 터미널에서 답해야 한다. `mt ask`로 사람에게 알린다."
}

// A person may step in on a sub-issue the bot reviews. Each line says what
// was done, so the bot does not repeat it from an older picture.

// NewsApproved says a person approved a sub-issue.
func NewsApproved(key string) string {
	return "하위 이슈 " + key + ": 사람이 승인했다. 러너가 상위 이슈의 브랜치에 머지한다. 다시 승인하지 않는다."
}

// NewsReworked says a person sent a sub-issue back.
func NewsReworked(key, feedback string) string {
	return "하위 이슈 " + key + ": 사람이 수정 요청을 했다. 의견: " + strings.TrimSpace(feedback) +
		"\n다시 만들면 확인 필요 소식이 온다. 같은 의견으로 `mt rework`를 다시 부르지 않는다."
}

// NewsRetried says a person ran a failed sub-issue again.
func NewsRetried(key string) string {
	return "하위 이슈 " + key + ": 사람이 재실행했다. 닫고 새로 만들지 않는다. 끝나면 소식이 온다."
}

// NewsAnswered says a person answered a sub-issue's question.
func NewsAnswered(key, answer string) string {
	return "하위 이슈 " + key + ": 사람이 질문에 답했다. 답: " + strings.TrimSpace(answer) + "\n`mt answer`를 부르지 않는다."
}

// NewsCanceled says a person canceled a sub-issue's run.
func NewsCanceled(key string) string {
	return "하위 이슈 " + key + ": 사람이 실행을 취소했다. 새 실행은 만들어지지 않는다. 다시 맡기려면 사람에게 `mt ask`로 묻는다."
}

// NewsReassigned says a person changed a sub-issue's assignee.
func NewsReassigned(key, assignee string, started bool) string {
	text := "하위 이슈 " + key + ": 사람이 담당을 " + assignee + "(으)로 바꿨다."
	if started {
		return text + " 새 실행이 시작되고 끝나면 소식이 온다."
	}
	return text
}

// NewsStalled tells the bot that none of its open sub-issues moves by
// itself, so no news will come: lines say why, one sub-issue each.
func NewsStalled(lines []string) string {
	return "하위 이슈가 스스로 진행되지 않는다. 이대로는 소식이 오지 않는다.\n" + strings.Join(lines, "\n") +
		"\n처리할 수 있으면 처리한다. 봇에게 맡기려면 `mt issue update KEY --assign 봇 --status todo`." +
		" 사람이 할 일이면 `mt ask`로 알린다. 그대로 턴을 끝내면 사람에게 질문으로 올라간다."
}

// Stalled is the question the person gets when the bot stopped again
// without changing anything about the sub-issues it was told of.
func Stalled(lines []string) string {
	return "진행할 수 없는 하위 이슈:\n" + strings.Join(lines, "\n")
}

// NewsAllDone wakes the bot once its last open sub-issue is closed.
const NewsAllDone = "하위 이슈가 모두 끝났다. 전체를 점검하고 `mt done --summary`를 부른다."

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
	if by := b.Issue.byline(); by != "" {
		out.WriteString(by + "\n")
	}
	if desc := strings.TrimSpace(b.Issue.Description); desc != "" {
		out.WriteString("\n" + desc + "\n")
	}
	if len(b.Comments) > 0 {
		out.WriteString("\n## 댓글\n")
		for _, c := range b.Comments {
			author := Person{Name: c.Author, Login: c.Login, Bot: c.Bot}
			out.WriteString("- " + author.String() + ": " + indent(strings.TrimSpace(c.Body)) + "\n")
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
		if b.CodeMissing {
			out.WriteString("이전 시도의 코드가 이 기기로 넘어오지 않아 기준 브랜치에서 새로 시작한다.\n")
		}
	}
	if feedback := strings.TrimSpace(b.Feedback); feedback != "" {
		out.WriteString("\n## 수정 요청\n" + feedback + "\n이 워크트리의 브랜치에서 이어서 고친다.\n")
	}
	if b.Parent != nil {
		out.WriteString("\n## 부모 이슈\n")
		out.WriteString(line(*b.Parent) + "\n")
		if by := b.Parent.byline(); by != "" {
			out.WriteString(by + "\n")
		}
		desc := strings.TrimSpace(b.Parent.Description)
		if !full {
			desc = clip(desc, parentLimit)
		}
		if desc != "" {
			out.WriteString(desc + "\n")
		}
	}
	if len(b.Children) > 0 {
		out.WriteString("\n## 하위 이슈\n")
		if b.Role == "orchestrator" && b.Previous != nil {
			// The news went to the ended attempt, or nowhere while none was open.
			out.WriteString("지난 시도 뒤의 하위 이슈 소식은 이 터미널에 오지 않았다. 아래 상태를 보고 이어서 한다.\n")
		}
		for _, c := range b.Children {
			out.WriteString("- " + line(c))
			if c.Run != nil {
				out.WriteString(childRun(c.Key, *c.Run))
			}
			out.WriteString("\n")
		}
	}
	if full && len(b.Siblings) > 0 {
		out.WriteString("\n## 형제 이슈\n")
		for _, s := range b.Siblings {
			out.WriteString("- " + line(s) + "\n")
		}
	}
	if text := strings.TrimSpace(b.ProjectInstructions); text != "" {
		out.WriteString("\n## 프로젝트 지침\n" + text + "\n")
	}
	if text := strings.TrimSpace(b.Instructions); text != "" {
		out.WriteString("\n## 봇 지시문\n" + text + "\n")
	}
	out.WriteString("\n## 어디까지\n" + reach(b) + "\n")
	if b.mergesItself() {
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

// reach says where the agent's part ends (SPEC §8.6, §9).
func reach(b Brief) string {
	if b.IntoParent {
		return "구현하고 커밋한 뒤 `mt done`을 부른다. 확인자가 승인하면 러너가 상위 이슈의 브랜치에 머지한다."
	}
	if b.PullRequest {
		start := "구현하고 커밋한 뒤 `mt done`을 부른다. 러너가 브랜치를 push하고 PR을 연다. "
		if b.Scope == "deploy" {
			start = "구현하고 커밋한 뒤 브랜치를 push하고 PR을 연 다음 `mt done`을 부른다. "
		}
		return start + pullRequestEnd(b)
	}
	if b.Scope == "deploy" {
		switch {
		case b.SkipApproval:
			return "구현하고 커밋한 뒤 " + steps(b) + " `mt done`을 부른다."
		case b.Approved:
			return "확인자가 승인했다. " + steps(b) + " `mt done`을 부른다."
		}
		return "구현하고 커밋한 뒤 `mt done`을 부른다. 확인자가 승인하면 이 터미널에 \"승인됨\"이 들어온다. 그때 " +
			steps(b) + " `mt done`을 다시 부른다."
	}
	start := "구현하고 커밋한 뒤 `mt done`을 부른다. "
	if b.Role == "orchestrator" {
		start = "하위 이슈로 나눠 맡기고 결과를 확인한다. 하위 이슈가 모두 완료되면 전체를 점검하고 `mt done`을 부른다. "
	}
	switch {
	case b.SkipApproval && Deploys(b):
		return start + "테스트, 머지, 배포는 러너가 한다."
	case b.SkipApproval:
		return start + "테스트와 머지는 러너가 한다."
	case Deploys(b):
		return start + "사람이 확인하고 승인하면 러너가 머지하고 배포한다."
	}
	return start + "사람이 확인하고 승인하면 러너가 머지한다."
}

// pullRequestEnd says who merges a pull request and when: always the runner,
// with gh (SPEC §8.8).
func pullRequestEnd(b Brief) string {
	merge := "러너가 PR을 머지한다."
	if Deploys(b) {
		merge = "러너가 PR을 머지하고 배포한다."
	}
	if !b.SkipApproval {
		return "사람이 확인하고 승인하면 " + merge
	}
	if b.Scope != "deploy" && strings.TrimSpace(b.TestCmd) != "" {
		merge = "러너가 테스트한 뒤 PR을 머지한다."
		if Deploys(b) {
			merge = "러너가 테스트한 뒤 PR을 머지하고 배포한다."
		}
	}
	return "CI가 통과하면(CI가 없으면 바로) " + merge
}

// mergesItself reports whether the bot runs the finish steps itself: a scope
// `deploy` bot does, except on a sub-issue, which only goes back into its
// parent's branch.
func (b Brief) mergesItself() bool { return b.Scope == "deploy" && !b.IntoParent }

// Deploys reports whether the finish steps deploy: when the bot owner set a
// deploy command (SPEC §8.6).
func Deploys(b Brief) bool { return strings.TrimSpace(b.DeployCmd) != "" }

// FinishMode is the finish mode a runner before 0.4.0 reads: it waits for
// approval as review, and otherwise deploys only with a deploy command.
func FinishMode(skipApproval bool, deployCmd string) string {
	switch {
	case !skipApproval:
		return "review"
	case strings.TrimSpace(deployCmd) != "":
		return "deploy"
	}
	return "merge"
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

// pullRequestCommands tell a scope `deploy` bot how to hand its branch to GitHub.
func pullRequestCommands(b Brief) []string {
	branch := orDefault(b.Branch, "<이 브랜치>")
	items := []string{
		"push: `git push origin " + branch + "`. 이 브랜치만 push한다.",
		"PR: `gh pr create --repo " + b.GithubRepo + " --base " + orDefault(b.Base, "<기준 브랜치>") + " --head " + branch +
			" --title \"<이슈 번호> <제목>\"`. 본문은 요약으로 쓰고 서버 주소나 개인 경로는 넣지 않는다.",
	}
	if cmd := strings.TrimSpace(b.TestCmd); cmd != "" {
		items = append(items, "테스트 명령: `"+cmd+"`. PR을 열기 전에 이 워크트리에서 돌린다. 실패하면 PR을 열지 않는다.")
	}
	return append(items, "머지하지 않고 배포하지 않는다. 워크트리와 브랜치는 지우지 않는다. 러너가 이 브랜치의 PR을 찾아 기록한다.")
}

// commands tell a scope `deploy` bot how to merge and which commands to run.
func commands(b Brief) []string {
	if b.PullRequest {
		return pullRequestCommands(b)
	}
	base := orDefault(b.Base, "기준")
	branch := orDefault(b.Branch, "<이 브랜치>")
	merge := "머지: `" + base + "` 브랜치가 체크아웃된 곳에서 `git merge --no-ff " + branch + "`."
	if b.Squash {
		merge = "머지: `" + base + "` 브랜치가 체크아웃된 곳에서 `git merge --squash " + branch + "` 뒤 `git commit -m \"" +
			b.Issue.Key + " " + oneLine(b.Issue.Title) + "\"`. 커밋 하나로 합친다."
	}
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

// Rules are the fixed rules of SPEC §8.7 and, for an orchestrator, §9.
func Rules(b Brief) []string {
	first := "이 워크트리 안에서만 작업한다. push하지 않는다."
	if b.mergesItself() {
		// The merge and the push are spelled out under 머지와 명령.
		first = "구현은 이 워크트리 안에서 한다."
	}
	orchestrator := b.Role == "orchestrator"
	if orchestrator {
		first = "코드를 직접 고치지 않는다. 고칠 것이 있으면 하위 이슈를 만들거나 `mt rework`로 돌려보낸다."
		if !b.mergesItself() {
			first += " push하지 않는다."
		}
	}
	rules := []string{first, "먼저 `mt skill`을 읽는다. 진행은 `mt log`로 남긴다."}
	if orchestrator {
		rules = append(rules,
			"하위 이슈의 설명을 작업 지시서로 쓴다. 순서가 필요하면 `--blocked-by`를 건다.",
			"하위 이슈를 다 만들었으면 턴을 끝낸다. 하위 이슈의 소식은 이 터미널에 들어온다.")
	}
	rules = append(rules, "정해야 할 것이 있으면 추측하지 말고 `mt ask`로 묻고 턴을 끝낸다.")
	if orchestrator {
		rules = append(rules, "하위 이슈가 모두 완료되면 전체를 점검하고 `mt done --summary`를 부른다.")
	} else {
		rules = append(rules, "끝나면 커밋하고 `mt done --summary`를 부른다.")
	}
	rules = append(rules, "요약, 질문, 기록은 짧게 쓴다. \"썸네일 320px로 변경. 테스트 통과\"처럼 쓰고 설명조 문장을 늘어놓지 않는다.")
	if !orchestrator {
		rules = append(rules, "다른 에이전트를 띄우지 않는다.")
	}
	return rules
}

var runStates = map[string]string{
	"queued": "대기 중", "starting": "시작 중", "running": "실행 중", "waiting": "답변 대기",
	"waiting_children": "하위 이슈 대기", "reviewing": "확인 대기", "finishing": "마무리 중",
	"succeeded": "완료", "failed": "실패", "canceled": "취소",
}

// childRun tells the reviewing bot how a sub-issue's latest run stands and
// which command handles it, as the news would have.
func childRun(key string, r IssueRun) string {
	state := r.State
	if name, ok := runStates[state]; ok {
		state = name
	}
	text := " · 실행: " + state
	switch {
	case r.State == "waiting" && r.Question != "":
		text += "\n  질문: " + indent(r.Question) + "\n  `mt answer " + key + " \"답\"`"
	case r.State == "waiting":
		text += "\n  터미널에서 확인 필요. 사람이 그 터미널에서 답해야 하므로 `mt ask`로 알린다."
	case r.Error != "":
		text += "\n  실패: " + indent(r.Error)
	case r.Summary != "":
		text += "\n  요약: " + indent(r.Summary)
	}
	if r.State == "reviewing" {
		text += "\n  `mt approve " + key + "` 또는 `mt rework " + key + " \"의견\"`"
	}
	return text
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

## 하위 이슈를 확인하는 봇 (오케스트레이터)

mt bot list
  맡길 수 있는 봇과 각 봇의 ADE, 모델, effort, 자율 여부, 역할, 범위, 러너, 켜짐 여부(enabled).
  하위 브랜치는 이 기기의 저장소에서 머지되므로 이 실행과 같은 러너의 봇만 보인다.
  다른 러너의 봇에게 맡기면 서버가 거절한다(sub-issue bot runs on another runner).
  꺼진 봇(enabled: false)에는 맡기지 않는다.
  모델이나 effort를 비워 둔 봇은 러너가 감지한 고를 수 있는 값(models, efforts)도 보여 준다. --model, --effort는 그 목록에서 고른다.

mt issue create --project 키 --parent KEY --assign 봇 --status todo --title "제목" --desc "작업 지시서"
    [--model m] [--effort e] [--blocked-by KEY,KEY]
  하위 이슈를 만든다. 만든 봇이 그 하위 이슈의 확인자다. 설명이 작업 지시서다.
  --model은 모델을 비워 둔 봇에게만, --effort는 effort를 비워 둔 봇에게만 쓴다(mt bot list에서 -인 값).
  봇에 정해진 값을 넘기면 거절된다. 일의 크기에 맞춰 정한다.
  --blocked-by를 건 하위 이슈는 앞의 것이 완료된 뒤에 시작한다.
  하위 이슈의 하위 이슈는 만들 수 없다.

mt issue update KEY --desc "새 설명"   (--desc -는 표준 입력에서 읽는다)
mt issue update KEY --assign ""        (담당자를 비운다)
  하위 이슈의 설명을 고치거나 담당을 거둔다. 담당을 바꾸면 하던 실행이 멈춘다.

mt issue show KEY
mt issue list --parent KEY
  하위 이슈와 상태를 본다.

mt approve KEY
  하위 이슈를 승인한다. 러너가 하위 브랜치를 이 이슈의 브랜치에 머지한다.

mt rework KEY "의견"
  하위 이슈에 수정을 요청한다. 같은 브랜치에서 다시 일한다.

mt answer KEY "답"
  하위 이슈의 질문에 답한다.

하위 이슈를 다 만들었으면 턴을 끝낸다. 실행은 하위 이슈 대기가 된다. 하위 이슈의 소식이
이 터미널에 한 줄로 들어오고 실행은 다시 실행 중이 된다.

  하위 이슈 KEY 확인 필요: 요약     결과를 보고 mt approve 또는 mt rework
  하위 이슈 KEY 질문: 질문          mt answer로 답한다. 모르면 mt ask로 사람에게 묻는다
  하위 이슈 KEY 실패: 이유          닫고 새 하위 이슈를 만들거나 mt ask로 묻는다
  하위 이슈가 모두 끝났다.          전체를 점검하고 mt done --summary
  하위 이슈가 스스로 진행되지 않는다. 적힌 하위 이슈를 처리하거나 mt ask로 사람에게 알린다.
                                    그대로 턴을 끝내면 사람에게 질문으로 올라간다

하위 브랜치의 변경은 이 워크트리에서 git diff HEAD...mt/<하위 이슈 키 소문자>로 본다.
코드를 직접 고치지 않는다. 하위 이슈가 모두 완료되기 전에는 mt done이 거절된다.

## 흐름

1. mt context로 할 일을 확인한다.
2. 진행은 mt log로 짧게 남긴다.
3. 정해야 할 것이 있으면 추측하지 말고 mt ask로 묻고 턴을 끝낸다.
4. 끝나면 커밋하고 mt done --summary를 부른다.
5. 확인자가 수정 요청을 하면 이 터미널에 "수정 요청: …"으로 들어온다. 같은 브랜치에서
   고치고 커밋한 뒤 mt done --summary를 다시 부른다.
6. 배포까지 수행하는 봇은 첫 메시지의 "어디까지"와 "머지와 명령"대로 테스트, 머지, 배포를
   직접 한다. 승인이 필요한 프로젝트에서는 "승인됨"이 들어온 뒤에 한다.
   GitHub로 머지하는 프로젝트에서는 머지 대신 push하고 PR을 연 뒤 mt done을 부른다.

mt done도 질문도 없이 멈추면 러너가 한 번 "` + Nudge + `"라고 알려 준다.
그 뒤에도 그대로 멈추면 실행은 실패로 끝난다.

## 쓰는 법

요약, 질문, 기록은 짧게 쓴다. 설명조 문장을 늘어놓지 않는다.

  mt log action "썸네일 320px로 변경. 테스트 통과"
  mt ask "목록 정렬 기준: 생성일 또는 우선순위?"
  mt done --summary "썸네일 320px로 변경. 테스트 통과"
`
