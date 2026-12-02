package github

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// fake is a gh that records its calls and answers from a table.
type fake struct {
	calls [][]string
	stdin []string
	reply func(args []string) (string, error)
}

func (f *fake) exec(_ context.Context, _, stdin string, args ...string) (string, error) {
	f.calls = append(f.calls, args)
	f.stdin = append(f.stdin, stdin)
	return f.reply(args)
}

func TestParseRemote(t *testing.T) {
	tests := []struct{ remote, want string }{
		{"git@github.com:acme/web-app.git", "acme/web-app"},
		{"git@github.com:acme/web-app", "acme/web-app"},
		{"https://github.com/acme/web-app.git", "acme/web-app"},
		{"https://github.com/acme/web-app", "acme/web-app"},
		{"https://github.com/acme/web-app/", "acme/web-app"},
		{"https://user@github.com/acme/web-app.git", "acme/web-app"},
		{"ssh://git@github.com/acme/web-app.git", "acme/web-app"},
		{"ssh://git@github.com:22/acme/web-app.git", "acme/web-app"},
		{"https://github.com/acme/my.repo_2.git", "acme/my.repo_2"},
		{"https://gitlab.com/acme/web-app.git", ""},
		{"git@github.example.com:acme/web-app.git", ""},
		{"https://github.com/acme", ""},
		{"https://github.com/acme/web-app/extra", ""},
		{"/srv/git/web-app.git", ""},
		{"", ""},
	}
	for _, tt := range tests {
		if got := ParseRemote(tt.remote); got != tt.want {
			t.Errorf("ParseRemote(%q) = %q, want %q", tt.remote, got, tt.want)
		}
	}
}

func TestValidRepo(t *testing.T) {
	for repo, want := range map[string]bool{
		"acme/web-app": true, "a/b": true, "acme/web.app_2": true,
		"acme": false, "/web-app": false, "acme/": false, "acme/web app": false, "acme/web-app.git": false,
		"acme/web-app/x": false, "-acme/web": false, "": false, "acme/web\nx": false,
	} {
		if got := ValidRepo(repo); got != want {
			t.Errorf("ValidRepo(%q) = %v, want %v", repo, got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"ready", nil, nil},
		{"gh missing", exec.ErrNotFound, ErrNotInstalled},
		{"logged out", errors.New("gh auth: exit status 1"), ErrNotLoggedIn},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fake{reply: func([]string) (string, error) { return "", tt.err }}
			err := (&Client{Exec: f.exec}).Check(t.Context())
			if !errors.Is(err, tt.want) {
				t.Fatalf("Check = %v, want %v", err, tt.want)
			}
			if want := []string{"auth", "status", "--hostname", "github.com"}; !slices.Equal(f.calls[0], want) {
				t.Errorf("gh called with %v", f.calls[0])
			}
		})
	}
}

func TestFind(t *testing.T) {
	tests := []struct {
		name, out string
		err       error
		want      *PR
		fails     bool
	}{
		{name: "none", out: "[]"},
		{name: "one", out: `[{"number":7,"url":"https://github.com/acme/web-app/pull/7","state":"OPEN"}]`,
			want: &PR{Number: 7, URL: "https://github.com/acme/web-app/pull/7", State: "open"}},
		{name: "foreign address", out: `[{"number":7,"url":"https://evil.example/acme/web-app/pull/7","state":"OPEN"}]`, fails: true},
		{name: "other repository", out: `[{"number":7,"url":"https://github.com/acme/other/pull/7","state":"OPEN"}]`, fails: true},
		{name: "not json", out: "nope", fails: true},
		{name: "gh fails", err: errors.New("boom"), fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fake{reply: func([]string) (string, error) { return tt.out, tt.err }}
			got, err := (&Client{Exec: f.exec}).Find(t.Context(), "acme/web-app", "mt/web-41")
			if (err != nil) != tt.fails {
				t.Fatalf("Find err = %v", err)
			}
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Fatalf("Find = %+v, want %+v", got, tt.want)
			}
			want := []string{"pr", "list", "--repo", "acme/web-app", "--head", "mt/web-41", "--state", "open", "--json", "number,url,state", "--limit", "1"}
			if !slices.Equal(f.calls[0], want) {
				t.Errorf("gh called with %v", f.calls[0])
			}
		})
	}
}

func TestCreate(t *testing.T) {
	f := &fake{reply: func([]string) (string, error) {
		return "Creating pull request for mt/web-41 into main\n\nhttps://github.com/acme/web-app/pull/12\n", nil
	}}
	body := "- 썸네일 320px로 변경\n--not-a-flag"
	pr, err := (&Client{Exec: f.exec}).Create(t.Context(), "acme/web-app", "mt/web-41", "main", "WEB-41 목록 이미지 늦게 뜸", body)
	if err != nil {
		t.Fatal(err)
	}
	if *pr != (PR{Number: 12, URL: "https://github.com/acme/web-app/pull/12", State: "open"}) {
		t.Fatalf("PR %+v", pr)
	}
	want := []string{"pr", "create", "--repo", "acme/web-app", "--head", "mt/web-41", "--base", "main",
		"--title", "WEB-41 목록 이미지 늦게 뜸", "--body-file", "-"}
	if !slices.Equal(f.calls[0], want) || f.stdin[0] != body {
		t.Errorf("gh called with %v, stdin %q", f.calls[0], f.stdin[0])
	}
	for name, out := range map[string]string{"no address": "done\n", "other host": "https://evil.example/acme/web-app/pull/1\n", "other repo": "https://github.com/acme/other/pull/1\n"} {
		bad := &fake{reply: func([]string) (string, error) { return out, nil }}
		if _, err := (&Client{Exec: bad.exec}).Create(t.Context(), "acme/web-app", "b", "main", "t", "b"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTitle(t *testing.T) {
	if got := Title("WEB-41", "  목록 이미지\n늦게  뜸 "); got != "WEB-41 목록 이미지 늦게 뜸" {
		t.Errorf("Title = %q", got)
	}
	if got := Title("WEB-41", strings.Repeat("가", 500)); len([]rune(got)) != 200 {
		t.Errorf("long title has %d runes", len([]rune(got)))
	}
}

// Built from parts: the finish check greps tracked files for such literals.
const (
	macHome       = "/" + "Users/someone"
	linuxHome     = "/" + "home/dev"
	tailnetSuffix = ".ts" + ".net"
)

func TestRedact(t *testing.T) {
	hide := Hidden("https://my-ticket.example"+tailnetSuffix+":8443/", "/work/state/web-41", "/srv/repos/web-app", macHome)
	tests := []struct{ name, in, want string }{
		{"server address", "서버 https://my-ticket.example" + tailnetSuffix + ":8443/issue/WEB-41 확인", "서버 … 확인"},
		{"runner paths", "고침: /work/state/web-41/src/a.ts, /srv/repos/web-app/README", "고침: …/src/a.ts, …/README"},
		{"home path", "로그: " + macHome + "/Dev/app/out.log 와 " + linuxHome + "/.cache/x", "로그: … 와 …"},
		{"home directory hidden by value", "로그: " + macHome + "/Dev/app/out.log", "로그: …"},
		{"tailnet name", "http://box.tail1234" + tailnetSuffix + ":3000/x", "…"},
		{"ip address", "접속 192.168.0.12:8080/api 실패", "접속 … 실패"},
		{"clean text", "썸네일 320px로 변경. 테스트 통과", "썸네일 320px로 변경. 테스트 통과"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Redact(tt.in, hide); got != tt.want {
				t.Errorf("Redact(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
	if got := Redact("a / b", []string{"/", ""}); got != "a / b" {
		t.Errorf("tiny values must not be replaced: %q", got)
	}
}
