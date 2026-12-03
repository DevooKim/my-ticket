package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	var lastBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "GET" {
			data, _ := io.ReadAll(r.Body)
			lastBody = string(data)
		}
		switch r.URL.Path {
		case "/api/v1/issues":
			if r.Method == "GET" {
				fmt.Fprint(w, `[{"key":"TEST-1","title":"Example","status":"todo"}]`)
			} else {
				fmt.Fprint(w, `{"key":"TEST-1","title":"Example","status":"todo"}`)
			}
		case "/api/v1/issues/TEST-1":
			fmt.Fprint(w, `{"key":"TEST-1","title":"Example","status":"todo","description":"Details","comments":[{"body":"Hello"}],"children":[],"relations":[]}`)
		case "/api/v1/issues/TEST-1/comments":
			fmt.Fprint(w, `{"body":"Hello"}`)
		case "/api/sync/bootstrap":
			fmt.Fprint(w, `{"rows":{"bots":[{"actor_id":"a","ade":"claude","role":"worker","scope":"commit","deleted_at":null}],"actors":[{"id":"a","name":"bot","deleted_at":null}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var out, errout bytes.Buffer
	c := &cli{in: strings.NewReader(""), out: &out, errout: &errout, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.toml")}
	ctx := context.Background()
	if err := c.run(ctx, []string{"login", "--url", server.URL, "--token", "test-token"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(c.configPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("config permissions: %v %v", info, err)
	}
	tests := []struct {
		name string
		args []string
		want string
	}{{"list", []string{"issue", "list", "--project", "TEST"}, "TEST-1"}, {"show", []string{"issue", "show", "TEST-1"}, "Details"}, {"create", []string{"issue", "create", "--project", "TEST", "--title", "Example"}, "TEST-1"}, {"update", []string{"issue", "update", "TEST-1", "--status", "todo"}, "TEST-1"}, {"comment", []string{"comment", "TEST-1", "Hello"}, "Hello"}, {"bots", []string{"bot", "list"}, "bot"}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out.Reset()
			if err := c.run(ctx, tt.args); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tt.want) {
				t.Fatal(out.String())
			}
			out.Reset()
			if err := c.run(ctx, append(tt.args, "--json")); err != nil {
				t.Fatal(err)
			}
			if !json.Valid(out.Bytes()) {
				t.Fatal(out.String())
			}
		})
	}
	for _, args := range [][]string{
		{"issue", "create", "--project", "TEST", "--title", "Next", "--blocked-by", "TEST-1, TEST-2"},
		{"issue", "update", "TEST-1", "--blocked-by", "TEST-2"},
	} {
		if err := c.run(ctx, args); err != nil {
			t.Fatal(err)
		}
		var body struct {
			BlockedBy []string `json:"blocked_by"`
		}
		if err := json.Unmarshal([]byte(lastBody), &body); err != nil || len(body.BlockedBy) == 0 || body.BlockedBy[len(body.BlockedBy)-1] != "TEST-2" {
			t.Fatalf("%v sent %s", args, lastBody)
		}
	}
	// The description travels with the create so the bot sees it from its first message.
	if err := c.run(ctx, []string{"issue", "create", "--project", "TEST", "--title", "Next", "--desc", "Steps\nto repeat"}); err != nil {
		t.Fatal(err)
	}
	var created struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal([]byte(lastBody), &created); err != nil || created.Description != "Steps\nto repeat" {
		t.Fatalf("create sent %s", lastBody)
	}
	for _, tt := range []struct {
		name  string
		stdin string
		args  []string
		check func(m map[string]any) bool
	}{
		{"update desc", "", []string{"--desc", "New text"}, func(m map[string]any) bool { return m["description"] == "New text" }},
		{"update desc stdin", "Line 1\nLine 2\n", []string{"--desc", "-"}, func(m map[string]any) bool { return m["description"] == "Line 1\nLine 2" }},
		{"update unassign", "", []string{"--assign", ""}, func(m map[string]any) bool { v, ok := m["assignee_id"]; return ok && v == nil }},
		{"update assign", "", []string{"--assign", "worker"}, func(m map[string]any) bool { return m["assignee_id"] == "worker" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c.in = strings.NewReader(tt.stdin)
			if err := c.run(ctx, append([]string{"issue", "update", "TEST-1"}, tt.args...)); err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(lastBody), &m); err != nil || !tt.check(m) {
				t.Fatalf("sent %s", lastBody)
			}
		})
	}
	c.in = strings.NewReader("Piped\nbody\n")
	if err := c.run(ctx, []string{"issue", "create", "--project", "TEST", "--title", "Next", "--desc", "-"}); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lastBody), &created); err != nil || created.Description != "Piped\nbody" {
		t.Fatalf("create from stdin sent %s", lastBody)
	}
	if err := c.run(ctx, []string{"issue", "update", "TEST-1", "--blocked-by", " , "}); err == nil {
		t.Fatal("empty blocked-by keys must be rejected")
	}
	if err := c.save(config{URL: server.URL, Token: "wrong"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"issue", "list"}); err == nil || !strings.Contains(err.Error(), "mt login") {
		t.Fatalf("authentication: %v", err)
	}
}
func TestPasswordLogin(t *testing.T) {
	// A 0.1.0 server answers mt_session; since 0.2.0 the cookie names the account.
	for _, tc := range []struct{ cookie, actor string }{{"mt_session", "human"}, {"mt_session_account-1", "account-1"}} {
		var asked string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/login":
				http.SetCookie(w, &http.Cookie{Name: tc.cookie, Value: "session", Secure: true})
				w.WriteHeader(200)
			case "/api/sync/bootstrap":
				if _, err := r.Cookie(tc.cookie); err != nil {
					t.Error(err)
				}
				fmt.Fprint(w, `{"rows":{"actors":[{"id":"human","kind":"human","deleted_at":null}]}}`)
			case "/api/tokens":
				var body struct {
					ActorID string `json:"actor_id"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				asked = body.ActorID
				fmt.Fprint(w, `{"token":"issued-token"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		var out bytes.Buffer
		path := filepath.Join(t.TempDir(), "config.toml")
		c := &cli{in: strings.NewReader(server.URL + "\npassword\n"), out: &out, errout: &out, client: server.Client(), configPath: path}
		if err := c.run(context.Background(), []string{"login"}); err != nil {
			t.Fatal(err)
		}
		server.Close()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "password") || !strings.Contains(string(b), "issued-token") || asked != tc.actor {
			t.Fatalf("%s: password stored, token missing or token for %q", tc.cookie, asked)
		}
	}
}

// --login names the account to sign in to (0.2.0); without it the body has
// no login, as a 0.1.0 server expects.
func TestPasswordLoginNamesTheAccount(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want map[string]string
	}{
		{[]string{"login", "--login", "minji"}, map[string]string{"login": "minji", "password": "password"}},
		{[]string{"login"}, map[string]string{"password": "password"}},
	} {
		var sent map[string]string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/login":
				_ = json.NewDecoder(r.Body).Decode(&sent)
				http.SetCookie(w, &http.Cookie{Name: "mt_session_account-1", Value: "session", Secure: true})
			case "/api/sync/bootstrap":
				fmt.Fprint(w, `{"rows":{"actors":[]}}`)
			case "/api/tokens":
				fmt.Fprint(w, `{"token":"issued-token"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		var out bytes.Buffer
		c := &cli{in: strings.NewReader(server.URL + "\npassword\n"), out: &out, errout: &out, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.toml")}
		err := c.run(context.Background(), tc.args)
		server.Close()
		if err != nil || !maps.Equal(sent, tc.want) {
			t.Fatalf("%v: sent %v, %v", tc.args, sent, err)
		}
	}
}

func TestProjectListAndInbox(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/sync/bootstrap" || r.Header.Get("Authorization") != "Bearer test-token" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"rows":{
			"projects":[
				{"id":"p2","key":"LIB","name":"공용 라이브러리","archived_at":"2026-01-02T00:00:00Z","deleted_at":null},
				{"id":"p1","key":"WEB","name":"웹 앱","archived_at":null,"deleted_at":null,"default_branch":"main","merge_via":"local","merge_method":"merge"},
				{"id":"p3","key":"OLD","name":"지운 것","archived_at":null,"deleted_at":"2026-01-02T00:00:00Z"}],
			"actors":[
				{"id":"u1","kind":"human","name":"민지","deleted_at":null}],
			"run_settings":[{"id":"s1","project_id":"p1","approve":true,"deploy_cmd":"make deploy","push_after_merge":false,"deleted_at":null}],
			"bots":[{"actor_id":"b1","scope":"commit","deleted_at":null}],
			"runs":[{"id":"r1","issue_id":"i1","bot_id":"b1","attempt":1,"state":"reviewing","base_branch":"main","deleted_at":null}],
			"issues":[
				{"id":"i1","project_id":"p1","number":12,"title":"목록 이미지 늦게 뜸","deleted_at":null},
				{"id":"i2","project_id":"p2","number":3,"title":"날짜 함수","deleted_at":null}],
			"notices":[
				{"id":"n1","type":"review","issue_id":"i1","run_id":"r1","body":"썸네일 320px로 변경. 테스트 통과","in_terminal":false,"created_at":"2026-01-02T10:00:00Z","resolved_at":null,"deleted_at":null},
				{"id":"n2","type":"question","issue_id":"i2","body":"시간대는?","in_terminal":true,"created_at":"2026-01-03T10:00:00Z","resolved_at":null,"deleted_at":null},
				{"id":"n3","type":"failed","issue_id":"i2","body":"닫힌 것","in_terminal":false,"created_at":"2026-01-01T10:00:00Z","resolved_at":"2026-01-02T00:00:00Z","deleted_at":null},
				{"id":"n4","type":"assigned","issue_id":"i1","actor_id":"u1","body":"","in_terminal":false,"created_at":"2026-01-04T10:00:00Z","resolved_at":null,"deleted_at":null},
				{"id":"n5","type":"mention","issue_id":"i1","actor_id":"u1","body":"@seoyeon 확인","in_terminal":false,"created_at":"2026-01-05T10:00:00Z","resolved_at":null,"deleted_at":null},
				{"id":"n6","type":"added","issue_id":null,"project_id":"p1","actor_id":"u1","body":"","in_terminal":false,"created_at":"2026-01-06T10:00:00Z","resolved_at":null,"deleted_at":null},
				{"id":"n7","type":"canceled","issue_id":"i1","actor_id":"u1","body":"sonnet","in_terminal":false,"created_at":"2026-01-07T10:00:00Z","resolved_at":null,"deleted_at":null}]}}`)
	}))
	defer server.Close()
	var out, errout bytes.Buffer
	c := &cli{in: strings.NewReader(""), out: &out, errout: &errout, client: server.Client(), configPath: filepath.Join(t.TempDir(), "config.toml")}
	ctx := context.Background()
	if err := c.save(config{URL: server.URL, Token: "test-token"}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args []string
		text string
		json string
	}{
		{[]string{"project", "list"}, "LIB  공용 라이브러리  [보관됨]\nWEB  웹 앱  승인 후 머지 · 로컬 · 배포\n",
			`[{"approve":true,"archived":true,"key":"LIB","name":"공용 라이브러리","summary":"승인 후 머지 · 로컬"},` +
				`{"approve":true,"archived":false,"key":"WEB","name":"웹 앱","summary":"승인 후 머지 · 로컬 · 배포"}]`},
		{[]string{"inbox"}, "WEB-12  [canceled]  목록 이미지 늦게 뜸\n  민지 님이 sonnet의 실행을 취소\nWEB  [added]  웹 앱\n  민지 님이 프로젝트에 추가\nWEB-12  [mention]  목록 이미지 늦게 뜸\n  민지: @seoyeon 확인\nWEB-12  [assigned]  목록 이미지 늦게 뜸\n  민지 님이 나에게 할당\nLIB-3  [question]  날짜 함수  (터미널에서만 답할 수 있음)\n  시간대는?\nWEB-12  [review]  목록 이미지 늦게 뜸\n  썸네일 320px로 변경. 테스트 통과\n  승인하면 main에 머지하고 배포합니다\n",
			`[{"actor":"민지","body":"sonnet","created_at":"2026-01-07T10:00:00Z","in_terminal":false,"issue":"WEB-12","title":"목록 이미지 늦게 뜸","type":"canceled"},` +
				`{"actor":"민지","body":"","created_at":"2026-01-06T10:00:00Z","in_terminal":false,"project":"WEB","title":"웹 앱","type":"added"},` +
				`{"actor":"민지","body":"@seoyeon 확인","created_at":"2026-01-05T10:00:00Z","in_terminal":false,"issue":"WEB-12","title":"목록 이미지 늦게 뜸","type":"mention"},` +
				`{"actor":"민지","body":"","created_at":"2026-01-04T10:00:00Z","in_terminal":false,"issue":"WEB-12","title":"목록 이미지 늦게 뜸","type":"assigned"},` +
				`{"body":"시간대는?","created_at":"2026-01-03T10:00:00Z","in_terminal":true,"issue":"LIB-3","title":"날짜 함수","type":"question"},` +
				`{"body":"썸네일 320px로 변경. 테스트 통과","created_at":"2026-01-02T10:00:00Z","in_terminal":false,"issue":"WEB-12","on_approve":"승인하면 main에 머지하고 배포합니다","title":"목록 이미지 늦게 뜸","type":"review"}]`},
	} {
		out.Reset()
		if err := c.run(ctx, tt.args); err != nil || out.String() != tt.text {
			t.Fatalf("%v: %v %q", tt.args, err, out.String())
		}
		out.Reset()
		if err := c.run(ctx, append(tt.args, "--json")); err != nil {
			t.Fatal(err)
		}
		var got, want any
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || json.Unmarshal([]byte(tt.json), &want) != nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%v json: %v %s", tt.args, err, out.String())
		}
	}
	for _, args := range [][]string{{"inbox", "extra"}, {"inbox", "--status", "todo"}, {"project", "list", "--json", "x"}, {"project"}} {
		if err := c.run(ctx, args); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
	// An empty inbox says so instead of printing nothing.
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"rows":{}}`) }))
	defer empty.Close()
	if err := c.save(config{URL: empty.URL, Token: "test-token"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := c.run(ctx, []string{"inbox"}); err != nil || out.String() != "확인함이 비었다\n" {
		t.Fatalf("empty inbox: %v %q", err, out.String())
	}
	out.Reset()
	if err := c.run(ctx, []string{"inbox", "--json"}); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("empty inbox json: %v %q", err, out.String())
	}
}

// mt approve says what it set off, from what the snapshot showed before
// (SPEC §8.7): a sub-issue into its parent, a pull request, a top-level merge.
func TestApprovalOutcome(t *testing.T) {
	snap := []byte(`{"rows":{
		"projects":[{"id":"p1","key":"WEB","default_branch":"main","merge_via":"github","github_repo":"acme/web","merge_method":"squash"},
			{"id":"p2","key":"LIB","default_branch":"main","merge_via":"local","merge_method":"merge"}],
		"issues":[{"id":"i1","project_id":"p1","number":40},{"id":"i2","project_id":"p1","number":41,"parent_id":"i1"},
			{"id":"i3","project_id":"p2","number":7},{"id":"i4","project_id":"p2","number":8}],
		"bots":[{"actor_id":"b1","scope":"commit"}],
		"runs":[{"id":"r1","issue_id":"i1","bot_id":"b1","attempt":1,"state":"reviewing","base_branch":"main","pr_number":18},
			{"id":"r2","issue_id":"i2","bot_id":"b1","attempt":2,"state":"reviewing","base_branch":"mt/web-40"},
			{"id":"r0","issue_id":"i2","bot_id":"b1","attempt":1,"state":"canceled","base_branch":"mt/web-40"},
			{"id":"r3","issue_id":"i3","bot_id":"b1","attempt":1,"state":"reviewing","base_branch":"main"},
			{"id":"r4","issue_id":"i4","bot_id":"b1","attempt":1,"state":"running","base_branch":"main"}]}}`)
	for key, want := range map[string]string{
		"WEB-40": "PR #18을 스쿼시 머지합니다.",
		"WEB-41": "상위 이슈의 브랜치에 머지합니다.",
		"LIB-7":  "main에 머지합니다.",
		"LIB-8":  "",
		"LIB-9":  "",
	} {
		if got := approvalOutcome(snap, key); got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
}
