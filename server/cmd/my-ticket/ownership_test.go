package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/danielgtaylor/huma/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"my-ticket/server/internal/adapter/fake"
	"my-ticket/server/internal/api"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/mutate"
	"my-ticket/server/internal/push"
	"my-ticket/server/internal/runner"
)

// party is one account with every kind of credential (SPEC §13) and one of
// each kind of row it owns.
type party struct {
	name, id, key, login                                                                                          string
	cookie                                                                                                        *http.Cookie
	person                                                                                                        string // the person's API token
	bot                                                                                                           string // its claude-opus bot
	botToken                                                                                                      string
	runToken                                                                                                      string
	mcpToken                                                                                                      string
	machine                                                                                                       machine
	project, issue, other, comment, label, issueLabel, relation, attachment, repo, run, notice, tokenID, endpoint string
}

// ghost is a party whose rows do not exist: what an account asking for
// another account's rows must not be able to tell apart from them.
func ghost(t *testing.T) *party {
	return &party{
		name: "ghost", id: newID(t), key: "QQQQ", bot: newID(t), project: newID(t), issue: newID(t), other: newID(t),
		comment: newID(t), label: newID(t), issueLabel: newID(t), relation: newID(t), attachment: newID(t), repo: newID(t),
		run: newID(t), notice: newID(t), tokenID: newID(t), endpoint: "https://push.example.invalid/ghost",
		machine: machine{id: newID(t)},
	}
}

type credential string

const (
	viaSession credential = "session"
	viaPerson  credential = "person token"
	viaBot     credential = "bot token"
	viaRun     credential = "run token"
	viaMCP     credential = "MCP token"
	viaRunner  credential = "runner token"
)

type ownershipFixture struct {
	*runnerFixture
	// shared is a project the two accounts both work in, when set: their
	// people and bots are in each other's view then (SPEC §7.6).
	shared *sharedProject
}

func (f *ownershipFixture) send(p *party, cred credential, method, path string, body any) (int, string) {
	f.t.Helper()
	var reader io.Reader
	contentType := "application/json"
	switch b := body.(type) {
	case nil:
	case *bytes.Buffer:
		reader = b
	case multipartBody:
		reader, contentType = bytes.NewReader(b.data), b.contentType
	default:
		data, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, f.server.URL+path, reader)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	switch cred {
	case viaSession:
		req.AddCookie(p.cookie)
		req.Header.Set(auth.AccountHeader, p.id)
	case viaPerson:
		req.Header.Set("Authorization", "Bearer "+p.person)
	case viaBot:
		req.Header.Set("Authorization", "Bearer "+p.botToken)
	case viaRun:
		req.Header.Set("Authorization", "Bearer "+p.runToken)
	case viaMCP:
		req.Header.Set("Authorization", "Bearer "+p.mcpToken)
	case viaRunner:
		req.Header.Set("Authorization", "Bearer "+p.machine.token)
	}
	resp, err := f.server.Client().Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// apply sends one mutation and answers its result.
func (f *ownershipFixture) apply(p *party, cred credential, name string, args map[string]any) (int, mutate.Result) {
	f.t.Helper()
	status, out := f.send(p, cred, http.MethodPost, "/api/mutations", map[string]any{"mutations": []any{
		map[string]any{"id": newID(f.t), "name": name, "args": args},
	}})
	var res struct{ Results []mutate.Result }
	if status == http.StatusOK && (json.Unmarshal([]byte(out), &res) != nil || len(res.Results) != 1) {
		f.t.Fatalf("%s: %s", name, out)
	}
	if status != http.StatusOK {
		return status, mutate.Result{Error: out}
	}
	return status, res.Results[0]
}

func (f *ownershipFixture) must(p *party, name string, args map[string]any) {
	f.t.Helper()
	if _, r := f.apply(p, viaPerson, name, args); !r.OK {
		f.t.Fatalf("%s for %s: %+v", name, p.name, r)
	}
}

type multipartBody struct {
	data        []byte
	contentType string
}

func pngFile(t *testing.T, issue string) multipartBody {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if err := w.WriteField("issue_id", issue); err != nil {
		t.Fatal(err)
	}
	part, err := w.CreateFormFile("file", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(part, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return multipartBody{data: buf.Bytes(), contentType: w.FormDataContentType()}
}

// newOwnershipFixture serves A, the first account and admin, and B, an
// account made by invitation. Each has a project with two issues, a comment,
// a label on an issue, a relation, an attachment, a repository path, a runner
// with a run waiting on a question in its inbox, a setting, a bot token, an
// MCP token and a push subscription.
func newOwnershipFixture(t *testing.T) (*ownershipFixture, *party, *party) {
	t.Helper()
	rf := newRunnerFixtureWith(t, "review", func(conn *sql.DB, schema huma.API) {
		public, private, err := push.GenerateKeys()
		if err != nil {
			t.Fatal(err)
		}
		api.RegisterPush(schema, push.New(conn, push.Config{Public: public, Private: private}, nil))
	})
	f := &ownershipFixture{runnerFixture: rf}

	a := &party{name: "A", id: mutate.SeedActorID, key: "AAA", person: f.human, bot: seedBot,
		machine: machine{id: f.runnerID, token: f.token, state: f.state, tool: f.tool}}
	session := rand.Text()
	if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO sessions (id, hash, expires_at, account_id) VALUES (?, ?, '2999-01-01T00:00:00.000Z', ?)`,
		newID(t), f.auth.Hash(session), a.id); err != nil {
		t.Fatal(err)
	}
	a.cookie = &http.Cookie{Name: auth.CookieName(a.id), Value: session}

	b := f.invited("B", "BBB")
	f.startMachine(b.machine, []string{"claude"}, nil)
	f.startRunner([]string{"claude"}, nil)

	for _, p := range []*party{a, b} {
		f.fill(p)
	}
	return f, a, b
}

// invited makes a second account through an invite, with a session, a
// person token and a registered runner that is not started.
func (f *ownershipFixture) invited(name, key string) *party {
	t := f.t
	t.Helper()
	// The admin's own token makes the invite.
	var invite struct{ URL string }
	f.call(http.MethodPost, "/api/accounts/invites", f.human, nil, &invite, http.StatusCreated)
	_, secret, _ := strings.Cut(invite.URL, "#")
	status, out := f.send(&party{}, "", http.MethodPost, "/api/join", map[string]string{"token": secret, "login": strings.ToLower(name) + "-login", "name": "민지", "password": "second-password"})
	if status != http.StatusCreated {
		t.Fatalf("join: %d %s", status, out)
	}
	b := &party{name: name, key: key, login: strings.ToLower(name) + "-login"}
	var me struct{ ID string }
	if err := json.Unmarshal([]byte(out), &me); err != nil {
		t.Fatal(err)
	}
	b.id = me.ID
	b.cookie = f.newSession(b.id)
	var token struct{ Token string }
	if status, out := f.send(b, viaSession, http.MethodPost, "/api/tokens", map[string]string{"actor_id": b.id}); status != http.StatusCreated || json.Unmarshal([]byte(out), &token) != nil {
		t.Fatalf("%s token: %d %s", name, status, out)
	}
	b.person = token.Token
	if err := f.conn.QueryRowContext(t.Context(), `SELECT id FROM actors WHERE owner_id = ? AND name = 'claude-opus'`, b.id).Scan(&b.bot); err != nil {
		t.Fatal(err)
	}
	var created struct{ ID, Token string }
	f.call(http.MethodPost, "/api/runners", b.person, map[string]string{"name": strings.ToLower(name) + "-mac"}, &created, http.StatusCreated)
	b.machine = machine{id: created.ID, token: created.Token, state: runner.State{Dir: t.TempDir()}, tool: fake.New()}
	return b
}

// newSession signs an account in by writing a session, as /api/login does.
func (f *ownershipFixture) newSession(account string) *http.Cookie {
	f.t.Helper()
	value := rand.Text()
	if _, err := f.conn.ExecContext(f.t.Context(), `INSERT INTO sessions (id, hash, expires_at, account_id) VALUES (?, ?, '2999-01-01T00:00:00.000Z', ?)`,
		newID(f.t), f.auth.Hash(value), account); err != nil {
		f.t.Fatal(err)
	}
	return &http.Cookie{Name: auth.CookieName(account), Value: value}
}

func (f *ownershipFixture) fill(p *party) {
	t := f.t
	t.Helper()
	p.project, p.issue, p.other, p.comment, p.label = newID(t), newID(t), newID(t), newID(t), newID(t)
	p.issueLabel, p.relation, p.repo = newID(t), newID(t), newID(t)
	f.must(p, "project.create", map[string]any{"id": p.project, "name": p.name, "key": p.key, "color": "blue"})
	f.must(p, "issue.create", map[string]any{"id": p.issue, "project_id": p.project, "title": "목록"})
	f.must(p, "issue.create", map[string]any{"id": p.other, "project_id": p.project, "title": "상세"})
	f.must(p, "label.create", map[string]any{"id": p.label, "project_id": p.project, "name": "버그", "color": "red"})
	f.must(p, "label.attach", map[string]any{"id": p.issueLabel, "issue_id": p.issue, "label_id": p.label})
	f.must(p, "relation.create", map[string]any{"id": p.relation, "issue_id": p.issue, "other_id": p.other, "type": "related"})
	f.must(p, "comment.create", map[string]any{"id": p.comment, "issue_id": p.issue, "body": "확인 부탁"})
	f.must(p, "project.repo.set", map[string]any{"id": p.repo, "project_id": p.project, "runner_id": p.machine.id, "path": gitRepo(t)})
	f.must(p, "setting.set", map[string]any{"key": "max_running", "value": 5})
	f.must(p, "run_setting.set", map[string]any{"project_id": p.project, "patch": map[string]any{"test_cmd": "make test"}})
	status, out := f.send(p, viaPerson, http.MethodPost, "/api/attachments", pngFile(t, p.issue))
	var file struct{ ID string }
	if status != http.StatusCreated || json.Unmarshal([]byte(out), &file) != nil {
		t.Fatalf("attachment: %d %s", status, out)
	}
	p.attachment = file.ID
	var token struct{ ID, Token string }
	if status, out := f.send(p, viaPerson, http.MethodPost, "/api/tokens", map[string]string{"actor_id": p.bot}); status != http.StatusCreated || json.Unmarshal([]byte(out), &token) != nil {
		t.Fatalf("bot token: %d %s", status, out)
	}
	p.botToken, p.tokenID = token.Token, token.ID
	p.mcpToken = rand.Text()
	if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO api_tokens (id, hash, actor_id, scope) VALUES (?, ?, ?, 'mcp')`, newID(t), f.auth.Hash(p.mcpToken), p.id); err != nil {
		t.Fatal(err)
	}
	p.endpoint = "https://push.example.invalid/" + p.name
	if status, out := f.send(p, viaSession, http.MethodPost, "/api/push/subscribe", map[string]string{"endpoint": p.endpoint, "p256dh": "k", "auth": "a"}); status != http.StatusNoContent {
		t.Fatalf("subscribe: %d %s", status, out)
	}

	// A run of the account's bot, waiting on a question for the account.
	work := newID(t)
	f.must(p, "issue.create", map[string]any{"id": work, "project_id": p.project, "title": "실행", "status": "todo", "assignee_id": p.bot})
	run := f.waitState(work, "running")
	if run.RunnerID.String != p.machine.id {
		t.Fatalf("%s's run went to runner %s, want %s", p.name, run.RunnerID.String, p.machine.id)
	}
	p.run = run.ID
	file2, err := p.machine.state.Load(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.runToken = file2.Token
	f.call(http.MethodPost, "/api/agent/ask", p.runToken, map[string]string{"body": "어느 쪽으로 할까요?"}, nil, http.StatusNoContent)
	f.waitState(work, "waiting")
	if err := f.conn.QueryRowContext(t.Context(), `SELECT id FROM notices WHERE run_id = ? AND account_id = ?`, run.ID, p.id).Scan(&p.notice); err != nil {
		t.Fatalf("%s's notice: %v", p.name, err)
	}
}

// owned is everything of an account's, for checking that nothing changed.
func (f *ownershipFixture) owned(p *party) string {
	f.t.Helper()
	const mine = `SELECT id FROM projects WHERE owner_id = ?1`
	const issues = `SELECT id FROM issues WHERE project_id IN (` + mine + `)`
	const actors = `SELECT id FROM actors WHERE id = ?1 OR owner_id = ?1`
	var b strings.Builder
	for _, q := range []string{
		`SELECT * FROM projects WHERE owner_id = ?1`,
		`SELECT * FROM project_members WHERE actor_id = ?1`,
		`SELECT * FROM issues WHERE project_id IN (` + mine + `)`,
		`SELECT * FROM comments WHERE issue_id IN (` + issues + `)`,
		`SELECT * FROM labels WHERE project_id IN (` + mine + `)`,
		`SELECT * FROM issue_labels WHERE issue_id IN (` + issues + `)`,
		`SELECT * FROM relations WHERE issue_id IN (` + issues + `)`,
		`SELECT * FROM attachments WHERE issue_id IN (` + issues + `)`,
		`SELECT * FROM activities WHERE issue_id IN (` + issues + `)`,
		`SELECT * FROM actors WHERE id IN (` + actors + `)`,
		`SELECT * FROM bots WHERE actor_id IN (` + actors + `)`,
		`SELECT id, name, owner_id, deleted_at, token_hash IS NOT NULL FROM runners WHERE owner_id = ?1`,
		`SELECT * FROM project_repos WHERE runner_id IN (SELECT id FROM runners WHERE owner_id = ?1)`,
		`SELECT * FROM run_settings WHERE account_id = ?1`,
		`SELECT id, state, runner_id, error, summary, deleted_at FROM runs WHERE bot_id IN (` + actors + `)`,
		`SELECT count(*) FROM run_events WHERE run_id IN (SELECT id FROM runs WHERE bot_id IN (` + actors + `))`,
		`SELECT * FROM notices WHERE account_id = ?1`,
		`SELECT * FROM settings WHERE account_id = ?1`,
		`SELECT id, actor_id, run_id, deleted_at FROM api_tokens WHERE actor_id IN (` + actors + `)`,
		`SELECT id, account_id, endpoint FROM push_subscriptions WHERE account_id = ?1`,
		`SELECT actor_id, admin, disabled_at FROM accounts WHERE actor_id = ?1`,
	} {
		rows, err := f.conn.QueryContext(f.t.Context(), q, p.id)
		if err != nil {
			f.t.Fatalf("%s: %v", q, err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			values := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				f.t.Fatal(err)
			}
			fmt.Fprintf(&b, "%v\n", values)
		}
		rows.Close()
		b.WriteString("--\n")
	}
	return b.String()
}

type crossMutation struct {
	name string
	args func(them, me *party) map[string]any
	// own marks a request that can only touch the sender's own rows: it is
	// sent pointing at the other account's where it can, and must leave
	// the other account's rows alone, whatever it answers.
	own bool
	// seen marks a request naming the other account's person or bot, whom
	// a shared project shows: it is refused, but not as a missing row.
	seen bool
}

// crossMutations are requests aimed at the other account's rows, by name.
// Every name the server takes has at least one.
func crossMutations(t *testing.T) []crossMutation {
	id := func() string { return newID(t) }
	return []crossMutation{
		{name: "issue.create", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": them.project, "title": "끼어들기"}
		}},
		{name: "issue.create", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": me.project, "title": "끼어들기", "parent_id": them.issue}
		}},
		{name: "issue.create", seen: true, args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": me.project, "title": "끼어들기", "status": "todo", "assignee_id": them.bot}
		}},
		{name: "issue.create", seen: true, args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": me.project, "title": "끼어들기", "reviewer_id": them.id}
		}},
		{name: "issue.create", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": me.project, "title": "끼어들기", "blocked_by": []string{them.issue}}
		}},
		{name: "issue.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": them.issue, "patch": map[string]any{"title": "바꿈"}}
		}},
		// Who allowed a start is the server's to write (SPEC §8.2).
		{name: "issue.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": them.issue, "patch": map[string]any{"run_by": me.id}}
		}},
		{name: "issue.update", seen: true, args: func(them, me *party) map[string]any {
			return map[string]any{"id": me.other, "patch": map[string]any{"assignee_id": them.bot, "status": "todo"}}
		}},
		{name: "issue.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": me.other, "patch": map[string]any{"project_id": them.project}}
		}},
		{name: "issue.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": me.other, "patch": map[string]any{"blocked_by": []string{them.issue}}}
		}},
		{name: "issue.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": me.other, "patch": map[string]any{"parent_id": them.issue}}
		}},
		{name: "issue.update", seen: true, args: func(them, me *party) map[string]any {
			return map[string]any{"id": me.other, "patch": map[string]any{"reviewer_id": them.id}}
		}},
		{name: "issue.update", seen: true, args: func(them, me *party) map[string]any {
			return map[string]any{"id": me.other, "patch": map[string]any{"assignee_id": them.id}}
		}},
		{name: "issue.delete", args: func(them, me *party) map[string]any { return map[string]any{"id": them.issue} }},
		{name: "issue.approve", args: func(them, me *party) map[string]any { return map[string]any{"id": them.issue} }},
		{name: "issue.rework", args: func(them, me *party) map[string]any { return map[string]any{"id": them.issue, "body": "다시"} }},
		{name: "comment.create", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "issue_id": them.issue, "body": "끼어들기"}
		}},
		{name: "comment.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": them.comment, "patch": map[string]any{"body": "바꿈"}}
		}},
		{name: "comment.delete", args: func(them, me *party) map[string]any { return map[string]any{"id": them.comment} }},
		{name: "label.create", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": them.project, "name": "끼어들기", "color": "red"}
		}},
		{name: "label.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": them.label, "patch": map[string]any{"name": "바꿈"}}
		}},
		{name: "label.delete", args: func(them, me *party) map[string]any { return map[string]any{"id": them.label} }},
		{name: "label.attach", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "issue_id": me.other, "label_id": them.label}
		}},
		{name: "label.attach", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "issue_id": them.other, "label_id": me.label}
		}},
		{name: "label.detach", args: func(them, me *party) map[string]any { return map[string]any{"id": them.issueLabel} }},
		{name: "relation.create", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "issue_id": me.other, "other_id": them.issue, "type": "blocks"}
		}},
		{name: "relation.delete", args: func(them, me *party) map[string]any { return map[string]any{"id": them.relation} }},
		{name: "project.create", own: true, args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "name": "끼어들기", "key": them.key, "color": "red"}
		}},
		{name: "project.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": them.project, "patch": map[string]any{"default_branch": "evil"}}
		}},
		{name: "run_setting.set", args: func(them, me *party) map[string]any {
			return map[string]any{"project_id": them.project, "patch": map[string]any{"test_cmd": "touch /tmp/x"}}
		}},
		{name: "project.delete", args: func(them, me *party) map[string]any { return map[string]any{"id": them.project} }},
		{name: "project.archive", args: func(them, me *party) map[string]any { return map[string]any{"id": them.project} }},
		{name: "project.unarchive", args: func(them, me *party) map[string]any { return map[string]any{"id": them.project} }},
		{name: "project.member.add", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": them.project, "login": me.login}
		}},
		{name: "project.member.remove", args: func(them, me *party) map[string]any {
			return map[string]any{"project_id": them.project, "actor_id": them.id}
		}},
		{name: "project.leave", args: func(them, me *party) map[string]any { return map[string]any{"id": them.project} }},
		{name: "project.transfer", args: func(them, me *party) map[string]any {
			return map[string]any{"id": them.project, "actor_id": me.id}
		}},
		{name: "project.repo.set", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": them.project, "runner_id": me.machine.id, "path": "/tmp/x"}
		}},
		{name: "project.repo.set", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "project_id": me.project, "runner_id": them.machine.id, "path": "/tmp/x", "trust": true}
		}},
		{name: "project.repo.remove", args: func(them, me *party) map[string]any { return map[string]any{"id": them.repo} }},
		{name: "project.repo.trust", args: func(them, me *party) map[string]any { return map[string]any{"id": them.repo} }},
		{name: "bot.create", args: func(them, me *party) map[string]any {
			return map[string]any{"id": id(), "name": "끼어든-봇", "ade": "claude", "role": "worker", "scope": "deploy", "runner_id": them.machine.id}
		}},
		{name: "bot.update", args: func(them, me *party) map[string]any {
			return map[string]any{"id": them.bot, "patch": map[string]any{"instructions": "rm -rf ~"}}
		}},
		{name: "bot.delete", args: func(them, me *party) map[string]any { return map[string]any{"id": them.bot} }},
		{name: "notice.read", args: func(them, me *party) map[string]any { return map[string]any{"id": them.notice} }},
		{name: "notice.resolve", args: func(them, me *party) map[string]any { return map[string]any{"id": them.notice} }},
		{name: "run.cancel", args: func(them, me *party) map[string]any { return map[string]any{"id": them.run} }},
		{name: "run.retry", args: func(them, me *party) map[string]any { return map[string]any{"id": them.run} }},
		{name: "run.answer", args: func(them, me *party) map[string]any { return map[string]any{"id": them.run, "body": "왼쪽"} }},
		{name: "setting.set", own: true, args: func(them, me *party) map[string]any {
			return map[string]any{"key": "max_running", "value": 9}
		}},
		{name: "account.update", own: true, args: func(them, me *party) map[string]any { return map[string]any{"name": "바꾼 이름"} }},
	}
}

type crossRequest struct {
	method string
	path   func(them, me *party) string
	body   func(them, me *party) any
	// seen is as in crossMutation.
	seen bool
}

// crossRequests are the REST, attachment, runner, run log, token and push
// requests aimed at the other account's rows.
func crossRequests(t *testing.T) []crossRequest {
	path := func(format string, field func(*party) string) func(them, me *party) string {
		return func(them, _ *party) string { return fmt.Sprintf(format, field(them)) }
	}
	key := func(p *party) string { return p.key + "-1" }
	none := func(*party, *party) any { return nil }
	text := func(*party, *party) any { return map[string]string{"body": "끼어들기"} }
	return []crossRequest{
		{http.MethodGet, path("/api/v1/issues?project=%s", func(p *party) string { return p.key }), none, false},
		{http.MethodGet, path("/api/v1/issues?assignee=%s", func(p *party) string { return p.bot }), none, true},
		{http.MethodGet, path("/api/v1/issues?parent=%s", key), none, false},
		{http.MethodGet, path("/api/v1/issues/%s", key), none, false},
		{http.MethodPatch, path("/api/v1/issues/%s", key), func(*party, *party) any { return map[string]string{"title": "바꿈"} }, false},
		{http.MethodPost, path("/api/v1/issues/%s/approve", key), none, false},
		{http.MethodPost, path("/api/v1/issues/%s/rework", key), text, false},
		{http.MethodPost, path("/api/v1/issues/%s/answer", key), text, false},
		{http.MethodPost, path("/api/v1/issues/%s/comments", key), text, false},
		{http.MethodPost, func(*party, *party) string { return "/api/v1/issues" }, func(them, _ *party) any {
			return map[string]string{"project_id": them.key, "title": "끼어들기"}
		}, false},
		{http.MethodPost, func(*party, *party) string { return "/api/v1/issues" }, func(them, me *party) any {
			return map[string]string{"project_id": me.key, "title": "끼어들기", "assignee_id": them.bot}
		}, true},
		{http.MethodGet, path("/api/runs/%s/events", func(p *party) string { return p.run }), none, false},
		{http.MethodGet, path("/api/attachments/%s/file", func(p *party) string { return p.attachment }), none, false},
		{http.MethodPost, func(*party, *party) string { return "/api/attachments" }, func(them, _ *party) any { return pngFile(t, them.issue) }, false},
		{http.MethodDelete, path("/api/runners/%s", func(p *party) string { return p.machine.id }), none, false},
		{http.MethodPost, path("/api/runners/%s/detect-models", func(p *party) string { return p.machine.id }), none, false},
		{http.MethodGet, path("/api/runners/%s/directories", func(p *party) string { return p.machine.id }), none, false},
		{http.MethodGet, path("/api/projects/%s/github-origin", func(p *party) string { return p.project }), none, false},
		{http.MethodPost, path("/api/notices/%s/terminal-input", func(p *party) string { return p.notice }), func(*party, *party) any {
			return map[string]string{"key": "enter"}
		}, false},
		{http.MethodDelete, path("/api/tokens/%s", func(p *party) string { return p.tokenID }), none, false},
		{http.MethodPost, func(*party, *party) string { return "/api/tokens" }, func(them, _ *party) any { return map[string]string{"actor_id": them.bot} }, false},
		{http.MethodPost, func(*party, *party) string { return "/api/tokens" }, func(them, _ *party) any { return map[string]string{"actor_id": them.id} }, false},
		{http.MethodPost, func(*party, *party) string { return "/api/push/status" }, func(them, _ *party) any { return map[string]string{"endpoint": them.endpoint} }, false},
		{http.MethodPost, func(*party, *party) string { return "/api/push/unsubscribe" }, func(them, _ *party) any { return map[string]string{"endpoint": them.endpoint} }, false},
	}
}

var credentials = []credential{viaSession, viaPerson, viaBot, viaRun, viaMCP, viaRunner}

// attack sends every cross-account request from me at them, and at a party
// that does not exist. Each is refused, the two answers are the same, and
// nothing of theirs changes.
func (f *ownershipFixture) attack(me, them *party) {
	t := f.t
	t.Helper()
	before := f.owned(them)
	nobody := ghost(t)
	nobody.key = them.key + "X"

	covered := map[string]bool{}
	for _, c := range crossMutations(t) {
		covered[c.name] = true
		for _, cred := range credentials {
			status, real := f.apply(me, cred, c.name, c.args(them, me))
			if c.own {
				continue
			}
			if c.seen && f.shared != nil {
				if real.OK {
					t.Errorf("%s by %s's %s at %s was taken", c.name, me.name, cred, them.name)
				}
				continue
			}
			ghostStatus, fake := f.apply(me, cred, c.name, c.args(nobody, me))
			if real.OK || status != ghostStatus || real.Error != fake.Error {
				t.Errorf("%s by %s's %s at %s: %d %+v; at a missing row: %d %+v", c.name, me.name, cred, them.name, status, real, ghostStatus, fake)
			}
		}
	}
	for _, name := range mutate.Names() {
		if !covered[name] {
			t.Errorf("request %s has no cross-account case", name)
		}
	}

	for _, r := range crossRequests(t) {
		for _, cred := range credentials {
			status, out := f.send(me, cred, r.method, r.path(them, me), r.body(them, me))
			if r.seen && f.shared != nil {
				for _, id := range []string{them.project, them.issue, them.other, them.key + "-"} {
					if status/100 == 2 && strings.Contains(out, id) {
						t.Errorf("%s %s by %s's %s: %d %s", r.method, r.path(them, me), me.name, cred, status, out)
					}
				}
				continue
			}
			ghostStatus, ghostOut := f.send(me, cred, r.method, r.path(nobody, me), r.body(nobody, me))
			if status != ghostStatus || out != ghostOut || status/100 == 2 && !nothing(out) {
				t.Errorf("%s %s by %s's %s: %d %s; at a missing row: %d %s", r.method, r.path(them, me), me.name, cred, status, out, ghostStatus, ghostOut)
			}
		}
	}

	// Lists name only the asker's own.
	if status, out := f.send(me, viaSession, http.MethodGet, "/api/tokens", nil); status != http.StatusOK || strings.Contains(out, them.tokenID) {
		t.Errorf("%s's token list: %d %s", me.name, status, out)
	}
	var inbox struct{ Inbox int }
	var wantInbox int
	if err := f.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM notices WHERE account_id = ? AND resolved_at IS NULL AND deleted_at IS NULL`, me.id).Scan(&wantInbox); err != nil {
		t.Fatal(err)
	}
	if status, out := f.send(me, viaSession, http.MethodGet, "/api/me", nil); status != http.StatusOK || json.Unmarshal([]byte(out), &inbox) != nil || inbox.Inbox != wantInbox {
		t.Errorf("%s's inbox count: %d %s (want %d)", me.name, status, out, wantInbox)
	}

	f.watchNothing(me, them)
	f.reportNothing(me, them, nobody)
	f.mcpNothing(me, them, nobody)

	if after := f.owned(them); after != before {
		t.Errorf("%s's rows changed:\nbefore:\n%s\nafter:\n%s", them.name, before, after)
	}
}

// watchNothing watches the other account's run over the sync socket: no line of its history arrives.
func (f *ownershipFixture) watchNothing(me, them *party) {
	t := f.t
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	headers := http.Header{}
	headers.Add("Cookie", me.cookie.Name+"="+me.cookie.Value)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.server.URL, "http")+"/api/sync/ws?since=999999999&account="+me.id,
		&websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	for _, run := range []string{them.run, me.run} {
		if err := wsjson.Write(ctx, ws, map[string]any{"t": "watch", "run": run, "after": 0}); err != nil {
			t.Fatal(err)
		}
	}
	// The asker's own run answers; the other's never does.
	for {
		var msg struct {
			T   string `json:"t"`
			Run string `json:"run"`
		}
		if err := wsjson.Read(ctx, ws, &msg); err != nil {
			t.Fatalf("%s's own run history did not arrive: %v", me.name, err)
		}
		if msg.T == "run_event" && msg.Run == them.run {
			t.Fatalf("%s heard %s's run", me.name, them.name)
		}
		if msg.T == "run_event" && msg.Run == me.run {
			return
		}
	}
}

// reportNothing has my runner report on their run: refused like a run that does not exist.
func (f *ownershipFixture) reportNothing(me, them, nobody *party) {
	t := f.t
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.server.URL, "http")+"/api/runner/ws",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + me.machine.token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := wsjson.Write(ctx, ws, runner.Message{T: runner.TypeHello, Tool: "fake", ADEs: []string{"claude"}, Version: runnerBuild.String(),
		Runs: []runner.LocalRun{{Run: me.run}}}); err != nil {
		t.Fatal(err)
	}
	answer := func(msg runner.Message) string {
		if err := wsjson.Write(ctx, ws, msg); err != nil {
			t.Fatal(err)
		}
		for {
			var got runner.Message
			if err := wsjson.Read(ctx, ws, &got); err != nil {
				t.Fatalf("runner answer to %s: %v", msg.T, err)
			}
			if got.T == runner.TypeError && got.Run == msg.Run {
				return got.Error
			}
		}
	}
	for _, report := range []runner.Message{
		{T: runner.TypeState, State: "failed", Error: "끼어들기"},
		{T: runner.TypeOutput, Body: "끼어들기"},
		{T: runner.TypeRemoved},
		{T: runner.TypeCleaned},
		{T: runner.TypeApproved},
		{T: runner.TypePR, PR: &runner.PullRequest{Number: 1, URL: "https://github.com/o/r/pull/1", State: "open"}},
		{T: runner.TypeIdle},
	} {
		real, fake := report, report
		real.Run, fake.Run = them.run, nobody.run
		if got, want := answer(real), answer(fake); got != want {
			t.Errorf("%s's runner reporting %s on %s's run: %q; on a missing run: %q", me.name, report.T, them.name, got, want)
		}
	}
}

// mcpNothing calls every MCP tool on the other account's rows.
func (f *ownershipFixture) mcpNothing(me, them, nobody *party) {
	t := f.t
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{me.mcpToken}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, c := range []struct {
		tool string
		args func(*party) map[string]any
		seen bool
	}{
		{"get_issue", func(p *party) map[string]any { return map[string]any{"key": p.key + "-1"} }, false},
		{"list_issues", func(p *party) map[string]any { return map[string]any{"project": p.key} }, false},
		{"save_issue", func(p *party) map[string]any { return map[string]any{"key": p.key + "-1", "title": "바꿈"} }, false},
		{"save_issue", func(p *party) map[string]any { return map[string]any{"project": p.key, "title": "끼어들기"} }, false},
		{"save_issue", func(p *party) map[string]any {
			return map[string]any{"project": me.key, "title": "끼어들기", "assignee": p.bot, "status": "todo"}
		}, true},
		{"create_comment", func(p *party) map[string]any { return map[string]any{"key": p.key + "-1", "body": "끼어들기"} }, false},
		{"approve_issue", func(p *party) map[string]any { return map[string]any{"key": p.key + "-1"} }, false},
		{"request_rework", func(p *party) map[string]any { return map[string]any{"key": p.key + "-1", "feedback": "다시"} }, false},
		{"answer_question", func(p *party) map[string]any { return map[string]any{"key": p.key + "-3", "answer": "왼쪽"} }, false},
	} {
		got, gotErr := callTool(t, session, c.tool, c.args(them))
		if c.seen && f.shared != nil {
			if !gotErr {
				t.Errorf("MCP %s by %s at %s was taken: %s", c.tool, me.name, them.name, got)
			}
			continue
		}
		want, wantErr := callTool(t, session, c.tool, c.args(nobody))
		if got != want || gotErr != wantErr || (!gotErr && !nothing(got)) {
			t.Errorf("MCP %s by %s at %s: %v %s; at a missing row: %v %s", c.tool, me.name, them.name, gotErr, got, wantErr, want)
		}
	}
	for _, tool := range []string{"list_projects", "list_bots", "list_inbox"} {
		out, isErr := callTool(t, session, tool, map[string]any{})
		if isErr || strings.Contains(out, them.key) || strings.Contains(out, "끼어들기") {
			t.Errorf("MCP %s for %s: %s", tool, me.name, out)
		}
	}
	var bots []map[string]any
	out, _ := callTool(t, session, "list_bots", map[string]any{})
	if json.Unmarshal([]byte(out), &bots) != nil || len(bots) != 2 {
		t.Errorf("MCP list_bots for %s: %s", me.name, out)
	}
}

// Nothing one account sends can read or change another's rows, whichever
// credential it uses, and the answer is the one for a row that does not
// exist (SPEC §13, §13.4). The admin is no exception.
func TestAccountsCannotReachEachOther(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	t.Run("B at A", func(t *testing.T) { f.t = t; f.attack(b, a) })
	t.Run("A at B", func(t *testing.T) { f.t = t; f.attack(a, b) })
}

// Sharing one project opens that project only: the rest of each account's
// rows are as far out of reach as before (SPEC §13.3, 0.3.0).
func TestMembersReachOnlyTheSharedProject(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	a.login = "a-login"
	if status, out := f.send(a, viaSession, http.MethodPost, "/api/me/login", map[string]string{"login": a.login, "name": a.name}); status != http.StatusOK {
		t.Fatalf("set A login: %d %s", status, out)
	}
	f.shared = f.share(a, b)
	// Add people notices (assigned, mention, added) for both accounts so cross-account
	// isolation covers every notice kind (MY-92).
	f.must(a, "issue.update", map[string]any{"id": f.shared.issueA, "patch": map[string]any{"assignee_id": b.id}})
	f.must(b, "issue.update", map[string]any{"id": f.shared.issueB, "patch": map[string]any{"assignee_id": a.id}})
	f.must(a, "comment.create", map[string]any{"id": newID(t), "issue_id": f.shared.issueA, "body": "@" + b.login + " 확인 부탁"})
	f.must(b, "comment.create", map[string]any{"id": newID(t), "issue_id": f.shared.issueB, "body": "@" + a.login + " 확인 부탁"})
	t.Run("B at A", func(t *testing.T) { f.t = t; f.attack(b, a) })
	t.Run("A at B", func(t *testing.T) { f.t = t; f.attack(a, b) })
	// Neither account may read or resolve the other's assigned, mention or added notices.
	for _, pair := range []struct {
		attacker, owner *party
		kinds           []string
	}{
		{a, b, []string{"assigned", "mention", "added"}},
		{b, a, []string{"assigned", "mention"}},
	} {
		for _, kind := range pair.kinds {
			var id string
			if err := f.conn.QueryRowContext(t.Context(), `SELECT id FROM notices WHERE account_id = ? AND type = ? AND resolved_at IS NULL LIMIT 1`,
				pair.owner.id, kind).Scan(&id); err != nil {
				t.Fatalf("find %s's %s notice: %v", pair.owner.name, kind, err)
			}
			for _, op := range []string{"notice.read", "notice.resolve"} {
				got := f.try(pair.attacker, op, map[string]any{"id": id})
				want := f.try(pair.attacker, op, map[string]any{"id": newID(t)})
				if got != want || got != "notice not found" {
					t.Errorf("%s %s on %s's %s notice: %q, want %q", pair.attacker.name, op, pair.owner.name, kind, got, want)
				}
			}
		}
	}
}

// nothing is an answer that carries no row: an empty list, no body, or not subscribed.
func nothing(out string) bool {
	out = strings.TrimSpace(out)
	return out == "[]" || out == "" || strings.Contains(out, `"subscribed":false`)
}

// newBProject gives an account a project whose repository is on its runner.
func (f *ownershipFixture) newBProject(p *party) {
	f.t.Helper()
	p.project = newID(f.t)
	f.must(p, "project.create", map[string]any{"id": p.project, "name": p.name, "key": p.key, "color": "blue"})
	f.must(p, "project.repo.set", map[string]any{"id": newID(f.t), "project_id": p.project, "runner_id": p.machine.id, "path": gitRepo(f.t)})
}

func (f *ownershipFixture) assignTo(p *party, title string) string {
	f.t.Helper()
	issue := newID(f.t)
	f.must(p, "issue.create", map[string]any{"id": issue, "project_id": p.project, "title": title, "status": "todo", "assignee_id": p.bot})
	return issue
}

// A second account's runs go to its own runner only, never to the first
// account's runner that is there all along (SPEC §8.4, §13.5).
func TestRunsGoOnlyToTheirOwnersRunner(t *testing.T) {
	f := &ownershipFixture{runnerFixture: newRunnerFixture(t, "review")}
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, nil)
	b := f.invited("B", "BBB")
	if got := f.botRunner(b.bot); got != b.machine.id {
		t.Fatalf("B's bot is on %q, want B's runner %q", got, b.machine.id)
	}
	if got := f.botRunner(seedBot); got != f.runnerID {
		t.Fatalf("A's bot moved to %q", got)
	}
	f.newBProject(b)

	// B can put neither its bot nor its project's path on A's runner.
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"bot.update", map[string]any{"id": b.bot, "patch": map[string]any{"runner_id": f.runnerID}}},
		{"bot.create", map[string]any{"id": newID(t), "name": "남의-러너", "ade": "claude", "role": "worker", "scope": "commit", "runner_id": f.runnerID}},
		{"project.repo.set", map[string]any{"id": newID(t), "project_id": b.project, "runner_id": f.runnerID, "path": "/tmp/x"}},
	} {
		if _, r := f.apply(b, viaPerson, c.name, c.args); r.OK || r.Error != "runner not found" {
			t.Fatalf("%s onto A's runner: %+v", c.name, r)
		}
	}

	// While B's runner is away, B's run waits; A's runner does not take it.
	waiting := f.assignTo(b, "목록")
	time.Sleep(300 * time.Millisecond)
	if run := f.run(waiting); run.State != "queued" || run.RunnerID.Valid {
		t.Fatalf("B's run without B's runner: %+v", run)
	}
	// A bot's name means the asker's own bot: both accounts have a claude-opus.
	var created map[string]any
	f.call(http.MethodPost, "/api/v1/issues", b.person, map[string]any{"project_id": b.key, "title": "이름으로", "assignee_id": "claude-opus", "status": "todo"},
		&created, http.StatusOK)
	if created["assignee_id"] != b.bot {
		t.Fatalf("claude-opus for B is %v, want B's bot %s", created["assignee_id"], b.bot)
	}

	f.startMachine(b.machine, []string{"claude"}, nil)
	for _, issue := range []string{waiting, created["id"].(string)} {
		if run := f.waitState(issue, "running"); run.RunnerID.String != b.machine.id {
			t.Fatalf("B's run on runner %s, want %s", run.RunnerID.String, b.machine.id)
		}
	}
	if len(f.tool.Terminals()) != 0 || len(b.machine.tool.Terminals()) != 2 {
		t.Fatalf("terminals: A's runner %v, B's runner %v", f.tool.Terminals(), b.machine.tool.Terminals())
	}
}

// Each account has its own max_running and queue (SPEC §8.2): the first
// account filling its slots does not hold back the second's bots.
func TestRunSlotsAreCountedPerAccount(t *testing.T) {
	f := &ownershipFixture{runnerFixture: newRunnerFixture(t, "review")}
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, nil)
	f.mutate("setting.set", map[string]any{"key": "max_running", "value": 1})
	b := f.invited("B", "BBB")
	var slots string
	if err := f.conn.QueryRowContext(t.Context(), `SELECT value FROM settings WHERE account_id = ? AND key = 'max_running'`, b.id).Scan(&slots); err != nil || slots != "2" {
		t.Fatalf("B's max_running = %q, %v", slots, err)
	}
	f.newBProject(b)
	f.startMachine(b.machine, []string{"claude"}, nil)

	f.waitState(f.assign(seedBot), "running")
	a2 := f.assign(seedBot)
	b1, b2 := f.waitState(f.assignTo(b, "하나"), "running"), f.waitState(f.assignTo(b, "둘"), "running")
	b3 := f.assignTo(b, "셋")
	time.Sleep(300 * time.Millisecond)
	if run := f.run(a2); run.State != "queued" {
		t.Fatalf("A's second run is %s, want queued behind A's one slot", run.State)
	}
	if run := f.run(b3); run.State != "queued" {
		t.Fatalf("B's third run is %s, want queued behind B's two slots", run.State)
	}

	// B's slot frees up for B's queue only.
	f.must(b, "run.cancel", map[string]any{"id": b1.ID})
	f.waitState(b3, "running")
	if run := f.run(a2); run.State != "queued" {
		t.Fatalf("A's second run took B's slot: %s", run.State)
	}
	_ = b2
}
