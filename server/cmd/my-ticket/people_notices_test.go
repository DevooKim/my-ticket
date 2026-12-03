package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type personNoticeRow struct {
	ID, Type, IssueID, ProjectID, ActorID, Body string
	Resolved                                    bool
}

func (f *ownershipFixture) accountNotices(account string) []personNoticeRow {
	f.t.Helper()
	rows, err := f.conn.QueryContext(f.t.Context(), `SELECT id, type, COALESCE(issue_id, ''), COALESCE(project_id, ''), COALESCE(actor_id, ''), body, resolved_at IS NOT NULL
		FROM notices WHERE account_id = ? AND deleted_at IS NULL ORDER BY created_at, id`, account)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []personNoticeRow
	for rows.Next() {
		var r personNoticeRow
		if err := rows.Scan(&r.ID, &r.Type, &r.IssueID, &r.ProjectID, &r.ActorID, &r.Body, &r.Resolved); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func filterKind(rows []personNoticeRow, kind string) []personNoticeRow {
	var out []personNoticeRow
	for _, r := range rows {
		if r.Type == kind {
			out = append(out, r)
		}
	}
	return out
}

// People notices (SPEC §11, MY-92): assigned, mention and added open only under
// their exact conditions and never for self-actions, bots assigned, non-members,
// already-notified mentions or removed members.
func TestPeopleNoticesConditions(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	a.login = "a-login"
	if status, out := f.send(a, viaSession, http.MethodPost, "/api/me/login", map[string]string{"login": a.login, "name": a.name}); status != http.StatusOK {
		t.Fatalf("set A login: %d %s", status, out)
	}
	c := f.invited("C", "CCC")
	outsider := f.invited("D", "DDD")

	project := newID(t)
	f.must(a, "project.create", map[string]any{"id": project, "name": "디자인 시스템", "key": "DS", "color": "blue",
		"merge_via": "github", "github_repo": "acme/ds"})

	// 1. added: adding B and C creates an added notice for each, with null issue_id and project_id set.
	f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": project, "login": b.login})
	f.must(a, "project.member.add", map[string]any{"id": newID(t), "project_id": project, "login": c.login})

	addedB := filterKind(f.accountNotices(b.id), "added")
	if len(addedB) != 1 || addedB[0].ProjectID != project || addedB[0].IssueID != "" || addedB[0].ActorID != a.id || addedB[0].Resolved {
		t.Fatalf("B's added notices = %+v", addedB)
	}
	if len(filterKind(f.accountNotices(a.id), "added")) != 0 {
		t.Fatalf("owner A got an added notice")
	}

	// 2. assigned:
	// - creating an issue assigned to B alerts B.
	i1 := newID(t)
	f.must(a, "issue.create", map[string]any{"id": i1, "project_id": project, "title": "로그인 속도 개선", "assignee_id": b.id})
	// - self-assigning on create does not alert A.
	i2 := newID(t)
	f.must(a, "issue.create", map[string]any{"id": i2, "project_id": project, "title": "내 할 일", "assignee_id": a.id})
	// - assigning own bot does not open an assigned notice.
	i3 := newID(t)
	f.must(a, "issue.create", map[string]any{"id": i3, "project_id": project, "title": "봇 작업", "assignee_id": a.bot})
	// - updating assignee to B alerts B; updating to same assignee does not.
	f.must(a, "issue.update", map[string]any{"id": i2, "patch": map[string]any{"assignee_id": b.id}})
	f.must(a, "issue.update", map[string]any{"id": i2, "patch": map[string]any{"assignee_id": b.id}})
	// - A's bot assigning to B alerts B (actor_id = A's bot), but A's bot assigning to A (owner) does not alert A.
	if status, res := f.apply(a, viaBot, "issue.update", map[string]any{"id": i3, "patch": map[string]any{"assignee_id": b.id}}); status != http.StatusOK || !res.OK {
		t.Fatalf("bot assign to B: %d %+v", status, res)
	}
	if status, res := f.apply(a, viaBot, "issue.update", map[string]any{"id": i1, "patch": map[string]any{"assignee_id": a.id}}); status != http.StatusOK || !res.OK {
		t.Fatalf("bot assign to A: %d %+v", status, res)
	}

	assignedB := filterKind(f.accountNotices(b.id), "assigned")
	if len(assignedB) != 3 {
		t.Fatalf("B's assigned notices = %+v, want 3", assignedB)
	}
	if assignedB[0].IssueID != i1 || assignedB[0].ActorID != a.id ||
		assignedB[1].IssueID != i2 || assignedB[1].ActorID != a.id ||
		assignedB[2].IssueID != i3 || assignedB[2].ActorID != a.bot {
		t.Fatalf("unexpected assigned notices for B: %+v", assignedB)
	}
	if got := filterKind(f.accountNotices(a.id), "assigned"); len(got) != 0 {
		t.Fatalf("A got assigned notices from self or own bot: %+v", got)
	}

	// 3. mention:
	// - mentioning B, self, an outsider, a nonexistent login, a code span, and an email-like token.
	commentID := newID(t)
	f.must(a, "comment.create", map[string]any{
		"id":       commentID,
		"issue_id": i1,
		"body":     "@" + b.login + " @" + b.login + " @" + a.login + " @" + outsider.login + " @nobody `" + "@" + c.login + "` mail@" + c.login + " 확인 부탁",
	})
	mentionsB := filterKind(f.accountNotices(b.id), "mention")
	if len(mentionsB) != 1 || mentionsB[0].IssueID != i1 || mentionsB[0].ActorID != a.id || !strings.Contains(mentionsB[0].Body, "@"+b.login) {
		t.Fatalf("B's mention notices = %+v", mentionsB)
	}
	if got := filterKind(f.accountNotices(a.id), "mention"); len(got) != 0 {
		t.Fatalf("A got self-mention: %+v", got)
	}
	if got := filterKind(f.accountNotices(outsider.id), "mention"); len(got) != 0 {
		t.Fatalf("outsider got mention: %+v", got)
	}
	if got := filterKind(f.accountNotices(c.id), "mention"); len(got) != 0 {
		t.Fatalf("C got mention from code/email: %+v", got)
	}

	// - editing the comment: B is already mentioned (no duplicate), C is newly mentioned (1 notice).
	f.must(a, "comment.update", map[string]any{
		"id":    commentID,
		"patch": map[string]any{"body": "@" + b.login + " @" + c.login + " 배포 전에 확인 부탁"},
	})
	if got := filterKind(f.accountNotices(b.id), "mention"); len(got) != 1 {
		t.Fatalf("editing comment duplicated B's mention: %+v", got)
	}
	mentionsC := filterKind(f.accountNotices(c.id), "mention")
	if len(mentionsC) != 1 || mentionsC[0].ActorID != a.id || mentionsC[0].Body != "@"+b.login+" @"+c.login+" 배포 전에 확인 부탁" {
		t.Fatalf("C's mention notices = %+v", mentionsC)
	}

	// 4. MCP list_inbox sees assigned, mention and added for B.
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{b.mcpToken}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	inboxJSON, isErr := callTool(t, session, "list_inbox", map[string]any{})
	if isErr {
		t.Fatalf("MCP list_inbox failed: %s", inboxJSON)
	}
	var inboxItems []map[string]any
	if err := json.Unmarshal([]byte(inboxJSON), &inboxItems); err != nil {
		t.Fatalf("decode MCP list_inbox: %v (%s)", err, inboxJSON)
	}
	seenTypes := map[string]bool{}
	for _, item := range inboxItems {
		kind, _ := item["type"].(string)
		seenTypes[kind] = true
		if kind == "added" && (item["project"] != "DS" || item["title"] != "디자인 시스템") {
			t.Fatalf("MCP added item = %+v", item)
		}
	}
	for _, want := range []string{"assigned", "mention", "added"} {
		if !seenTypes[want] {
			t.Errorf("MCP list_inbox missing %q: %s", want, inboxJSON)
		}
	}

	// 5. Resolving an added notice works.
	f.must(b, "notice.resolve", map[string]any{"id": addedB[0].ID})
	if resolved := filterKind(f.accountNotices(b.id), "added"); !resolved[0].Resolved {
		t.Fatalf("added notice did not resolve")
	}

	// 6. Removed member: removing C resolves C's open notices in the project (including added)
	// and mentioning C afterwards creates no notice.
	f.must(a, "project.member.remove", map[string]any{"project_id": project, "actor_id": c.id})
	for _, n := range f.accountNotices(c.id) {
		if (n.ProjectID == project || n.IssueID == i1) && !n.Resolved {
			t.Errorf("removed member C kept open notice: %+v", n)
		}
	}
	f.must(a, "comment.create", map[string]any{"id": newID(t), "issue_id": i1, "body": "@" + c.login + " 나간 뒤 멘션"})
	if got := filterKind(f.accountNotices(c.id), "mention"); len(got) != 1 {
		t.Fatalf("removed member C got a new mention notice: %+v", got)
	}
}
