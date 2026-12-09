package brief

import (
	"strings"
	"testing"
)

func TestFirstMessage(t *testing.T) {
	long := strings.Repeat("가", parentLimit+50)
	base := Brief{
		Issue:    Issue{Key: "WEB-41", Title: "목록 이미지\n늦게 뜸", Description: "첫 화면에서 늦다."},
		Comments: []Comment{{Author: "나", Body: "폰에서 특히.\n와이파이에서도."}},
		Parent:   &Issue{Key: "WEB-40", Title: "목록 개선", Status: "in_progress", Description: long},
		Siblings: []Issue{{Key: "WEB-42", Title: "캐시", Status: "todo"}},
		Role:     "worker", Scope: "commit", Instructions: "테스트를 먼저 쓴다.",
	}
	tests := []struct {
		name    string
		edit    func(Brief) Brief
		context bool
		has     []string
		lacks   []string
	}{
		{"worker in a review project", func(b Brief) Brief { return b }, false,
			[]string{"WEB-41 목록 이미지 늦게 뜸\n\n첫 화면에서 늦다.\n", "- 나: 폰에서 특히.\n  와이파이에서도.", "WEB-40 목록 개선 [진행 중]",
				"## 봇 지시문\n테스트를 먼저 쓴다.", "사람이 확인하고 승인하면 러너가 머지한다.", "- 다른 에이전트를 띄우지 않는다.", " …"},
			[]string{"형제 이슈", long}},
		{"project instructions come before the bot's", func(b Brief) Brief { b.ProjectInstructions = "커밋 메시지는 한국어로."; return b }, false,
			[]string{"## 프로젝트 지침\n커밋 메시지는 한국어로.\n\n## 봇 지시문\n테스트를 먼저 쓴다."}, nil},
		{"no project instructions, no section", func(b Brief) Brief { return b }, false, nil, []string{"프로젝트 지침"}},
		{"names who wrote each piece", func(b Brief) Brief {
			b.Issue.Author = &Person{Name: "민지", Login: "minji"}
			b.Issue.Editors = []Person{{Name: "준호", Login: "junho"}, {Name: "나"}}
			b.Comments = []Comment{{Author: "준호", Login: "junho", Body: "먼저 확인"}, {Author: "orchestrator", Bot: true, Body: "나눴다"}}
			b.Parent.Author = &Person{Name: "orchestrator", Bot: true}
			return b
		}, false,
			[]string{"WEB-41 목록 이미지 늦게 뜸\n작성: 민지 (@minji) · 설명 고침: 준호 (@junho), 나\n\n첫 화면에서 늦다.\n",
				"- 준호 (@junho): 먼저 확인\n- orchestrator (봇): 나눴다\n", "WEB-40 목록 개선 [진행 중]\n작성: orchestrator (봇)\n"},
			nil},
		{"orchestrator may start agents", func(b Brief) Brief { b.Role = "orchestrator"; return b }, false,
			[]string{"- 먼저 `mt skill`을 읽는다."}, []string{"다른 에이전트"}},
		{"a deploy command without approval leaves deploying to the runner", func(b Brief) Brief { b.SkipApproval, b.DeployCmd = true, "./deploy.sh"; return b }, false,
			[]string{"테스트, 머지, 배포는 러너가 한다."}, nil},
		{"an approved deploy is the runner's too", func(b Brief) Brief { b.DeployCmd = "./deploy.sh"; return b }, false,
			[]string{"사람이 확인하고 승인하면 러너가 머지하고 배포한다."}, []string{"./deploy.sh"}},
		{"commit bot never merges or pushes itself", func(b Brief) Brief { b.SkipApproval = true; b.Push = true; b.TestCmd = "make test"; return b }, false,
			[]string{"테스트와 머지는 러너가 한다.", "- 이 워크트리 안에서만 작업한다. push하지 않는다."}, []string{"## 머지와 명령", "make test"}},
		{"deploy bot in a review project waits for the approval", func(b Brief) Brief { return deployBot(b, false) }, false,
			[]string{"\"승인됨\"이 들어온다. 그때 테스트하고 머지한 뒤 `mt done`을 다시 부른다.", "## 머지와 명령",
				"`main` 브랜치가 체크아웃된 곳에서 `git merge --no-ff mt/web-41`. 저장소는 `/repo`.",
				"테스트 명령: `make test`", "- 배포하지 않는다.", "- push하지 않는다.", "- 구현은 이 워크트리 안에서 한다."},
			[]string{"배포 명령", "이 워크트리 안에서만"}},
		{"deploy bot in a review project deploys when there is a deploy command", func(b Brief) Brief {
			b = deployBot(b, false)
			b.DeployCmd = "./deploy.sh"
			b.Approved = true
			return b
		}, false, []string{"확인자가 승인했다. 테스트하고 머지하고 배포한 뒤 `mt done`을 부른다.", "배포 명령: `./deploy.sh`"}, []string{"배포하지 않는다"}},
		{"commit bot's pull request is opened by the runner", func(b Brief) Brief {
			b.PullRequest, b.GithubRepo, b.SkipApproval, b.TestCmd = true, "acme/web-app", true, "make test"
			return b
		}, false, []string{"러너가 브랜치를 push하고 PR을 연다. CI가 통과하면(CI가 없으면 바로) 러너가 테스트한 뒤 PR을 머지한다."},
			[]string{"테스트와 머지는 러너가 한다.", "gh pr create", "GitHub에서 한다"}},
		{"an approved pull request is merged and deployed by the runner", func(b Brief) Brief {
			b.PullRequest, b.GithubRepo, b.DeployCmd = true, "acme/web-app", "./deploy.sh"
			return b
		}, false, []string{"러너가 브랜치를 push하고 PR을 연다. 사람이 확인하고 승인하면 러너가 PR을 머지하고 배포한다."}, []string{"./deploy.sh"}},
		{"deploy bot squashes a local merge into one commit", func(b Brief) Brief {
			b = deployBot(b, true)
			b.Squash = true
			return b
		}, false, []string{"`git merge --squash mt/web-41` 뒤 `git commit -m \"WEB-41 목록 이미지 늦게 뜸\"`. 커밋 하나로 합친다."}, []string{"--no-ff"}},
		{"deploy bot opens the pull request itself", func(b Brief) Brief {
			b = deployBot(b, false)
			b.PullRequest, b.GithubRepo, b.Push = true, "acme/web-app", true
			return b
		}, false, []string{"브랜치를 push하고 PR을 연 다음 `mt done`을 부른다. 사람이 확인하고 승인하면 러너가 PR을 머지한다.", "`git push origin mt/web-41`",
			"`gh pr create --repo acme/web-app --base main --head mt/web-41 ", "테스트 명령: `make test`", "머지하지 않고 배포하지 않는다."},
			[]string{"git merge", "\"승인됨\"", "배포 명령"}},
		{"deploy bot without a deploy command never deploys", func(b Brief) Brief {
			b = deployBot(b, true)
			b.Push = true
			return b
		}, false, []string{"구현하고 커밋한 뒤 테스트하고 머지하고 push한 뒤 `mt done`을 부른다.", "- 배포하지 않는다.", "- 머지한 뒤 `main` 브랜치를 push한다."},
			[]string{"배포 명령", "push하지 않는다"}},
		{"deploy bot with a deploy command deploys", func(b Brief) Brief {
			b = deployBot(b, true)
			b.DeployCmd = "./deploy.sh"
			return b
		}, false, []string{"구현하고 커밋한 뒤 테스트하고 머지하고 배포한 뒤 `mt done`을 부른다.", "배포 명령: `./deploy.sh`"}, []string{"배포하지 않는다"}},
		{"bare issue", func(b Brief) Brief { return Brief{Issue: Issue{Key: "WEB-1", Title: "제목"}, Role: "worker"} }, false,
			[]string{"WEB-1 제목\n\n## 어디까지\n"}, []string{"## 댓글", "## 부모 이슈", "## 봇 지시문"}},
		{"sub-issue goes back into its parent's branch, whatever the scope", func(b Brief) Brief {
			b = deployBot(b, true)
			b.IntoParent = true
			return b
		}, false, []string{"확인자가 승인하면 러너가 상위 이슈의 브랜치에 머지한다.", "- 이 워크트리 안에서만 작업한다. push하지 않는다."},
			[]string{"## 머지와 명령", "배포"}},
		{"orchestrator splits and reviews", func(b Brief) Brief {
			b.Role, b.Parent, b.Siblings = "orchestrator", nil, nil
			b.Children = []Issue{{Key: "WEB-43", Title: "정렬 API", Status: "in_review"}}
			return b
		}, false, []string{"## 하위 이슈\n- WEB-43 정렬 API [확인 필요]", "하위 이슈로 나눠 맡기고 결과를 확인한다.",
			"- 코드를 직접 고치지 않는다. 고칠 것이 있으면 하위 이슈를 만들거나 `mt rework`로 돌려보낸다. push하지 않는다.",
			"`--blocked-by`를 건다.", "- 하위 이슈가 모두 완료되면 전체를 점검하고 `mt done --summary`를 부른다."},
			[]string{"끝나면 커밋하고", "다른 에이전트"}},
		{"context shows siblings and the whole parent", func(b Brief) Brief { return b }, true,
			[]string{"## 형제 이슈\n- WEB-42 캐시 [할 일]", long}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := tt.edit(base)
			text := FirstMessage(b)
			if tt.context {
				text = Context(b)
			}
			if !strings.HasPrefix(text, b.Issue.Key+" ") {
				t.Fatalf("message does not start with the key:\n%s", text)
			}
			for _, want := range tt.has {
				if !strings.Contains(text, want) {
					t.Errorf("lacks %q:\n%s", want, text)
				}
			}
			for _, unwanted := range tt.lacks {
				if strings.Contains(text, unwanted) {
					t.Errorf("has %q:\n%s", unwanted, text)
				}
			}
		})
	}
}

func deployBot(b Brief, skipApproval bool) Brief {
	b.Scope, b.SkipApproval, b.TestCmd = "deploy", skipApproval, "make test"
	b.Branch, b.Base, b.Repo = "mt/web-41", "main", "/repo"
	return b
}

func TestApproval(t *testing.T) {
	b := deployBot(Brief{}, false)
	if got := Approval(b); got != "승인됨. 테스트하고 머지한 뒤 `mt done --summary`를 다시 부른다." {
		t.Fatalf("approval %q", got)
	}
	b.DeployCmd, b.Push = "./deploy.sh", true
	if got := Approval(b); got != "승인됨. 테스트하고 머지하고 push하고 배포한 뒤 `mt done --summary`를 다시 부른다." {
		t.Fatalf("approval %q", got)
	}
}

func TestNews(t *testing.T) {
	for _, tt := range []struct{ got, want string }{
		{NewsReview("WEB-43", "mt/web-43", "정렬 추가 "), "하위 이슈 WEB-43 확인 필요: 정렬 추가\n브랜치 `mt/web-43`.\n승인은 `mt approve WEB-43`, 수정 요청은 `mt rework WEB-43 \"의견\"`."},
		{NewsQuestion("WEB-43", "기준?"), "하위 이슈 WEB-43 질문: 기준?\n답은 `mt answer WEB-43 \"답\"`. 답할 수 없으면 `mt ask`로 사람에게 묻는다."},
		{NewsDialog("WEB-43", "터미널에서 확인 필요"), "하위 이슈 WEB-43 터미널에서 확인 필요\n사람이 그 터미널에서 답해야 한다. `mt ask`로 사람에게 알린다."},
		{NewsApproved("WEB-43"), "하위 이슈 WEB-43: 사람이 승인했다. 러너가 상위 이슈의 브랜치에 머지한다. 다시 승인하지 않는다."},
		{NewsRetried("WEB-43"), "하위 이슈 WEB-43: 사람이 재실행했다. 닫고 새로 만들지 않는다. 끝나면 소식이 온다."},
		{NewsAnswered("WEB-43", " 생성일 "), "하위 이슈 WEB-43: 사람이 질문에 답했다. 답: 생성일\n`mt answer`를 부르지 않는다."},
	} {
		if tt.got != tt.want {
			t.Errorf("news %q, want %q", tt.got, tt.want)
		}
	}
	if got := NewsFailed("WEB-43", "테스트 실패"); !strings.HasPrefix(got, "하위 이슈 WEB-43 실패: 테스트 실패\n") || !strings.Contains(got, "--status canceled") {
		t.Errorf("failure news %q", got)
	}
}

// A real orchestrator read "model or effort left empty" as "either one" and
// passed --model to a bot with a fixed model, which the server rejects.
func TestSkillTiesEachOverrideToItsEmptyField(t *testing.T) {
	for _, tt := range []struct {
		text string
		want bool
	}{
		{"--model은 모델을 비워 둔 봇에게만", true},
		{"--effort는 effort를 비워 둔 봇에게만", true},
		{"--model, --effort는 모델이나 effort를 비워 둔 봇에게만", false},
	} {
		if strings.Contains(Skill, tt.text) != tt.want {
			t.Errorf("skill has %q = %v, want %v", tt.text, !tt.want, tt.want)
		}
	}
}

func TestSkillKeepsWorkAwayFromDisabledBots(t *testing.T) {
	if !strings.Contains(Skill, "꺼진 봇(enabled: false)에는 맡기지 않는다") {
		t.Error("skill does not tell an orchestrator to skip disabled bots")
	}
}

// Runners before 0.4.0 read the finish mode; it keeps them doing what the
// upgrade kept (SPEC §6.4 0.4.0).
func TestFinishMode(t *testing.T) {
	for _, tt := range []struct {
		skip   bool
		deploy string
		want   string
	}{{false, "", "review"}, {false, "./deploy.sh", "review"}, {true, "", "merge"}, {true, " ", "merge"}, {true, "./deploy.sh", "deploy"}} {
		if got := FinishMode(tt.skip, tt.deploy); got != tt.want {
			t.Errorf("FinishMode(%v, %q) = %q, want %q", tt.skip, tt.deploy, got, tt.want)
		}
	}
}
