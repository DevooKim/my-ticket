package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	mtsync "my-ticket/server/internal/sync"
)

// secrets are what one account's devices must never receive from another's:
// the IDs of all its synced rows, by table, and texts only it wrote.
type secrets struct {
	ids   map[string][]string
	texts []string
}

// writeSecrets puts texts only p writes into its name, project, issues,
// comment, label and bot instructions.
func (f *ownershipFixture) writeSecrets(p *party) []string {
	f.t.Helper()
	mark := func(what string) string { return what + "-" + p.name + "-" + rand.Text()[:12] }
	texts := []string{mark("이름"), mark("프로젝트"), mark("제목"), mark("설명"), mark("댓글"), mark("라벨"), mark("지시"), mark("명령")}
	f.must(p, "account.update", map[string]any{"name": texts[0]})
	f.must(p, "project.update", map[string]any{"id": p.project, "patch": map[string]any{"name": texts[1]}})
	f.must(p, "issue.update", map[string]any{"id": p.issue, "patch": map[string]any{"title": texts[2]}})
	// The edit also leaves a description activity, which names who and not what (SPEC §8.7).
	f.must(p, "issue.update", map[string]any{"id": p.other, "patch": map[string]any{"description": texts[3]}})
	f.must(p, "comment.create", map[string]any{"id": newID(f.t), "issue_id": p.issue, "body": texts[4]})
	f.must(p, "label.update", map[string]any{"id": p.label, "patch": map[string]any{"name": texts[5]}})
	f.must(p, "bot.update", map[string]any{"id": p.bot, "patch": map[string]any{"instructions": texts[6]}})
	// A member's commands in a shared project are theirs alone (SPEC §7.6).
	runProject := p.project
	if f.shared != nil {
		runProject = f.shared.id
	}
	f.must(p, "run_setting.set", map[string]any{"project_id": runProject, "patch": map[string]any{"test_cmd": texts[7]}})
	// Rows of 0.3.0 the scope must also keep: a description activity, and the
	// issue p's bot works on, which p allowed to start (issues.run_by).
	var described, allowed bool
	if err := f.conn.QueryRowContext(f.t.Context(), `SELECT EXISTS (SELECT 1 FROM activities WHERE issue_id = ? AND type = 'description'
		AND from_value IS NULL AND to_value IS NULL), EXISTS (SELECT 1 FROM issues WHERE run_by = ? AND project_id = ?)`, p.other, p.id, p.project).Scan(&described, &allowed); err != nil {
		f.t.Fatal(err)
	}
	if !described || !allowed {
		f.t.Fatalf("%s's rows: description activity %v, issue with run_by %v", p.name, described, allowed)
	}
	return texts
}

// rowsOf lists the IDs of every synced row of an account, by table. Every
// table a bootstrap carries must be here, so a new table cannot slip past.
func (f *ownershipFixture) rowsOf(p *party) map[string][]string {
	f.t.Helper()
	// A shared project, and the people and bots of the two accounts, are
	// for both to see; everything else stays the account's own.
	const projects = `SELECT id FROM projects WHERE owner_id = ?1 AND id IS NOT ?2`
	const issues = `SELECT id FROM issues WHERE project_id IN (` + projects + `)`
	const actors = `SELECT id FROM actors WHERE id = ?1 OR owner_id = ?1`
	queries := map[string]string{
		"actors":          actors,
		"bots":            `SELECT actor_id FROM bots WHERE actor_id IN (` + actors + `)`,
		"projects":        projects,
		"project_members": `SELECT id FROM project_members WHERE project_id IN (` + projects + `)`,
		"run_settings":    `SELECT id FROM run_settings WHERE account_id = ?1`,
		"project_repos":   `SELECT id FROM project_repos WHERE runner_id IN (SELECT id FROM runners WHERE owner_id = ?1)`,
		"issues":          issues,
		"labels":          `SELECT id FROM labels WHERE project_id IN (` + projects + `)`,
		"issue_labels":    `SELECT id FROM issue_labels WHERE issue_id IN (` + issues + `)`,
		"relations":       `SELECT id FROM relations WHERE issue_id IN (` + issues + `) OR other_id IN (` + issues + `)`,
		"comments":        `SELECT id FROM comments WHERE issue_id IN (` + issues + `)`,
		"attachments":     `SELECT id FROM attachments WHERE issue_id IN (` + issues + `)`,
		"activities":      `SELECT id FROM activities WHERE issue_id IN (` + issues + `)`,
		"runs":            `SELECT id FROM runs WHERE issue_id IN (` + issues + `)`,
		"notices":         `SELECT id FROM notices WHERE account_id = ?1`,
		"runners":         `SELECT id FROM runners WHERE owner_id = ?1`,
		"settings":        `SELECT id FROM settings WHERE account_id = ?1`,
	}
	shared := ""
	if f.shared != nil {
		shared = f.shared.id
		queries["actors"] = `SELECT id FROM actors WHERE 0`
		// A bot's row has its actor's ID; leaks looks for its settings instead.
		queries["bots"] = `SELECT actor_id FROM bots WHERE 0`
	}
	out := map[string][]string{}
	for table, q := range queries {
		out[table] = []string{}
		rows, err := f.conn.QueryContext(f.t.Context(), q, p.id, shared)
		if err != nil {
			f.t.Fatalf("%s: %v", table, err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				f.t.Fatal(err)
			}
			out[table] = append(out[table], id)
		}
		rows.Close()
		if len(out[table]) == 0 && !((table == "actors" || table == "bots") && shared != "") {
			f.t.Fatalf("%s has no %s rows to look for", p.name, table)
		}
	}
	return out
}

func (f *ownershipFixture) secretsOf(p *party) secrets {
	texts := f.writeSecrets(p)
	if f.shared != nil {
		// The account's name is for the other member to see.
		texts = texts[1:]
	}
	return secrets{ids: f.rowsOf(p), texts: texts}
}

// clean fails if text carries any of them's row IDs or texts.
func clean(t *testing.T, where, text string, them secrets) {
	t.Helper()
	for table, ids := range them.ids {
		for _, id := range ids {
			if strings.Contains(text, id) {
				t.Errorf("%s carries the other account's %s row %s", where, table, id)
			}
		}
	}
	for _, s := range them.texts {
		if strings.Contains(text, s) {
			t.Errorf("%s carries the other account's text %q", where, s)
		}
	}
}

// holds fails unless text carries the account's own main rows, so that a
// clean answer is not just an empty one.
func holds(t *testing.T, where, text string, me *party) {
	t.Helper()
	for _, id := range []string{me.id, me.bot, me.project, me.issue, me.comment, me.run, me.notice, me.machine.id, me.repo} {
		if !strings.Contains(text, id) {
			t.Errorf("%s lacks the account's own row %s", where, id)
		}
	}
}

// holdsSince is holds for a log read from the start, and for a log read
// from where joining a shared project started the account over, the
// account's own writes since.
func (f *ownershipFixture) holdsSince(t *testing.T, where, text string, me *party, mine secrets) {
	t.Helper()
	if f.shared == nil {
		holds(t, where, text, me)
		return
	}
	for _, s := range mine.texts {
		if !strings.Contains(text, s) {
			t.Errorf("%s lacks its own text %q", where, s)
		}
	}
}

// changesFrom reads /api/sync/changes from since to the end, as one text,
// and answers the last seq and the last change it saw.
func (f *ownershipFixture) changesFrom(me *party, cred credential, since int64) (text string, seq, last int64) {
	f.t.Helper()
	var b strings.Builder
	for {
		status, out := f.send(me, cred, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d", since), nil)
		var page mtsync.Page
		if status != http.StatusOK || json.Unmarshal([]byte(out), &page) != nil || page.Resync {
			f.t.Fatalf("changes for %s by %s: %d %s", me.name, cred, status, out)
		}
		b.WriteString(out)
		if n := len(page.Changes); n > 0 {
			last = page.Changes[n-1].Seq
		}
		if page.Seq == since {
			return b.String(), since, last
		}
		since = page.Seq
	}
}

type syncSocket struct {
	t  *testing.T
	ws *websocket.Conn
}

func (f *ownershipFixture) dialSync(me *party, cred credential, since int64) *syncSocket {
	f.t.Helper()
	headers := http.Header{}
	path := fmt.Sprintf("/api/sync/ws?since=%d", since)
	switch cred {
	case viaSession:
		headers.Add("Cookie", me.cookie.Name+"="+me.cookie.Value)
		path += "&account=" + me.id
	case viaPerson:
		headers.Set("Authorization", "Bearer "+me.person)
	case viaBot:
		headers.Set("Authorization", "Bearer "+me.botToken)
	case viaRun:
		headers.Set("Authorization", "Bearer "+me.runToken)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.server.URL, "http")+path, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		f.t.Fatalf("dial sync for %s by %s: %v", me.name, cred, err)
	}
	f.t.Cleanup(func() { ws.CloseNow() })
	return &syncSocket{t: f.t, ws: ws}
}

type syncMessage struct {
	T   string          `json:"t"`
	Seq int64           `json:"seq"`
	ID  string          `json:"id"`
	Row json.RawMessage `json:"row"`
}

// until reads messages until stop accepts one, and answers them all as text.
func (s *syncSocket) until(stop func(syncMessage) bool) string {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var b strings.Builder
	for {
		_, data, err := s.ws.Read(ctx)
		if err != nil {
			s.t.Fatalf("sync socket: %v after %s", err, b.String())
		}
		b.Write(data)
		b.WriteByte('\n')
		var msg syncMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			s.t.Fatal(err)
		}
		if stop(msg) {
			return b.String()
		}
	}
}

// leaks checks every way one account's devices sync against the rows of
// another (SPEC §7.6): bootstrap, the change log from 0, and a WebSocket
// catching up from 0 and then listening while the other account writes, its
// cursor still moving (§7.2).
func (f *ownershipFixture) leaks(me, them *party, mine, theirs secrets) {
	t := f.t
	for _, cred := range []credential{viaSession, viaPerson, viaBot, viaRun} {
		where := fmt.Sprintf("%s by %s", me.name, cred)
		status, boot := f.send(me, cred, http.MethodGet, "/api/sync/bootstrap", nil)
		if status != http.StatusOK {
			t.Fatalf("bootstrap %s: %d %s", where, status, boot)
		}
		var snapshot mtsync.Snapshot
		if err := json.Unmarshal([]byte(boot), &snapshot); err != nil {
			t.Fatal(err)
		}
		for table := range snapshot.Rows {
			if _, ok := theirs.ids[table]; !ok {
				t.Fatalf("bootstrap table %s is not checked: add it to rowsOf", table)
			}
		}
		clean(t, "bootstrap of "+where, boot, theirs)
		holds(t, "bootstrap of "+where, boot, me)
		if s := f.shared; s != nil {
			for _, id := range []string{s.id, s.member, s.issueA, s.issueB, s.commentA, s.runA, s.runB, them.id, them.bot} {
				if !strings.Contains(boot, id) {
					t.Errorf("bootstrap of %s lacks %s of the shared project", where, id)
				}
			}
		}
		for _, s := range mine.texts {
			if !strings.Contains(boot, s) {
				t.Errorf("bootstrap of %s lacks its own text %q", where, s)
			}
		}

		for _, row := range snapshot.Rows["bots"] {
			if strings.Contains(string(row), them.bot) {
				t.Errorf("bootstrap of %s carries the other account's bot settings: %s", where, row)
			}
		}
		// Joining a shared project started this account over; its log reads from there.
		var since int64
		if f.shared != nil {
			since = snapshot.Seq
			if err := f.conn.QueryRowContext(t.Context(), `SELECT resync_seq FROM accounts WHERE actor_id = ?`, me.id).Scan(&since); err != nil {
				t.Fatal(err)
			}
		}
		log, seq, last := f.changesFrom(me, cred, since)
		clean(t, "changes of "+where, log, theirs)
		f.holdsSince(t, "changes of "+where, log, me, mine)

		ws := f.dialSync(me, cred, since)
		caughtUp := ws.until(func(m syncMessage) bool { return m.T == "change" && m.Seq == last })
		clean(t, "WebSocket catch-up of "+where, caughtUp, theirs)
		f.holdsSince(t, "WebSocket catch-up of "+where, caughtUp, me, mine)

		// The other account writes: nothing of it reaches this account, yet
		// its cursor moves past it.
		issue := newID(t)
		f.must(them, "issue.create", map[string]any{"id": issue, "project_id": them.project, "title": theirs.texts[2] + "-새것"})
		f.must(them, "comment.create", map[string]any{"id": newID(t), "issue_id": them.issue, "body": theirs.texts[4] + "-새것"})
		f.must(them, "issue.update", map[string]any{"id": them.other, "patch": map[string]any{"status": "todo"}})
		f.must(them, "setting.set", map[string]any{"key": "max_running", "value": 3})
		_, afterThem := f.apply(them, viaPerson, "label.update", map[string]any{"id": them.label, "patch": map[string]any{"color": "green"}})
		theirs.ids["issues"] = append(theirs.ids["issues"], issue)
		status, out := f.send(me, cred, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d", seq), nil)
		var page mtsync.Page
		if status != http.StatusOK || json.Unmarshal([]byte(out), &page) != nil || len(page.Changes) != 0 || page.Seq < afterThem.Seq {
			t.Fatalf("changes for %s while %s writes: %s (their last seq %d)", where, them.name, out, afterThem.Seq)
		}
		// The socket's ping carries the cursor past them, with no change of theirs before it.
		heard := ws.until(func(m syncMessage) bool { return m.T == "ping" && m.Seq >= afterThem.Seq })
		// Then everything up to this account's next write is its own.
		mark := newID(t)
		f.must(me, "comment.create", map[string]any{"id": mark, "issue_id": me.issue, "body": "확인"})
		heard += ws.until(func(m syncMessage) bool { return m.ID == mark })
		clean(t, "live WebSocket of "+where, heard, theirs)
		for _, line := range strings.Split(heard, "\n") {
			var m syncMessage
			if strings.TrimSpace(line) == "" {
				continue
			}
			if json.Unmarshal([]byte(line), &m) != nil || m.T == "change" && m.Seq <= last {
				t.Errorf("live WebSocket of %s: %s", where, line)
			}
		}
	}

	// MCP tokens reach the board only through the tools.
	if status, _ := f.send(me, viaMCP, http.MethodGet, "/api/sync/bootstrap", nil); status != http.StatusUnauthorized {
		t.Fatalf("bootstrap with %s's MCP token: %d", me.name, status)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: f.server.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{me.mcpToken}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	for _, tool := range []string{"list_projects", "list_bots", "list_inbox"} {
		out, isErr := callTool(t, session, tool, map[string]any{})
		if isErr || nothing(out) {
			t.Fatalf("MCP %s for %s: %s", tool, me.name, out)
		}
		clean(t, "MCP "+tool+" of "+me.name, out, theirs)
		if strings.Contains(out, them.key) {
			t.Errorf("MCP %s for %s names %s's project: %s", tool, me.name, them.name, out)
		}
	}
}

// Nothing of one account reaches another's devices, by any credential and
// any way of syncing, in either direction (SPEC §7.6).
func TestSyncKeepsAccountsApart(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	// No sync socket is open yet; a quick ping shows the cursor moving.
	f.store.SetPingInterval(100 * time.Millisecond)
	ofA, ofB := f.secretsOf(a), f.secretsOf(b)
	t.Run("B from A", func(t *testing.T) { f.t = t; f.leaks(b, a, ofB, ofA) })
	t.Run("A from B", func(t *testing.T) { f.t = t; f.leaks(a, b, ofA, ofB) })
	t.Run("mt lists", func(t *testing.T) { f.t = t; f.mtLists(a, b) })
	t.Run("membership", func(t *testing.T) { f.t = t; f.membership(a, b) })
}

// Two accounts sharing a project get that project from each other, and
// nothing else: not the other projects, bot settings, runners, repository
// paths, inbox or run logs (SPEC §7.6, 0.3.0).
func TestSyncKeepsMembersToTheSharedProject(t *testing.T) {
	f, a, b := newOwnershipFixture(t)
	a.login = "a-login"
	if status, out := f.send(a, viaSession, http.MethodPost, "/api/me/login", map[string]string{"login": a.login, "name": a.name}); status != http.StatusOK {
		t.Fatalf("set A login: %d %s", status, out)
	}
	f.store.SetPingInterval(100 * time.Millisecond)
	f.shared = f.share(a, b)
	// People notices (assigned, mention, added) stay in their recipient's inbox only (MY-92).
	f.must(a, "issue.update", map[string]any{"id": f.shared.issueA, "patch": map[string]any{"assignee_id": b.id}})
	f.must(b, "issue.update", map[string]any{"id": f.shared.issueB, "patch": map[string]any{"assignee_id": a.id}})
	f.must(a, "comment.create", map[string]any{"id": newID(t), "issue_id": f.shared.issueA, "body": "@" + b.login + " 검토"})
	f.must(b, "comment.create", map[string]any{"id": newID(t), "issue_id": f.shared.issueB, "body": "@" + a.login + " 검토"})
	ofA, ofB := f.secretsOf(a), f.secretsOf(b)
	for _, id := range []string{f.shared.repoA, f.shared.repoB} {
		if !slices.Contains(ofA.ids["project_repos"], id) && !slices.Contains(ofB.ids["project_repos"], id) {
			t.Fatalf("the shared project's path %s is not looked for", id)
		}
	}
	t.Run("B from A", func(t *testing.T) { f.t = t; f.leaks(b, a, ofB, ofA) })
	t.Run("A from B", func(t *testing.T) { f.t = t; f.leaks(a, b, ofA, ofB) })
	t.Run("run logs", func(t *testing.T) {
		f.t = t
		for _, c := range []struct {
			p        *party
			own, not string
		}{{a, f.shared.runA, f.shared.runB}, {b, f.shared.runB, f.shared.runA}} {
			if status, out := f.send(c.p, viaPerson, http.MethodGet, "/api/runs/"+c.not+"/events", nil); status != http.StatusNotFound {
				t.Errorf("%s reading the other's run log: %d %s", c.p.name, status, out)
			}
			if status, out := f.send(c.p, viaPerson, http.MethodGet, "/api/runs/"+c.own+"/events", nil); status != http.StatusOK {
				t.Errorf("%s reading its own run log: %d %s", c.p.name, status, out)
			}
		}
	})
}

// mtLists runs the built mt against the server: each account's project list,
// bot list and inbox hold its own rows only.
func (f *ownershipFixture) mtLists(a, b *party) {
	t := f.t
	bin := filepath.Join(t.TempDir(), "mt")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../mt")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build mt: %v\n%s", err, out)
	}
	for _, c := range []struct{ me, them *party }{{a, b}, {b, a}} {
		env := append(os.Environ(), "MT_CONFIG_DIR="+t.TempDir(), "MT_STATE_DIR="+t.TempDir())
		mt := func(args ...string) string {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), bin, args...)
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("mt %v for %s: %v\n%s", args, c.me.name, err, out)
			}
			return string(out)
		}
		mt("login", "--url", f.server.URL, "--token", c.me.person)
		projects := mt("project", "list", "--json")
		if !strings.Contains(projects, c.me.key) || strings.Contains(projects, c.them.key) {
			t.Errorf("mt project list for %s: %s", c.me.name, projects)
		}
		var bots []map[string]any
		out := mt("bot", "list", "--json")
		if json.Unmarshal([]byte(out), &bots) != nil || len(bots) != 2 {
			t.Errorf("mt bot list for %s: %s", c.me.name, out)
		}
		for _, bot := range bots {
			if bot["actor_id"] == c.them.bot {
				t.Errorf("mt bot list for %s has %s's bot", c.me.name, c.them.name)
			}
		}
		inbox := mt("inbox", "--json")
		if !strings.Contains(inbox, c.me.key+"-") || strings.Contains(inbox, c.them.key+"-") {
			t.Errorf("mt inbox for %s: %s", c.me.name, inbox)
		}
	}
}

// membership adds B to A's project and takes it out again by hand, the way
// 0.3.0's member requests will, with the resync functions they will call
// (SPEC §7.7).
func (f *ownershipFixture) membership(a, b *party) {
	t := f.t
	_, seq, _ := f.changesFrom(b, viaPerson, 0)
	_, seqA, _ := f.changesFrom(a, viaPerson, 0)
	ws := f.dialSync(b, viaPerson, seq)
	member := newID(t)
	f.write(func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO project_members (id, project_id, actor_id, role) VALUES (?, ?, ?, 'member')`, member, a.project, b.id); err != nil {
			return err
		}
		if _, err := mtsync.Record(ctx, tx, "project_members", member, "put", "", a.id); err != nil {
			return err
		}
		return mtsync.ResyncMembers(ctx, tx, a.project)
	})
	ws.until(func(m syncMessage) bool { return m.T == "resync" })
	for _, c := range []struct {
		p     *party
		since int64
	}{{b, seq}, {a, seqA}} {
		status, out := f.send(c.p, viaPerson, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d", c.since), nil)
		if status != http.StatusOK || !strings.Contains(out, `"resync":true`) {
			t.Fatalf("%s's changes after B joins: %s", c.p.name, out)
		}
	}

	// B now gets A's project, A's person and bots by name, and A's run cut
	// down; not A's other project, bots' settings, runners, paths or inbox.
	snapshot := f.bootstrapOf(b)
	for _, id := range []string{a.project, a.issue, a.comment, a.label, a.relation, a.attachment, a.run, a.id, a.bot} {
		if !strings.Contains(snapshot.text, id) {
			t.Errorf("B's bootstrap as a member lacks %s", id)
		}
	}
	for _, id := range []string{f.project, a.notice, a.machine.id, a.repo} {
		if strings.Contains(snapshot.text, id) {
			t.Errorf("B's bootstrap as a member has %s", id)
		}
	}
	for _, row := range snapshot.Rows["bots"] {
		if strings.Contains(string(row), a.bot) {
			t.Errorf("B got A's bot settings: %s", row)
		}
	}
	var runs []map[string]any
	for _, raw := range snapshot.Rows["runs"] {
		var run map[string]any
		if err := json.Unmarshal(raw, &run); err != nil {
			t.Fatal(err)
		}
		runs = append(runs, run)
	}
	cut := false
	for _, run := range runs {
		if run["id"] != a.run {
			continue
		}
		cut = true
		if run["state"] == nil || run["bot_id"] != a.bot || run["issue_id"] == nil {
			t.Errorf("A's run for B lacks what members see: %v", run)
		}
		for _, column := range []string{"runner_id", "tool", "ade", "model", "effort", "branch", "base_branch", "terminal", "error", "feedback"} {
			if run[column] != nil {
				t.Errorf("A's run for B has %s = %v", column, run[column])
			}
		}
	}
	if !cut {
		t.Fatalf("B's bootstrap as a member has no run of A's: %v", runs)
	}
	if aSnap := f.bootstrapOf(a); !strings.Contains(aSnap.text, b.id) || strings.Contains(aSnap.text, b.project) || strings.Contains(aSnap.text, b.machine.id) {
		t.Errorf("A's bootstrap with B as a member: %s", aSnap.text)
	}

	// A's new writes in the project reach B live.
	ws = f.dialSync(b, viaPerson, snapshot.Seq)
	comment := newID(t)
	f.must(a, "comment.create", map[string]any{"id": comment, "issue_id": a.issue, "body": "멤버에게"})
	if heard := ws.until(func(m syncMessage) bool { return m.ID == comment }); !strings.Contains(heard, "멤버에게") {
		t.Fatalf("B did not hear A's comment: %s", heard)
	}

	// Taking B out: B starts over without A's project; A keeps seeing B as a former member.
	f.write(func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE project_members SET deleted_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, member); err != nil {
			return err
		}
		if _, err := mtsync.Record(ctx, tx, "project_members", member, "put", "", a.id); err != nil {
			return err
		}
		return mtsync.Resync(ctx, tx, b.id)
	})
	ws.until(func(m syncMessage) bool { return m.T == "resync" })
	after := f.bootstrapOf(b)
	for _, id := range []string{a.project, a.issue, a.comment, comment, a.run, a.id, a.bot} {
		if strings.Contains(after.text, id) {
			t.Errorf("B's bootstrap after leaving has %s", id)
		}
	}
	holds(t, "B's bootstrap after leaving", after.text, b)
	if aSnap := f.bootstrapOf(a); !strings.Contains(aSnap.text, b.id) {
		t.Errorf("A no longer sees B, a former member")
	}
	f.must(a, "comment.create", map[string]any{"id": newID(t), "issue_id": a.issue, "body": "나간 뒤"})
	if _, out := f.send(b, viaPerson, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d", after.Seq), nil); strings.Contains(out, "나간 뒤") {
		t.Errorf("B heard A's project after leaving: %s", out)
	}
}

type snapshotText struct {
	mtsync.Snapshot
	text string
}

func (f *ownershipFixture) bootstrapOf(p *party) snapshotText {
	f.t.Helper()
	status, out := f.send(p, viaPerson, http.MethodGet, "/api/sync/bootstrap", nil)
	var s snapshotText
	if status != http.StatusOK || json.Unmarshal([]byte(out), &s.Snapshot) != nil {
		f.t.Fatalf("bootstrap for %s: %d %s", p.name, status, out)
	}
	s.text = out
	return s
}

// write changes rows directly through the server's store, so its sockets wake.
func (f *ownershipFixture) write(apply func(context.Context, *sql.Tx) error) {
	f.t.Helper()
	ctx := f.t.Context()
	if err := f.store.Write(ctx, func(tx *sql.Tx) (bool, error) { return true, apply(ctx, tx) }); err != nil {
		f.t.Fatal(err)
	}
}
