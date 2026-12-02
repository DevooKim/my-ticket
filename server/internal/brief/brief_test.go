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
