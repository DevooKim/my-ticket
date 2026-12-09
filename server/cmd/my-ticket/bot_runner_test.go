package main

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"my-ticket/server/internal/adapter/fake"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	"my-ticket/server/internal/runner"
	mtsync "my-ticket/server/internal/sync"
)

// addMachine registers another runner. Its ID sorts after the fixture's
// runner, which is the one a runner-blind dispatcher would pick first.
func (f *runnerFixture) addMachine(name string) machine {
	f.t.Helper()
	var created struct{ ID, Token string }
	f.call(http.MethodPost, "/api/runners", f.human, map[string]string{"name": name}, &created, http.StatusCreated)
	return machine{id: created.ID, token: created.Token, state: runner.State{Dir: f.t.TempDir()}, tool: fake.New()}
}

func (f *runnerFixture) botRunner(bot string) string {
	f.t.Helper()
	var id *string
	if err := f.conn.QueryRow(`SELECT runner_id FROM bots WHERE actor_id = ?`, bot).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	if id == nil {
		return ""
	}
	return *id
}

func TestBotsRunOnlyOnTheirRunner(t *testing.T) {
	f := newRunnerFixture(t, "review")
	home := f.addMachine("home-server")
	f.setRepo(gitRepo(t))
	f.mutate("project.repo.set", map[string]any{"id": newID(t), "project_id": f.project, "runner_id": home.id, "path": gitRepo(t)})
	homeBot := newID(t)
	f.mutate("bot.create", map[string]any{"id": homeBot, "name": "server-opus", "ade": "claude", "role": "worker", "scope": "commit", "runner_id": home.id})
	if got := f.botRunner(seedBot); got != f.runnerID {
		t.Fatalf("seed bot runs on %q, want the first runner %q", got, f.runnerID)
	}
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	stopHome := f.startMachine(home, []string{"claude"}, make(chan finishCall, 1))

	mac := f.waitState(f.assign(seedBot), "running")
	server := f.waitState(f.assign(homeBot), "running")
	if mac.RunnerID.String != f.runnerID || server.RunnerID.String != home.id {
		t.Fatalf("runs went to %s and %s, want %s and %s", mac.RunnerID.String, server.RunnerID.String, f.runnerID, home.id)
	}
	if len(f.tool.Terminals()) != 1 || len(home.tool.Terminals()) != 1 || home.tool.Terminals()[0].Address != server.Terminal.String {
		t.Fatalf("terminals: first runner %v, home server %v", f.tool.Terminals(), home.tool.Terminals())
	}

	// While its runner is away the run waits in the queue; the other runner never takes it.
	stopHome()
	waiting := f.assign(homeBot)
	f.waitState(waiting, "queued")
	time.Sleep(300 * time.Millisecond)
	if run := f.run(waiting); run.State != "queued" || run.RunnerID.Valid {
		t.Fatalf("run of an away runner's bot: %s on %q", run.State, run.RunnerID.String)
	}
	f.startMachine(home, []string{"claude"}, make(chan finishCall, 1))
	if run := f.waitState(waiting, "running"); run.RunnerID.String != home.id {
		t.Fatalf("run started on %s, want the home server", run.RunnerID.String)
	}

	// A project without a path on the bot's runner fails at once and names the runner.
	other := newID(t)
	f.mutate("project.create", map[string]any{"id": other, "name": "Other", "key": "OTH", "color": "blue"})
	f.mutate("project.repo.set", map[string]any{"id": newID(t), "project_id": other, "runner_id": f.runnerID, "path": gitRepo(t)})
	issue := newID(t)
	f.mutate("issue.create", map[string]any{"id": issue, "project_id": other, "title": "x", "status": "todo", "assignee_id": homeBot})
	if run := f.waitState(issue, "failed"); run.Error.String != mutate.ReasonNoRepo+": home-server" {
		t.Fatalf("error %q", run.Error.String)
	}
}

func TestBotRunnerRules(t *testing.T) {
	f := newRunnerFixture(t, "review")
	home := f.addMachine("home-server")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude", "pi"}, make(chan finishCall, 1))
	f.startMachine(home, []string{"codex"}, nil)
	reject := func(name string, args map[string]any, want string) {
		t.Helper()
		if res := f.mutateAs(f.human, name, args); res.OK || !strings.HasPrefix(res.Error, want) {
			t.Fatalf("%s %v: %+v, want rejection %q", name, args, res, want)
		}
	}

	// Without a runner a bot goes to the one registered first.
	plain := newID(t)
	f.mutate("bot.create", map[string]any{"id": plain, "name": "plain", "ade": "pi", "role": "worker", "scope": "commit"})
	if got := f.botRunner(plain); got != f.runnerID {
		t.Fatalf("bot without a runner went to %q", got)
	}
	reject("bot.create", map[string]any{"id": newID(t), "name": "x", "ade": "claude", "role": "worker", "scope": "commit", "runner_id": home.id},
		"runner has no ADE: claude is not on home-server")
	reject("bot.update", map[string]any{"id": plain, "patch": map[string]any{"runner_id": home.id}}, "runner has no ADE: pi is not on home-server")
	reject("bot.update", map[string]any{"id": plain, "patch": map[string]any{"runner_id": newID(t)}}, "runner not found")
	f.mutate("bot.update", map[string]any{"id": plain, "patch": map[string]any{"runner_id": home.id, "ade": "codex"}})
	if got := f.botRunner(plain); got != home.id {
		t.Fatalf("moved bot runs on %q", got)
	}

	// A run mode is one of what the bot's ADE offers (MY-110), and a new ADE drops the old mode.
	reject("bot.update", map[string]any{"id": plain, "patch": map[string]any{"run_mode": "bypass"}}, "run mode is not offered by the ADE")
	reject("bot.update", map[string]any{"id": plain, "patch": map[string]any{"run_mode": "--x"}}, "run mode is not offered by the ADE")
	f.mutate("bot.update", map[string]any{"id": plain, "patch": map[string]any{"run_mode": "yolo"}})
	f.mutate("bot.update", map[string]any{"id": plain, "patch": map[string]any{"run_mode": nil}})
	f.mutate("bot.update", map[string]any{"id": seedBot, "patch": map[string]any{"run_mode": "bypass"}})

	// A bot with an open run stays where its worktree is, and the run starts in the bot's mode.
	run := f.waitState(f.assign(seedBot), "running")
	if mode := f.terminal(run.Terminal.String).Job.Mode; mode != "bypass" {
		t.Fatalf("run started in mode %q", mode)
	}
	reject("bot.update", map[string]any{"id": seedBot, "patch": map[string]any{"runner_id": home.id, "ade": "codex"}}, "cannot move a bot with an open run")
	// The switch alone never trips the ADE check.
	f.mutate("bot.update", map[string]any{"id": seedBot, "patch": map[string]any{"enabled": true}})
}

func TestSubIssueBotsStayOnTheParentsRunner(t *testing.T) {
	f := newRunnerFixture(t, "review")
	home := f.addMachine("home-server")
	f.setRepo(gitRepo(t))
	f.mutate("bot.create", map[string]any{"id": newID(t), "name": "server-opus", "ade": "claude", "role": "worker", "scope": "commit", "runner_id": home.id})
	f.startRunner([]string{"claude"}, nil)

	parent := f.assign(orchestratorBot)
	orch := f.waitState(parent, "running")
	token := f.runToken(orch.ID)

	// What mt issue create sends from the orchestrator's worktree.
	data, err := json.Marshal(map[string]any{"project_id": "TEST", "parent_id": "TEST-1", "status": "todo", "title": "목록 API", "assignee_id": "server-opus"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.server.URL+"/api/v1/issues", strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	const reason = "sub-issue bot runs on another runner: server-opus is on home-server, the parent issue's orchestrator is on test-runner"
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), reason) {
		t.Fatalf("sub-issue for another runner's bot: %d %s", resp.StatusCode, body)
	}
	child := f.subIssue(token, map[string]any{"title": "목록 API", "assignee_id": "claude-opus"})

	// People get the same answer: as the assignee of a sub-issue or of its parent.
	server := newID(t)
	if err := f.conn.QueryRow(`SELECT id FROM actors WHERE name = 'server-opus'`).Scan(&server); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"issue.create", map[string]any{"id": newID(t), "project_id": f.project, "title": "x", "parent_id": parent, "assignee_id": server}},
		{"issue.update", map[string]any{"id": child, "patch": map[string]any{"assignee_id": server}}},
		{"issue.update", map[string]any{"id": parent, "patch": map[string]any{"assignee_id": server}}},
	} {
		if res := f.mutateAs(f.human, tc.name, tc.args); res.OK || !strings.HasPrefix(res.Error, "sub-issue bot runs on another runner: ") {
			t.Fatalf("%s %v: %+v", tc.name, tc.args, res)
		}
	}
	// A person may take the sub-issue, and a bot on the same runner may too.
	f.mutate("issue.update", map[string]any{"id": child, "patch": map[string]any{"assignee_id": mutate.SeedActorID}})
	f.mutate("issue.update", map[string]any{"id": child, "patch": map[string]any{"assignee_id": seedBot}})
	// Nor can the sub-issue's bot leave for the other runner while the family is open.
	f.mutate("issue.update", map[string]any{"id": child, "patch": map[string]any{"status": "backlog"}})
	if res := f.mutateAs(f.human, "bot.update", map[string]any{"id": seedBot, "patch": map[string]any{"runner_id": home.id}}); res.OK ||
		!strings.HasPrefix(res.Error, "sub-issue bot runs on another runner: claude-opus is on home-server") {
		t.Fatalf("moving a sub-issue's bot: %+v", res)
	}
}

func TestFirstRunnerTakesTheBotsOfANewInstall(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	service := mutate.New(mtsync.New(conn))
	unplaced := func() int {
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM bots WHERE runner_id IS NULL AND deleted_at IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := unplaced(); n != 2 {
		t.Fatalf("a new install has %d bots without a runner, want the 2 seed bots", n)
	}
	first, second := newID(t), newID(t)
	if err := service.CreateRunner(ctx, first, "mac", mutate.SeedActorID, []byte("hash-1")); err != nil {
		t.Fatal(err)
	}
	if err := service.CreateRunner(ctx, second, "home", mutate.SeedActorID, []byte("hash-2")); err != nil {
		t.Fatal(err)
	}
	var onFirst, logged int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM bots WHERE runner_id = ?`, first).Scan(&onFirst); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM changes WHERE entity = 'bots' AND json_extract(row, '$.runner_id') = ?`, first).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	if unplaced() != 0 || onFirst != 2 || logged != 2 {
		t.Fatalf("after the first runner: %d unplaced, %d on it, %d logged", unplaced(), onFirst, logged)
	}
}

// An away runner's runs wait in the queue without a slot, so the other
// runner's bots still start up to max_running (SPEC §8.2).
func TestAwayRunnerLeavesSlotsToOthers(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.mutate("setting.set", map[string]any{"key": "max_running", "value": 2})
	home := f.addMachine("home-server")
	f.setRepo(gitRepo(t))
	f.mutate("project.repo.set", map[string]any{"id": newID(t), "project_id": f.project, "runner_id": home.id, "path": gitRepo(t)})
	homeBot := newID(t)
	f.mutate("bot.create", map[string]any{"id": homeBot, "name": "server-opus", "ade": "claude", "role": "worker", "scope": "commit", "runner_id": home.id})
	f.startRunner([]string{"claude"}, nil)

	queued := func(issues ...string) {
		t.Helper()
		for _, issue := range issues {
			if run := f.run(issue); run.State != "queued" || run.RunnerID.Valid {
				t.Fatalf("run %s: %s on %q, want queued", issue, run.State, run.RunnerID.String)
			}
		}
	}
	h1, h2 := f.assign(homeBot), f.assign(homeBot)
	m1 := f.waitState(f.assign(seedBot), "running")
	m2 := f.waitState(f.assign(seedBot), "running")
	m3 := f.assign(seedBot)
	time.Sleep(300 * time.Millisecond)
	queued(h1, h2, m3)

	// A run that reached starting before its runner took it gives the slot back.
	if _, err := f.conn.Exec(`UPDATE runs SET state = 'starting' WHERE issue_id = ?`, h1); err != nil {
		t.Fatal(err)
	}
	f.mutate("label.create", map[string]any{"id": newID(t), "project_id": f.project, "name": "wake", "color": "blue"})
	f.waitState(h1, "queued")

	// Back on line, the home server waits for a slot like everyone else, and
	// takes them in queue order: its runs came before m3.
	stopHome := f.startMachine(home, []string{"claude"}, nil)
	time.Sleep(300 * time.Millisecond)
	queued(h1, h2, m3)
	f.mutate("run.cancel", map[string]any{"id": m1.ID})
	if run := f.waitState(h1, "running"); run.RunnerID.String != home.id {
		t.Fatalf("h1 started on %q", run.RunnerID.String)
	}
	f.mutate("run.cancel", map[string]any{"id": m2.ID})
	f.waitState(h2, "running")
	time.Sleep(300 * time.Millisecond)
	queued(m3)

	// Running agents keep their slots while their runner is away: they still
	// work on that machine.
	stopHome()
	time.Sleep(300 * time.Millisecond)
	queued(m3)
	if f.run(h1).State != "running" || f.run(h2).State != "running" {
		t.Fatalf("away runner's runs: %s, %s", f.run(h1).State, f.run(h2).State)
	}

	f.mutate("run.cancel", map[string]any{"id": f.run(h1).ID})
	f.waitState(m3, "running")

	// Without a repository path on the away runner the run fails as soon as
	// it gets a slot, as when the runner is there.
	other := newID(t)
	f.mutate("project.create", map[string]any{"id": other, "name": "Other", "key": "OTH", "color": "blue"})
	issue := newID(t)
	f.mutate("issue.create", map[string]any{"id": issue, "project_id": other, "title": "x", "status": "todo", "assignee_id": homeBot})
	time.Sleep(300 * time.Millisecond)
	queued(issue)
	f.mutate("run.cancel", map[string]any{"id": f.run(h2).ID})
	if run := f.waitState(issue, "failed"); run.Error.String != mutate.ReasonNoRepo+": home-server" {
		t.Fatalf("error %q", run.Error.String)
	}
}
