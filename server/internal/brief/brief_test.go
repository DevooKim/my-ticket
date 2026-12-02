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
		Role:     "worker", Scope: "commit", Finish: "review", Instructions: "테스트를 먼저 쓴다.",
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
		{"orchestrator may start agents", func(b Brief) Brief { b.Role = "orchestrator"; return b }, false,
			[]string{"- 먼저 `mt skill`을 읽는다."}, []string{"다른 에이전트"}},
		{"deploy project leaves deploying to the runner", func(b Brief) Brief { b.Finish = "deploy"; return b }, false,
			[]string{"테스트, 머지, 배포는 러너가 한다."}, nil},
		{"commit bot never merges or pushes itself", func(b Brief) Brief { b.Finish = "merge"; b.Push = true; b.TestCmd = "make test"; return b }, false,
			[]string{"테스트와 머지는 러너가 한다.", "- 이 워크트리 안에서만 작업한다. push하지 않는다."}, []string{"## 머지와 명령", "make test"}},
		{"deploy bot in a review project waits for the approval", func(b Brief) Brief { return deployBot(b, "review") }, false,
			[]string{"\"승인됨\"이 들어온다. 그때 테스트하고 머지한 뒤 `mt done`을 다시 부른다.", "## 머지와 명령",
				"`main` 브랜치가 체크아웃된 곳에서 `git merge --no-ff mt/web-41`. 저장소는 `/repo`.",
				"테스트 명령: `make test`", "- 배포하지 않는다.", "- push하지 않는다.", "- 구현은 이 워크트리 안에서 한다."},
			[]string{"배포 명령", "이 워크트리 안에서만"}},
		{"deploy bot in a review project deploys when there is a deploy command", func(b Brief) Brief {
			b = deployBot(b, "review")
			b.DeployCmd = "./deploy.sh"
			b.Approved = true
			return b
		}, false, []string{"확인자가 승인했다. 테스트하고 머지하고 배포한 뒤 `mt done`을 부른다.", "배포 명령: `./deploy.sh`"}, []string{"배포하지 않는다"}},
		{"deploy bot in a merge project never deploys", func(b Brief) Brief {
			b = deployBot(b, "merge")
			b.DeployCmd = "./deploy.sh"
			b.Push = true
			return b
		}, false, []string{"구현하고 커밋한 뒤 테스트하고 머지하고 push한 뒤 `mt done`을 부른다.", "- 배포하지 않는다.", "- 머지한 뒤 `main` 브랜치를 push한다."},
			[]string{"배포 명령", "push하지 않는다"}},
		{"deploy bot in a deploy project deploys", func(b Brief) Brief {
			b = deployBot(b, "deploy")
			b.DeployCmd = "./deploy.sh"
			return b
		}, false, []string{"구현하고 커밋한 뒤 테스트하고 머지하고 배포한 뒤 `mt done`을 부른다.", "배포 명령: `./deploy.sh`"}, []string{"배포하지 않는다"}},
		{"bare issue", func(b Brief) Brief { return Brief{Issue: Issue{Key: "WEB-1", Title: "제목"}, Role: "worker"} }, false,
			[]string{"WEB-1 제목\n\n## 어디까지\n"}, []string{"## 댓글", "## 부모 이슈", "## 봇 지시문"}},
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

func deployBot(b Brief, finish string) Brief {
	b.Scope, b.Finish, b.TestCmd = "deploy", finish, "make test"
	b.Branch, b.Base, b.Repo = "mt/web-41", "main", "/repo"
	return b
}

func TestApproval(t *testing.T) {
	b := deployBot(Brief{}, "review")
	if got := Approval(b); got != "승인됨. 테스트하고 머지한 뒤 `mt done --summary`를 다시 부른다." {
		t.Fatalf("approval %q", got)
	}
	b.DeployCmd, b.Push = "./deploy.sh", true
	if got := Approval(b); got != "승인됨. 테스트하고 머지하고 push하고 배포한 뒤 `mt done --summary`를 다시 부른다." {
		t.Fatalf("approval %q", got)
	}
}
