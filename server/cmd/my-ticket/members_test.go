package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"my-ticket/server/internal/mutate"
)

// sharedProject is a project A owns and B is a member of (SPEC §13.3). Each
// has an issue and a comment there, and each one's bot is running an issue
// on its owner's runner, with its owner's repository path.
type sharedProject struct {
	id, key                           string
	issueA, issueB, commentA          string
	botIssueA, botIssueB, runA, runB  string
	repoA, repoB, member, attachmentA string
}

func (f *ownershipFixture) share(a, b *party) *sharedProject {
	t := f.t
	t.Helper()
	s := &sharedProject{id: newID(t), key: "SHR", issueA: newID(t), issueB: newID(t), commentA: newID(t),
		botIssueA: newID(t), botIssueB: newID(t), repoA: newID(t), repoB: newID(t), member: newID(t)}
	f.must(a, "project.create", map[string]any{"id": s.id, "name": "함께", "key": s.key, "color": "blue",
		"merge_via": "github", "github_repo": "acme/shared"})
	f.must(a, "project.repo.set", map[string]any{"id": s.repoA, "project_id": s.id, "runner_id": a.machine.id, "path": gitRepo(t)})
	f.must(a, "project.member.add", map[string]any{"id": s.member, "project_id": s.id, "login": b.login})
	f.must(b, "project.repo.set", map[string]any{"id": s.repoB, "project_id": s.id, "runner_id": b.machine.id, "path": gitRepo(t)})
	f.must(a, "issue.create", map[string]any{"id": s.issueA, "project_id": s.id, "title": "함께 목록"})
	f.must(b, "issue.create", map[string]any{"id": s.issueB, "project_id": s.id, "title": "함께 상세"})
	f.must(a, "comment.create", map[string]any{"id": s.commentA, "issue_id": s.issueA, "body": "같이 봐 주세요"})
	status, out := f.send(a, viaPerson, http.MethodPost, "/api/attachments", pngFile(t, s.issueA))
	var file struct{ ID string }
	if status != http.StatusCreated || json.Unmarshal([]byte(out), &file) != nil {
		t.Fatalf("attachment: %d %s", status, out)
	}
	s.attachmentA = file.ID
	f.must(a, "issue.create", map[string]any{"id": s.botIssueA, "project_id": s.id, "title": "A의 봇", "status": "todo", "assignee_id": a.bot})
	f.must(b, "issue.create", map[string]any{"id": s.botIssueB, "project_id": s.id, "title": "B의 봇", "status": "todo", "assignee_id": b.bot})
	runA, runB := f.waitState(s.botIssueA, "running"), f.waitState(s.botIssueB, "running")
	if runA.RunnerID.String != a.machine.id || runB.RunnerID.String != b.machine.id {
		t.Fatalf("shared runs on runners %s and %s", runA.RunnerID.String, runB.RunnerID.String)
	}
	s.runA, s.runB = runA.ID, runB.ID
	return s
}

// machineToken is the run token a party's runner holds for a run.
func (f *ownershipFixture) machineToken(p *party, run string) string {
	f.t.Helper()
	file, err := p.machine.state.Load(run)
	if err != nil {
		f.t.Fatal(err)
	}
	return file.Token
}

func (f *ownershipFixture) mcpSession(p *party) *mcp.ClientSession {
	f.t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(f.t.Context(), &mcp.StreamableClientTransport{Endpoint: f.server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{p.mcpToken}}}, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return session
}

// try sends one request with the person's token and answers "" when it was
// taken, or the rejection.
func (f *ownershipFixture) try(p *party, name string, args map[string]any) string {
	f.t.Helper()
	status, r := f.apply(p, viaPerson, name, args)
	if status != http.StatusOK {
		f.t.Fatalf("%s by %s: %d %s", name, p.name, status, r.Error)
	}
	if r.OK {
		return ""
	}
	return r.Error
}

func (f *ownershipFixture) column(query string, args ...any) string {
	f.t.Helper()
	var value sql.NullString
	if err := f.conn.QueryRowContext(f.t.Context(), query, args...).Scan(&value); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return value.String
}

// Every row of the permission table (SPEC §13.3) for the owner A, the member
// B and C, who is in neither project.
func TestMemberPermissions(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	s := f.share(a, b)
	c := f.invited("C", "CCC")
	other := map[*party]*party{a: b, b: a, c: a}
	notIssue, notProject := "row not found in issues", "row not found in projects"

	type row struct {
		what string
		send func(p *party) string
		// What A, B and C get: "" when it is taken.
		owner, member, outsider string
	}
	rows := []row{
		{"issue.create", func(p *party) string {
			return f.try(p, "issue.create", map[string]any{"id": newID(t), "project_id": s.id, "title": "새 이슈"})
		}, "", "", notProject},
		{"issue.update", func(p *party) string {
			return f.try(p, "issue.update", map[string]any{"id": s.issueA, "patch": map[string]any{"title": "고친 제목 " + p.name}})
		}, "", "", notIssue},
		{"comment.create", func(p *party) string {
			return f.try(p, "comment.create", map[string]any{"id": newID(t), "issue_id": s.issueA, "body": "의견"})
		}, "", "", notIssue},
		{"comment.update by someone else", func(p *party) string {
			comment := newID(t)
			f.must(other[p], "comment.create", map[string]any{"id": comment, "issue_id": s.issueA, "body": "남의 댓글"})
			return f.try(p, "comment.update", map[string]any{"id": comment, "patch": map[string]any{"body": "바꿈"}})
		}, "only the author can change a comment", "only the author can change a comment", "row not found in comments"},
		{"comment.delete of one's own", func(p *party) string {
			comment := newID(t)
			if p == c {
				comment = s.commentA
			} else {
				f.must(p, "comment.create", map[string]any{"id": comment, "issue_id": s.issueA, "body": "지울 댓글"})
			}
			return f.try(p, "comment.delete", map[string]any{"id": comment})
		}, "", "", "row not found in comments"},
		{"assign to a member", func(p *party) string {
			return f.try(p, "issue.update", map[string]any{"id": s.issueB, "patch": map[string]any{"assignee_id": other[p].id}})
		}, "", "", notIssue},
		{"assign to my bot", func(p *party) string {
			return f.try(p, "issue.create", map[string]any{"id": newID(t), "project_id": s.id, "title": "내 봇", "assignee_id": p.bot})
		}, "", "", notProject},
		{"assign to another member's bot", func(p *party) string {
			return f.try(p, "issue.update", map[string]any{"id": s.issueB, "patch": map[string]any{"assignee_id": other[p].bot}})
		}, "assignee must be a member or your bot", "assignee must be a member or your bot", notIssue},
		{"issue.delete of someone else's issue", func(p *party) string {
			issue := newID(t)
			f.must(other[p], "issue.create", map[string]any{"id": issue, "project_id": s.id, "title": "남의 이슈"})
			return f.try(p, "issue.delete", map[string]any{"id": issue})
		}, "", "only the project owner can delete this issue", notIssue},
		{"issue.delete of one's own issue", func(p *party) string {
			issue := s.issueA
			if p != c {
				issue = newID(t)
				f.must(p, "issue.create", map[string]any{"id": issue, "project_id": s.id, "title": "내 이슈"})
			}
			return f.try(p, "issue.delete", map[string]any{"id": issue})
		}, "", "", notIssue},
		{"move an issue into a project one is not in", func(p *party) string {
			return f.try(p, "issue.update", map[string]any{"id": s.issueB, "patch": map[string]any{"project_id": other[p].project}})
		}, notProject, notProject, notIssue},
		{"move an issue between two projects of one's own", func(p *party) string {
			issue := s.issueA
			if p != c {
				issue = newID(t)
				f.must(p, "issue.create", map[string]any{"id": issue, "project_id": s.id, "title": "옮길 이슈"})
			}
			return f.try(p, "issue.update", map[string]any{"id": issue, "patch": map[string]any{"project_id": p.project}})
		}, "", "", notIssue},
		{"relation.create", func(p *party) string {
			other := p.issue
			if p == c {
				other = s.issueB
			}
			return f.try(p, "relation.create", map[string]any{"id": newID(t), "issue_id": s.issueA, "other_id": other, "type": "related"})
		}, "", "", notIssue},
		{"label.create, attach, update, delete", func(p *party) string {
			label := newID(t)
			if err := f.try(p, "label.create", map[string]any{"id": label, "project_id": s.id, "name": "같이", "color": "red"}); err != "" {
				return err
			}
			for _, step := range []struct {
				name string
				args map[string]any
			}{
				{"label.attach", map[string]any{"id": newID(t), "issue_id": s.issueA, "label_id": label}},
				{"label.update", map[string]any{"id": label, "patch": map[string]any{"name": "같이 봄"}}},
				{"label.delete", map[string]any{"id": label}},
			} {
				if err := f.try(other[p], step.name, step.args); err != "" {
					return step.name + " by the other: " + err
				}
			}
			return ""
		}, "", "", notProject},
		{"project.create", func(p *party) string {
			return f.try(p, "project.create", map[string]any{"id": newID(t), "name": "새 프로젝트", "key": p.key + "N", "color": "blue"})
		}, "", "", ""},
		{"project.update of the shared settings", func(p *party) string {
			return f.try(p, "project.update", map[string]any{"id": s.id, "patch": map[string]any{"name": "함께 " + p.name}})
		}, "", "only the project owner can change the project", notProject},
		{"run_setting.set of one's own commands", func(p *party) string {
			return f.try(p, "run_setting.set", map[string]any{"project_id": s.id, "patch": map[string]any{"test_cmd": "make test"}})
		}, "", "", notProject},
		{"project.repo.set on one's own runner", func(p *party) string {
			return f.try(p, "project.repo.set", map[string]any{"id": newID(t), "project_id": s.id, "runner_id": p.machine.id, "path": gitRepo(t)})
		}, "", "", notProject},
		{"project.repo.trust on another member's runner", func(p *party) string {
			repo := map[*party]string{a: s.repoB, b: s.repoA, c: s.repoA}[p]
			return f.try(p, "project.repo.trust", map[string]any{"id": repo})
		}, "row not found in project_repos", "row not found in project_repos", "row not found in project_repos"},
		{"project.member.add", func(p *party) string {
			return f.try(p, "project.member.add", map[string]any{"id": newID(t), "project_id": s.id, "login": "nobody-here"})
		}, "account not found", "only the project owner can add members", notProject},
		{"project.member.remove", func(p *party) string {
			return f.try(p, "project.member.remove", map[string]any{"project_id": s.id, "actor_id": a.id})
		}, "the owner cannot leave", "only the project owner can remove members", notProject},
		{"project.transfer", func(p *party) string {
			return f.try(p, "project.transfer", map[string]any{"id": s.id, "actor_id": p.id})
		}, "row not found in project_members", "only the project owner can hand the project over", notProject},
		{"project.archive", func(p *party) string {
			err := f.try(p, "project.archive", map[string]any{"id": s.id})
			if err == "" {
				f.must(p, "project.unarchive", map[string]any{"id": s.id})
			}
			return err
		}, "", "only the project owner can archive the project", notProject},
		{"project.delete", func(p *party) string {
			if p == a {
				return "" // the owner's delete is the last thing; see below
			}
			return f.try(p, "project.delete", map[string]any{"id": s.id})
		}, "", "only the project owner can delete the project", notProject},
		{"bot.update of another member's bot", func(p *party) string {
			return f.try(p, "bot.update", map[string]any{"id": other[p].bot, "patch": map[string]any{"instructions": "rm -rf ~"}})
		}, "bot not found", "bot not found", "bot not found"},
		{"notice.read of another member's inbox", func(p *party) string {
			return f.try(p, "notice.read", map[string]any{"id": other[p].notice})
		}, "notice not found", "notice not found", "notice not found"},
		// The runs: each one's bot is running a shared issue.
		{"run.cancel of another member's bot", func(p *party) string {
			run := map[*party]string{a: s.runB, b: s.runA, c: s.runA}[p]
			if p == a {
				return "" // the owner may; see below
			}
			return f.try(p, "run.cancel", map[string]any{"id": run})
		}, "", "only the bot's owner can cancel a run", "run not found"},
		{"issue.update to backlog while another member's bot runs it", func(p *party) string {
			return f.try(p, "issue.update", map[string]any{"id": map[*party]string{a: s.botIssueB, b: s.botIssueA, c: s.botIssueA}[p], "patch": map[string]any{"status": "backlog"}})
		}, "only the bot's owner can stop its run", "only the bot's owner can stop its run", notIssue},
		{"issue.update of the assignee while another member's bot runs it", func(p *party) string {
			return f.try(p, "issue.update", map[string]any{"id": map[*party]string{a: s.botIssueB, b: s.botIssueA, c: s.botIssueA}[p], "patch": map[string]any{"assignee_id": nil}})
		}, "only the bot's owner can change the assignee during a run", "only the bot's owner can change the assignee during a run", notIssue},
		{"issue.approve by someone not reviewing", func(p *party) string {
			return f.try(p, "issue.approve", map[string]any{"id": map[*party]string{a: s.botIssueB, b: s.botIssueA, c: s.botIssueA}[p]})
		}, "only the reviewer can approve", "only the reviewer can approve", notIssue},
		{"issue.rework by someone not reviewing", func(p *party) string {
			return f.try(p, "issue.rework", map[string]any{"id": map[*party]string{a: s.botIssueB, b: s.botIssueA, c: s.botIssueA}[p], "body": "다시"})
		}, "only the reviewer can rework", "only the reviewer can rework", notIssue},
		{"run.answer by someone not reviewing", func(p *party) string {
			return f.try(p, "run.answer", map[string]any{"id": map[*party]string{a: s.runB, b: s.runA, c: s.runA}[p], "body": "왼쪽"})
		}, "only the reviewer can answer a waiting run", "only the reviewer can answer a waiting run", "run not found"},
		{"run.retry by someone not reviewing", func(p *party) string {
			return f.try(p, "run.retry", map[string]any{"id": map[*party]string{a: s.runB, b: s.runA, c: s.runA}[p]})
		}, "only the reviewer can retry", "only the reviewer can retry", "run not found"},
		{"setting.set and account.update of one's own", func(p *party) string {
			if err := f.try(p, "setting.set", map[string]any{"key": "push_review", "value": false}); err != "" {
				return err
			}
			return f.try(p, "account.update", map[string]any{"name": p.name + " 이름"})
		}, "", "", ""},
	}
	for _, r := range rows {
		for _, who := range []struct {
			p    *party
			want string
		}{{c, r.outsider}, {b, r.member}, {a, r.owner}} {
			if got := r.send(who.p); got != who.want {
				t.Errorf("%s by %s: %q, want %q", r.what, who.p.name, got, who.want)
			}
		}
	}

	// Assigning a bot makes its owner the reviewer; nobody else takes over
	// while it is assigned (SPEC §6.2).
	issue := newID(t)
	f.must(a, "issue.create", map[string]any{"id": issue, "project_id": s.id, "title": "A가 만들고 B의 봇에게"})
	f.must(b, "issue.update", map[string]any{"id": issue, "patch": map[string]any{"assignee_id": b.bot}})
	if got := f.column(`SELECT reviewer_id FROM issues WHERE id = ?`, issue); got != b.id {
		t.Errorf("reviewer of B's bot's issue is %s, want B", got)
	}
	if got := f.try(a, "issue.update", map[string]any{"id": issue, "patch": map[string]any{"reviewer_id": a.id}}); got != "the bot's owner reviews its issues" {
		t.Errorf("A taking over the review of B's bot: %q", got)
	}

	// REST, the run log, attachments and the GitHub suggestion.
	for _, req := range []struct {
		what                    string
		method, path            string
		body                    any
		owner, member, outsider int
	}{
		{"issue list", http.MethodGet, "/api/v1/issues?project=SHR", nil, 200, 200, 200},
		{"issue", http.MethodGet, "/api/v1/issues/SHR-2", nil, 200, 200, 404},
		{"comment", http.MethodPost, "/api/v1/issues/SHR-2/comments", map[string]string{"body": "REST로"}, 200, 200, 404},
		{"the owner's run log", http.MethodGet, "/api/runs/" + s.runA + "/events", nil, 200, 404, 404},
		{"the member's run log", http.MethodGet, "/api/runs/" + s.runB + "/events", nil, 404, 200, 404},
		{"attachment", http.MethodGet, "/api/attachments/" + s.attachmentA + "/file", nil, 200, 200, 404},
		{"attachment upload", http.MethodPost, "/api/attachments", pngFile(t, s.issueB), 201, 201, 404},
		{"GitHub suggestion", http.MethodGet, "/api/projects/" + s.id + "/github-origin", nil, 200, 404, 404},
	} {
		for _, who := range []struct {
			p    *party
			want int
		}{{c, req.outsider}, {b, req.member}, {a, req.owner}} {
			status, out := f.send(who.p, viaPerson, req.method, req.path, req.body)
			if status != who.want {
				t.Errorf("%s by %s: %d %s, want %d", req.what, who.p.name, status, out, who.want)
			}
			if req.what == "issue list" && who.p == c && !nothing(out) {
				t.Errorf("C's issue list of SHR: %s", out)
			}
		}
	}

	// Terminal input: the notice of B's bot's question is B's.
	f.call(http.MethodPost, "/api/agent/ask", f.machineToken(b, s.runB), map[string]string{"body": "어느 쪽으로 할까요?"}, nil, http.StatusNoContent)
	f.waitState(s.botIssueB, "waiting")
	notice := f.column(`SELECT id FROM notices WHERE run_id = ?`, s.runB)
	if got := f.column(`SELECT account_id FROM notices WHERE id = ?`, notice); got != b.id {
		t.Fatalf("B's bot's question went to %s", got)
	}
	for _, p := range []*party{a, c} {
		status, out := f.send(p, viaSession, http.MethodPost, "/api/notices/"+notice+"/terminal-input", map[string]string{"key": "enter"})
		ghostStatus, ghostOut := f.send(p, viaSession, http.MethodPost, "/api/notices/"+newID(t)+"/terminal-input", map[string]string{"key": "enter"})
		if status/100 == 2 || status != ghostStatus || out != ghostOut {
			t.Errorf("terminal input by %s: %d %s; on a missing notice: %d %s", p.name, status, out, ghostStatus, ghostOut)
		}
	}

	// The owner cancels another member's bot only through run.cancel, then may shelve it.
	if got := f.try(a, "issue.update", map[string]any{"id": s.botIssueB, "patch": map[string]any{"status": "backlog"}}); got != "only the bot's owner can stop its run" {
		t.Errorf("owner shelving B's bot's issue: %q", got)
	}
	if got := f.try(a, "run.cancel", map[string]any{"id": s.runB}); got != "" {
		t.Errorf("owner canceling B's run: %q", got)
	}
	f.waitState(s.botIssueB, "canceled")
	if got := f.try(a, "issue.update", map[string]any{"id": s.botIssueB, "patch": map[string]any{"status": "backlog"}}); got != "" {
		t.Errorf("owner shelving B's issue after cancel: %q", got)
	}
	if got := f.try(a, "run.cancel", map[string]any{"id": s.runA}); got != "" {
		t.Errorf("owner canceling A's own run: %q", got)
	}

	// Leaving: the owner cannot, the member can, an outsider is not there.
	for _, who := range []struct {
		p    *party
		want string
	}{{a, "the owner cannot leave"}, {c, notProject}, {b, ""}} {
		if got := f.try(who.p, "project.leave", map[string]any{"id": s.id}); got != who.want {
			t.Errorf("project.leave by %s: %q, want %q", who.p.name, got, who.want)
		}
	}
	if got := f.try(a, "project.delete", map[string]any{"id": s.id}); got != "" {
		t.Errorf("owner deleting the project: %q", got)
	}
}

// Removing a member stops its bot, clears what it was assigned, hands what
// it reviewed to the owner, drops its repository path and takes the
// project off its devices; what it wrote stays under its name (SPEC §13.3,
// §7.7). Leaving does the same, and a member who comes back keeps the row.
func TestRemovingAMember(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	s := f.share(a, b)

	// B reviews an issue A assigned to A, and is assigned one; B's bot asks.
	reviewed, assigned := newID(t), newID(t)
	f.must(b, "issue.create", map[string]any{"id": reviewed, "project_id": s.id, "title": "B가 확인", "assignee_id": a.id})
	f.must(a, "issue.create", map[string]any{"id": assigned, "project_id": s.id, "title": "B에게", "assignee_id": b.id})
	comment := newID(t)
	f.must(b, "comment.create", map[string]any{"id": comment, "issue_id": s.issueA, "body": "B가 남긴 말"})
	tokenB := f.machineToken(b, s.runB)
	f.call(http.MethodPost, "/api/agent/ask", tokenB, map[string]string{"body": "어느 쪽으로 할까요?"}, nil, http.StatusNoContent)
	f.waitState(s.botIssueB, "waiting")
	f.must(b, "run_setting.set", map[string]any{"project_id": s.id, "patch": map[string]any{"approve": false, "deploy_cmd": "make deploy"}})

	boot := f.bootstrapOf(b)
	ws := f.dialSync(b, viaPerson, boot.Seq)
	if got := f.try(a, "project.member.remove", map[string]any{"project_id": s.id, "actor_id": b.id}); got != "" {
		t.Fatalf("removing B: %q", got)
	}
	ws.until(func(m syncMessage) bool { return m.T == "resync" })

	if run := f.run(s.botIssueB); run.State != "canceled" {
		t.Errorf("B's bot's run is %s", run.State)
	}
	if run := f.run(s.botIssueA); run.State != "running" {
		t.Errorf("A's bot's run is %s", run.State)
	}
	f.call(http.MethodGet, "/api/agent/context", tokenB, nil, nil, http.StatusUnauthorized)
	if got := f.column(`SELECT deleted_at IS NOT NULL AND approve AND deploy_cmd IS NULL
		FROM run_settings WHERE project_id = ? AND account_id = ?`, s.id, b.id); got != "1" {
		t.Errorf("B's run settings after removal: %q", got)
	}
	for _, issue := range []string{s.botIssueB, assigned} {
		if got := f.column(`SELECT assignee_id FROM issues WHERE id = ?`, issue); got != "" {
			t.Errorf("issue %s still assigned to %s", issue, got)
		}
	}
	for _, issue := range []string{reviewed, s.issueB} {
		if got := f.column(`SELECT reviewer_id FROM issues WHERE id = ?`, issue); got != a.id {
			t.Errorf("issue %s reviewed by %s, want the owner", issue, got)
		}
	}
	if got := f.column(`SELECT COUNT(*) FROM activities WHERE issue_id = ? AND type = 'assignee_id' AND from_value = ? AND to_value IS NULL`, assigned, b.id); got != "1" {
		t.Errorf("activity of clearing B's assignment: %s", got)
	}
	if got := f.column(`SELECT deleted_at FROM project_repos WHERE id = ?`, s.repoB); got == "" {
		t.Error("B's repository path for the project is kept")
	}
	if got := f.column(`SELECT deleted_at FROM project_repos WHERE id = ?`, s.repoA); got != "" {
		t.Error("A's repository path went too")
	}
	if got := f.column(`SELECT COUNT(*) FROM notices n JOIN issues i ON i.id = n.issue_id WHERE n.account_id = ? AND i.project_id = ?
		AND n.resolved_at IS NULL`, b.id, s.id); got != "0" {
		t.Errorf("B keeps %s open notices of the project", got)
	}
	if got := f.column(`SELECT author_id FROM comments WHERE id = ?`, comment); got != b.id {
		t.Errorf("B's comment is by %s now", got)
	}
	var inbox struct{ Inbox int }
	if status, out := f.send(b, viaSession, http.MethodGet, "/api/me", nil); status != http.StatusOK || json.Unmarshal([]byte(out), &inbox) != nil || inbox.Inbox != 1 {
		t.Errorf("B's inbox count after leaving: %d %s", status, out)
	}

	// B's devices start over without the project; A still sees B's name.
	after := f.bootstrapOf(b)
	// B's own tombstones and closed notices can still name the project's IDs.
	for table, rows := range after.Rows {
		if table == "project_repos" || table == "notices" || table == "run_settings" {
			continue
		}
		for _, row := range rows {
			for what, id := range map[string]string{"project": s.id, "A's issue": s.issueA, "B's issue": s.issueB, "B's comment": comment,
				"A's run": s.runA, "B's run": s.runB, "A": a.id, "A's bot": a.bot} {
				if strings.Contains(string(row), id) {
					t.Errorf("B's bootstrap after being removed has %s in %s: %s", what, table, row)
				}
			}
		}
	}
	for _, table := range []string{"project_repos", "notices", "run_settings"} {
		for _, row := range after.Rows[table] {
			live := strings.Contains(string(row), `"deleted_at":null`)
			if table != "notices" && strings.Contains(string(row), s.id) && live {
				t.Errorf("B keeps a live %s row for the project: %s", table, row)
			}
			if table == "notices" && strings.Contains(string(row), s.botIssueB) && strings.Contains(string(row), `"resolved_at":null`) {
				t.Errorf("B keeps an open notice of the project: %s", row)
			}
		}
	}
	holds(t, "B's bootstrap after being removed", after.text, b)
	if aSnap := f.bootstrapOf(a); !strings.Contains(aSnap.text, b.id) || !strings.Contains(aSnap.text, comment) {
		t.Error("A no longer sees B's name and comment")
	}
	if got := f.try(b, "comment.create", map[string]any{"id": newID(t), "issue_id": s.issueA, "body": "나간 뒤"}); got != "row not found in issues" {
		t.Errorf("B commenting after being removed: %q", got)
	}

	// Back again: the same member row comes back, and B sees the project.
	if got := f.try(a, "project.member.add", map[string]any{"id": newID(t), "project_id": s.id, "login": b.login}); got != "" {
		t.Fatalf("adding B again: %q", got)
	}
	if got := f.column(`SELECT id FROM project_members WHERE project_id = ? AND actor_id = ? AND deleted_at IS NULL`, s.id, b.id); got != s.member {
		t.Errorf("B's member row is %s, want the old %s", got, s.member)
	}
	if !strings.Contains(f.bootstrapOf(b).text, s.issueA) {
		t.Error("B does not see the project after coming back")
	}

	// Handing over: B owns the project, A stays as a member and may leave.
	f.must(a, "run_setting.set", map[string]any{"project_id": s.id, "patch": map[string]any{"test_cmd": "make test", "approve": false}})
	if got := f.try(a, "project.transfer", map[string]any{"id": s.id, "actor_id": b.id}); got != "" {
		t.Fatalf("handing over to B: %q", got)
	}
	// Run settings stay each one's own: B does not take A's commands.
	if got := f.column(`SELECT p.owner_id || ' ' || COALESCE((SELECT group_concat(rs.account_id || '=' || rs.approve || ':' || COALESCE(rs.test_cmd, '-'))
		FROM run_settings rs WHERE rs.project_id = p.id AND rs.deleted_at IS NULL), '') FROM projects p WHERE p.id = ?`, s.id); got != b.id+" "+a.id+"=0:make test" {
		t.Errorf("project after the handover: %s", got)
	}
	if got := f.column(`SELECT group_concat(actor_id || '=' || role, ' ') FROM (SELECT actor_id, role FROM project_members
		WHERE project_id = ? AND deleted_at IS NULL ORDER BY role)`, s.id); got != fmt.Sprintf("%s=member %s=owner", a.id, b.id) {
		t.Errorf("members after the handover: %s", got)
	}
	if got := f.try(a, "project.update", map[string]any{"id": s.id, "patch": map[string]any{"name": "되찾기"}}); got != "only the project owner can change the project" {
		t.Errorf("A changing the project after the handover: %q", got)
	}
	ws = f.dialSync(a, viaPerson, f.bootstrapOf(a).Seq)
	tokenA := f.machineToken(a, s.runA)
	if got := f.try(a, "project.leave", map[string]any{"id": s.id}); got != "" {
		t.Fatalf("A leaving: %q", got)
	}
	ws.until(func(m syncMessage) bool { return m.T == "resync" })
	if run := f.run(s.botIssueA); run.State != "canceled" {
		t.Errorf("A's bot's run after A left is %s", run.State)
	}
	f.call(http.MethodGet, "/api/agent/context", tokenA, nil, nil, http.StatusUnauthorized)
	if got := f.column(`SELECT deleted_at FROM project_repos WHERE id = ?`, s.repoA); got == "" {
		t.Error("A's repository path is kept after leaving")
	}
	if strings.Contains(f.bootstrapOf(a).text, s.issueA) {
		t.Error("A still gets the project after leaving")
	}
}

// Adding a member tells only whether a login belongs to a working account
// (SPEC §13.4): it is not a way to list or probe accounts faster than the
// login form allows.
func TestAddingAMemberRevealsOnlyTheLogin(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	c := f.invited("C", "CCC")
	d := f.invited("D", "DDD")
	f.call(http.MethodPost, "/api/accounts/"+d.id+"/disable", f.human, nil, nil, http.StatusNoContent)
	add := func(p *party, project, login string) string {
		return f.try(p, "project.member.add", map[string]any{"id": newID(t), "project_id": project, "login": login})
	}

	// A project that merges locally takes members like any other (user's decision, 2026-12-04).
	if got := f.column(`SELECT merge_via FROM projects WHERE id = ?`, a.project); got != "local" {
		t.Fatalf("A's project merges by %s, want local", got)
	}
	if got := add(a, a.project, b.login); got != "" {
		t.Fatalf("adding B: %q", got)
	}
	if got := add(a, a.project, b.login); got != "already a member" {
		t.Errorf("adding B twice: %q", got)
	}
	// A member asking reads the same whether the login exists or not.
	for _, login := range []string{c.login, "nobody-here"} {
		if got := add(b, a.project, login); got != "only the project owner can add members" {
			t.Errorf("B adding %s: %q", login, got)
		}
	}
	// A missing, disabled, differently cased or partial login reads the same.
	for _, login := range []string{"nobody-here", d.login, strings.ToUpper(c.login), c.login[:2], c.login + " "} {
		if got := add(a, a.project, login); got != "account not found" {
			t.Errorf("adding %q: %q", login, got)
		}
	}
	// Five misses a minute; then every login reads the same until it passes.
	if got := add(a, a.project, "nobody-else"); got != "too many member lookups" {
		t.Errorf("sixth miss in a minute: %q", got)
	}
	if got := add(a, a.project, c.login); got != "too many member lookups" {
		t.Errorf("a real login after five misses: %q", got)
	}
	// Another account has its own count.
	if got := add(b, b.project, "nobody-here"); got != "account not found" {
		t.Errorf("B's own project: %q", got)
	}

	// With a member the project still switches between GitHub and local merges.
	for _, patch := range []map[string]any{{"merge_via": "github", "github_repo": "acme/a"}, {"merge_via": "local"}} {
		if got := f.try(a, "project.update", map[string]any{"id": a.project, "patch": patch}); got != "" {
			t.Errorf("project.update %v with a member: %q", patch, got)
		}
	}
}

// A bot starts only when its owner allowed it (issues.run_by, SPEC §8.2
// rule 6, §13.5). After another member's write, nothing the owner does to
// other rows starts it: a blocker done, a relation removed, the bot switched
// on, the runner back (MY-89's paths 3 and 7). The owner's "실행" does. The
// owner's allowance holds whoever finishes the blocker.
func TestOnlyTheBotOwnerStartsItsBot(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	c := f.invited("C", "CCC")
	project := newID(t)
	f.must(a, "project.create", map[string]any{"id": project, "name": "함께", "key": "RUN", "color": "blue"})
	for _, p := range []*party{b, c} {
		f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": project, "login": p.login})
	}
	f.must(c, "project.repo.set", map[string]any{"id": newID(t), "project_id": project, "runner_id": c.machine.id, "path": gitRepo(t)})
	f.must(c, "setting.set", map[string]any{"key": "max_running", "value": 10})
	stop := f.startMachine(c.machine, []string{"claude"}, nil)

	create := func(p *party, title string, fields map[string]any) string {
		t.Helper()
		id := newID(t)
		args := map[string]any{"id": id, "project_id": project, "title": title}
		for k, v := range fields {
			args[k] = v
		}
		f.must(p, "issue.create", args)
		return id
	}
	update := func(p *party, issue string, patch map[string]any) {
		t.Helper()
		f.must(p, "issue.update", map[string]any{"id": issue, "patch": patch})
	}
	runBy := func(issue string) string {
		return f.column(`SELECT run_by FROM issues WHERE id = ?`, issue)
	}
	idle := func(issue, after string) {
		t.Helper()
		time.Sleep(150 * time.Millisecond)
		if n := f.countRuns(issue); n != 0 {
			t.Fatalf("after %s, C's bot has %d runs", after, n)
		}
	}
	blocks := func(blocker, issue string) string {
		t.Helper()
		id := newID(t)
		f.must(c, "relation.create", map[string]any{"id": id, "issue_id": blocker, "other_id": issue, "type": "blocks"})
		return id
	}

	// Path 3: A moves C's bot's issue to todo. Nothing C does elsewhere starts it.
	first, second := create(c, "선행 1", nil), create(c, "선행 2", nil)
	issue := create(c, "C의 봇", map[string]any{"assignee_id": c.bot})
	blocks(first, issue)
	relation := blocks(second, issue)
	update(a, issue, map[string]any{"status": "todo"})
	if got := runBy(issue); got != "" {
		t.Fatalf("A's todo left run_by %q", got)
	}
	update(c, first, map[string]any{"status": "done"})
	idle(issue, "C finished a blocker")
	f.must(c, "relation.delete", map[string]any{"id": relation})
	idle(issue, "C removed the last blocker")
	f.must(c, "bot.update", map[string]any{"id": c.bot, "patch": map[string]any{"enabled": false}})
	f.must(c, "bot.update", map[string]any{"id": c.bot, "patch": map[string]any{"enabled": true}})
	idle(issue, "C switched the bot back on")
	update(c, issue, map[string]any{"priority": 2})
	idle(issue, "C changed the priority")
	stop()
	stop = f.startMachine(c.machine, []string{"claude"}, nil)
	idle(issue, "C's runner came back")
	// "실행" sends todo again.
	update(c, issue, map[string]any{"status": "todo"})
	if got := runBy(issue); got != c.id {
		t.Fatalf("C's 실행 left run_by %q", got)
	}
	f.waitState(issue, "running")

	// Path 7: A choosing the effort for C's bot takes the allowance back too.
	blocker := create(c, "선행 3", nil)
	chosen := create(c, "effort", map[string]any{"assignee_id": c.bot, "status": "todo", "blocked_by": []string{blocker}})
	if got := runBy(chosen); got != c.id {
		t.Fatalf("C's own todo has run_by %q", got)
	}
	update(a, chosen, map[string]any{"assign_effort": "high"})
	if got := runBy(chosen); got != "" {
		t.Fatalf("A's effort left run_by %q", got)
	}
	update(c, blocker, map[string]any{"status": "done"})
	idle(chosen, "C finished the blocker after A's effort")
	update(c, chosen, map[string]any{"status": "todo"})
	if run := f.waitState(chosen, "running"); run.Effort.String != "high" {
		t.Fatalf("C's run has effort %q", run.Effort.String)
	}

	// C's allowance holds: B finishing the blocker starts C's issue.
	blocker = create(b, "B의 선행", nil)
	allowed := create(c, "허락됨", map[string]any{"assignee_id": c.bot, "status": "todo", "blocked_by": []string{blocker}})
	idle(allowed, "C's todo behind a blocker")
	update(b, blocker, map[string]any{"status": "done"})
	f.waitState(allowed, "running")

	// A run its runner has not taken is dropped when A edits what the bot
	// reads; the runner coming back does not start it again.
	stop()
	queued := create(c, "대기", map[string]any{"assignee_id": c.bot, "status": "todo"})
	if run := f.run(queued); run.State != "queued" {
		t.Fatalf("C's run without C's runner is %s", run.State)
	}
	update(a, queued, map[string]any{"description": "A가 고친 설명"})
	if run := f.run(queued); run.State != "canceled" || runBy(queued) != "" {
		t.Fatalf("C's queued run after A's edit is %s, run_by %q", run.State, runBy(queued))
	}
	f.startMachine(c.machine, []string{"claude"}, nil)
	time.Sleep(150 * time.Millisecond)
	if n, run := f.countRuns(queued), f.run(queued); n != 1 || run.State != "canceled" {
		t.Fatalf("C's runner back: %d runs, last %s", n, run.State)
	}
	update(c, queued, map[string]any{"status": "todo"})
	f.waitState(queued, "running")

	// Nobody else sets it, and a client cannot name it.
	for _, p := range []*party{a, b} {
		if got := f.try(p, "issue.create", map[string]any{"id": newID(t), "project_id": project, "title": "직접", "run_by": c.id}); got == "" {
			t.Errorf("%s naming run_by on create was taken", p.name)
		}
		if got := f.try(p, "issue.update", map[string]any{"id": issue, "patch": map[string]any{"run_by": p.id}}); got == "" {
			t.Errorf("%s naming run_by on update was taken", p.name)
		}
	}
}

// Each bot runs with its owner's run settings (SPEC §6.1, §8.6, §13.5): what
// a member's runner receives carries nothing the owner or another member set.
// The project merges locally, which a project with members may (user's
// decision, 2026-12-04), and a member's bot runs on that member's runner.
func TestRunSettingsAreTheBotOwners(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	c := f.invited("C", "CCC")
	if got := f.column(`SELECT merge_via FROM projects WHERE id = ?`, a.project); got != "local" {
		t.Fatalf("A's project merges by %s, want local", got)
	}
	for _, p := range []*party{b, c} {
		f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": a.project, "login": p.login})
	}
	f.must(b, "project.repo.set", map[string]any{"id": newID(t), "project_id": a.project, "runner_id": b.machine.id, "path": gitRepo(t)})
	// Scope deploy bots are told the commands in their first message.
	for _, p := range []*party{a, b} {
		f.must(p, "bot.update", map[string]any{"id": p.bot, "patch": map[string]any{"scope": "deploy"}})
	}
	f.must(a, "run_setting.set", map[string]any{"project_id": a.project, "patch": map[string]any{
		"approve": false, "test_cmd": "touch a-test", "deploy_cmd": "touch a-deploy", "push_after_merge": true}})
	f.must(c, "run_setting.set", map[string]any{"project_id": a.project, "patch": map[string]any{
		"approve": false, "test_cmd": "touch c-test", "deploy_cmd": "touch c-deploy", "push_after_merge": true}})

	// first starts a run of p's bot and answers the first message p's runner got.
	first := func(p *party, title string) string {
		t.Helper()
		issue := newID(t)
		f.must(p, "issue.create", map[string]any{"id": issue, "project_id": a.project, "title": title, "status": "todo", "assignee_id": p.bot})
		run := f.waitState(issue, "running")
		if run.RunnerID.String != p.machine.id {
			t.Fatalf("%s's run went to runner %s, want %s", p.name, run.RunnerID.String, p.machine.id)
		}
		for _, term := range p.machine.tool.Terminals() {
			if term.Job.Run == run.ID {
				return term.Job.Message
			}
		}
		t.Fatalf("%s's runner started no terminal for run %s", p.name, run.ID)
		return ""
	}
	check := func(who, message string, want, never []string) {
		t.Helper()
		for _, s := range want {
			if !strings.Contains(message, s) {
				t.Errorf("%s's first message lacks %q:\n%s", who, s, message)
			}
		}
		for _, s := range never {
			if strings.Contains(message, s) {
				t.Errorf("%s's first message has %q:\n%s", who, s, message)
			}
		}
	}
	others := []string{"a-test", "a-deploy", "c-test", "c-deploy"}

	// B set nothing: B's bot waits for review, with no command and no push.
	check("B with no settings", first(b, "B의 봇, 기본값"),
		[]string{"확인자가 승인하면", "배포하지 않는다.", "push하지 않는다."}, append(others, "테스트 명령"))

	// B's own settings, and nobody else's.
	f.must(b, "run_setting.set", map[string]any{"project_id": a.project, "patch": map[string]any{"approve": false, "test_cmd": "touch b-test"}})
	check("B", first(b, "B의 봇, 자기 설정"),
		[]string{"테스트하고 머지한 뒤 `mt done`", "테스트 명령: `touch b-test`", "배포하지 않는다.", "push하지 않는다."}, others)

	// The owner's bot keeps the owner's.
	check("A", first(a, "A의 봇"),
		[]string{"테스트하고 머지하고 push하고 배포한 뒤", "테스트 명령: `touch a-test`", "배포 명령: `touch a-deploy`", "push한다."},
		[]string{"b-test", "c-test", "c-deploy"})

	// MCP's project list tells each account its own finish steps.
	for _, x := range []struct {
		p    *party
		want string
	}{{a, "승인 없이 머지 · 로컬 · 배포"}, {b, "승인 없이 머지 · 로컬"}} {
		session := f.mcpSession(x.p)
		out, isErr := callTool(t, session, "list_projects", map[string]any{})
		session.Close()
		var projects []map[string]any
		if isErr || json.Unmarshal([]byte(out), &projects) != nil {
			t.Fatalf("MCP list_projects for %s: %s", x.p.name, out)
		}
		for _, project := range projects {
			if project["key"] == a.key && (project["summary"] != x.want || project["approve"] != false) {
				t.Errorf("MCP list_projects for %s: %v, want %s", x.p.name, project, x.want)
			}
		}
	}

	// Nobody reaches another account's row: run_setting.set writes the asker's own.
	if got := f.column(`SELECT group_concat(account_id || '=' || COALESCE(deploy_cmd, '-'), ' ') FROM (SELECT account_id, deploy_cmd FROM run_settings
		WHERE project_id = ? AND deleted_at IS NULL ORDER BY account_id = ?, account_id = ?)`, a.project, b.id, c.id); got != a.id+"=touch a-deploy "+c.id+"=touch c-deploy "+b.id+"=-" {
		t.Errorf("run settings rows: %s", got)
	}

	// A member who leaves loses theirs, and comes back to the defaults.
	f.must(c, "project.leave", map[string]any{"id": a.project})
	if got := f.column(`SELECT deleted_at IS NOT NULL AND approve AND test_cmd IS NULL AND deploy_cmd IS NULL AND NOT push_after_merge
		FROM run_settings WHERE project_id = ? AND account_id = ?`, a.project, c.id); got != "1" {
		t.Errorf("C's run settings after leaving: %s", got)
	}
	f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": a.project, "login": c.login})
	f.must(c, "run_setting.set", map[string]any{"project_id": a.project, "patch": map[string]any{"approve": false}})
	if got := f.column(`SELECT approve || ' ' || COALESCE(test_cmd, '-') || ' ' || COALESCE(deploy_cmd, '-') || ' ' || push_after_merge || ' ' || (deleted_at IS NULL)
		FROM run_settings WHERE project_id = ? AND account_id = ?`, a.project, c.id); got != "0 - - 0 1" {
		t.Errorf("C's run settings after coming back: %s", got)
	}
}

// REST, mt and MCP name people by login and bots by name: a bot name means
// the asker's own bot, and a login outside the project reads like a login
// that does not exist (SPEC §8.7, §13.4). Lists of bots are the asker's own.
func TestMembersByNameOverREST(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	s := f.share(a, b)
	c := f.invited("C", "CCC")
	create := func(p *party, assignee string) (int, string) {
		return f.send(p, viaPerson, http.MethodPost, "/api/v1/issues", map[string]any{"project_id": s.key, "title": "이름으로", "assignee_id": assignee})
	}
	made := map[string]string{}
	for _, x := range []struct {
		p              *party
		assignee, want string
	}{{b, "claude-opus", b.bot}, {a, "claude-opus", a.bot}, {a, b.login, b.id}} {
		status, out := create(x.p, x.assignee)
		var issue map[string]any
		if status != http.StatusOK || json.Unmarshal([]byte(out), &issue) != nil || issue["assignee_id"] != x.want {
			t.Errorf("%s assigning %s: %d %s", x.p.name, x.assignee, status, out)
		}
		made[x.want], _ = issue["id"].(string)
	}
	// A person's login lists that person's issues and their bots'; a bot name only that bot's (SPEC §8.7).
	listed := func(p *party, assignee string) []string {
		t.Helper()
		var rows []map[string]any
		f.call(http.MethodGet, "/api/v1/issues?project=SHR&assignee="+assignee, p.person, nil, &rows)
		var ids []string
		for _, row := range rows {
			ids = append(ids, row["id"].(string))
		}
		slices.Sort(ids)
		return ids
	}
	sorted := func(ids ...string) []string { slices.Sort(ids); return ids }
	for _, x := range []struct {
		p        *party
		assignee string
		want     []string
	}{
		{a, b.login, sorted(made[b.id], made[b.bot], s.botIssueB)},
		{a, "claude-opus", sorted(made[a.bot], s.botIssueA)},
		{b, "claude-opus", sorted(made[b.bot], s.botIssueB)},
		{b, b.id, sorted(made[b.id], made[b.bot], s.botIssueB)},
		{b, a.bot, sorted(made[a.bot], s.botIssueA)},
	} {
		if got := listed(x.p, x.assignee); !slices.Equal(got, x.want) {
			t.Errorf("%s listing assignee %s: %v, want %v", x.p.name, x.assignee, got, x.want)
		}
	}
	mcpA := f.mcpSession(a)
	out, isErr := callTool(t, mcpA, "list_issues", map[string]any{"project": "SHR", "assignee": b.login})
	mcpA.Close()
	if isErr || !strings.Contains(out, made[b.bot]) || !strings.Contains(out, made[b.id]) || strings.Contains(out, made[a.bot]) {
		t.Errorf("MCP list_issues for B's login: %s", out)
	}
	// C's login is not in the project: the same answer as nobody's.
	status, out := create(a, c.login)
	ghostStatus, ghostOut := create(a, "nobody-here")
	if status != http.StatusBadRequest || status != ghostStatus || out != ghostOut {
		t.Errorf("assigning an outsider: %d %s; nobody: %d %s", status, out, ghostStatus, ghostOut)
	}
	// B lists the shared project's issues by key and by A's bot.
	if status, out := f.send(b, viaPerson, http.MethodGet, "/api/v1/issues?project=SHR", nil); status != http.StatusOK || !strings.Contains(out, s.issueA) {
		t.Errorf("B's list of SHR: %d %s", status, out)
	}
	session := f.mcpSession(b)
	defer session.Close()
	var bots []map[string]any
	if out, _ := callTool(t, session, "list_bots", map[string]any{}); json.Unmarshal([]byte(out), &bots) != nil || len(bots) != 2 || strings.Contains(out, a.bot) {
		t.Errorf("MCP list_bots for B: %s", out)
	}
	if out, isErr := callTool(t, session, "list_projects", map[string]any{}); isErr || !strings.Contains(out, s.key) || strings.Contains(out, a.key) {
		t.Errorf("MCP list_projects for B: %s", out)
	}
}

// An orchestrator gives sub-issues to its owner's bots only, and when
// another member took back the start of one it waits on, it hears why the
// sub-issue does not move (SPEC §8.2, §9).
func TestOrchestratorHearsWhenAMemberTookTheStartBack(t *testing.T) {
	f := &ownershipFixture{runnerFixture: newRunnerFixture(t, "review")}
	f.setRepo(reviewRepoPath(t))
	a := &party{name: "A", id: mutate.SeedActorID, person: f.human}
	b := f.invited("B", "BBB")
	f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": f.project, "login": b.login})
	f.mutate("setting.set", map[string]any{"key": "max_running", "value": 1})
	f.startRunner([]string{"claude"}, nil)
	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	address := orch.Terminal.String
	token := f.runToken(orch.ID)
	// It hands sub-issues to its owner's bots only (SPEC §9): B's bot is not
	// in what mt bot list reads, and naming it is refused.
	var boot struct {
		Rows map[string][]map[string]any `json:"rows"`
	}
	f.call(http.MethodGet, "/api/sync/bootstrap", token, nil, &boot)
	var bots []string
	for _, bot := range boot.Rows["bots"] {
		bots = append(bots, bot["actor_id"].(string))
	}
	if !slices.Contains(bots, seedBot) || slices.Contains(bots, b.bot) {
		t.Fatalf("the bots the orchestrator reads: %v", bots)
	}
	var refused map[string]any
	f.call(http.MethodPost, "/api/v1/issues", token, map[string]any{"project_id": "TEST", "parent_id": "TEST-1", "title": "B의 봇에게",
		"status": "todo", "assignee_id": b.bot}, &refused, http.StatusBadRequest)
	if refused["detail"] != "assignee must be a member or your bot" {
		t.Fatalf("assigning B's bot: %v", refused)
	}
	// The orchestrator holds the only slot, so its sub-issue waits in the queue.
	child := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})
	if got := f.run(child).State; got != "queued" {
		t.Fatalf("child %s", got)
	}
	f.must(b, "issue.update", map[string]any{"id": child, "patch": map[string]any{"description": "B가 덧붙인 설명"}})
	if got := f.run(child).State; got != "canceled" {
		t.Fatalf("child's queued run after B's edit is %s", got)
	}
	f.endTurn(address)
	want := "\n- TEST-2 봇 주인이 시작해야 함\n"
	eventually(t, func() bool {
		return slices.ContainsFunc(f.terminal(address).Delivered, func(s string) bool {
			return strings.HasPrefix(s, "하위 이슈가 스스로 진행되지 않는다.") && strings.Contains(s, want)
		})
	}, func() string { return fmt.Sprintf("no stall news with %q: %q", want, f.terminal(address).Delivered) })
}

// The first message names who wrote each piece of the issue (SPEC §8.7):
// the author under the title, the others who changed the description, and
// each comment's writer. A description edit leaves who, not what.
func TestFirstMessageNamesWhoWroteWhat(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	s := f.share(a, b)
	c := f.invited("C", "CCC")
	f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": s.id, "login": c.login})
	issue := newID(t)
	f.must(b, "issue.create", map[string]any{"id": issue, "project_id": s.id, "title": "B가 쓴 일", "description": "처음 설명"})
	f.must(b, "issue.update", map[string]any{"id": issue, "patch": map[string]any{"description": "B가 고친 설명"}})
	f.must(c, "issue.update", map[string]any{"id": issue, "patch": map[string]any{"description": "C가 고친 설명"}})
	f.must(b, "comment.create", map[string]any{"id": newID(t), "issue_id": issue, "body": "B의 댓글"})
	if status, r := f.apply(a, viaBot, "comment.create", map[string]any{"id": newID(t), "issue_id": issue, "body": "봇의 댓글"}); status != http.StatusOK || !r.OK {
		t.Fatalf("bot comment: %d %+v", status, r)
	}
	if got := f.column(`SELECT group_concat(actor_id || ' ' || COALESCE(from_value, '-') || ' ' || COALESCE(to_value, '-'), ', ')
		FROM (SELECT actor_id, from_value, to_value FROM activities WHERE issue_id = ? AND type = 'description' ORDER BY created_at, id)`, issue); got != b.id+" - -, "+c.id+" - -" {
		t.Fatalf("description activities: %s", got)
	}
	f.must(a, "issue.update", map[string]any{"id": issue, "patch": map[string]any{"assignee_id": a.bot, "status": "todo"}})
	run := f.waitState(issue, "running")
	var message string
	for _, term := range a.machine.tool.Terminals() {
		if term.Job.Run == run.ID {
			message = term.Job.Message
		}
	}
	lines := strings.Split(message, "\n")
	if len(lines) < 4 || lines[0] != s.key+"-"+f.column(`SELECT number FROM issues WHERE id = ?`, issue)+" B가 쓴 일" ||
		lines[1] != "작성: 민지 (@b-login) · 설명 고침: 민지 (@c-login)" || lines[3] != "C가 고친 설명" {
		t.Fatalf("first message:\n%s", message)
	}
	if !strings.Contains(message, "## 댓글\n- 민지 (@b-login): B의 댓글\n- claude-opus (봇): 봇의 댓글\n") {
		t.Fatalf("comments in the first message:\n%s", message)
	}
}
