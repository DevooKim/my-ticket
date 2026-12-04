package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"my-ticket/server/internal/runner"
)

// who answers every request with its own name, so a test can tell which
// server a command reached and with which token.
func who(t *testing.T, name string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/sync/bootstrap" {
			_, _ = w.Write([]byte(`{"rows":{}}`))
			return
		}
		_, _ = w.Write([]byte(`[{"key":"` + strings.ToUpper(name) + `-1","title":"from ` + name + `","status":"todo"}]`))
	}))
	t.Cleanup(server.Close)
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func workspaceCLI(t *testing.T) (*cli, *bytes.Buffer) {
	t.Helper()
	t.Setenv("MT_WORKSPACE", "")
	dir := t.TempDir()
	var out bytes.Buffer
	return &cli{
		in: strings.NewReader(""), out: &out, errout: &out, client: http.DefaultClient,
		configPath: filepath.Join(dir, "config", "config.toml"),
		stateDir:   filepath.Join(dir, "state"),
		home:       dir,
	}, &out
}

func writeConfig(t *testing.T, c *cli, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(c.configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.configPath, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func listed(t *testing.T, c *cli, out *bytes.Buffer, args ...string) string {
	t.Helper()
	out.Reset()
	if err := c.run(context.Background(), append([]string{"issue", "list"}, args...)); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String()
}

// Every existing command keeps working on a file written before workspaces.
func TestOldConfigShapeStillWorks(t *testing.T) {
	var mu sync.Mutex
	auth := map[string]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth[r.Method+" "+r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sync/bootstrap":
			_, _ = w.Write([]byte(`{"rows":{"projects":[{"id":"p1","key":"OLD","name":"Old","deleted_at":null}],"runners":[{"id":"r1","name":"mac","deleted_at":null}],"bots":[],"actors":[],"notices":[],"issues":[]}}`))
		case "/api/mutations":
			_, _ = w.Write([]byte(`{"results":[{"ok":true}]}`))
		case "/api/runners":
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"id":"r1","name":"mac","token":"minted-token"}`))
		case "/api/runner":
			_, _ = w.Write([]byte(`{"id":"r1","name":"mac"}`))
		default:
			_, _ = w.Write([]byte(`{"key":"OLD-1","title":"t","status":"todo","body":"b"}`))
		}
	}))
	defer server.Close()
	c, out := runnerCLI(t, server)
	t.Setenv("MT_WORKSPACE", "")
	writeConfig(t, c, "url = \""+server.URL+"\"\ntoken = \"old-token\"\n")
	ctx := context.Background()
	for _, args := range [][]string{
		{"issue", "list"}, {"issue", "show", "OLD-1"}, {"issue", "create", "--project", "OLD", "--title", "t"},
		{"issue", "update", "OLD-1", "--status", "todo"}, {"comment", "OLD-1", "hi"},
		{"bot", "list"}, {"project", "list"}, {"inbox"},
		{"approve", "OLD-1"}, {"rework", "OLD-1", "again"}, {"answer", "OLD-1", "yes"},
		{"project", "repo", "set", "OLD", t.TempDir(), "--runner", "mac"},
		{"runner", "register", "--tool", "fake", "--name", "mac"},
	} {
		for _, extra := range [][]string{nil, {"--json"}} {
			out.Reset()
			if err := c.run(ctx, append(append([]string{}, args...), extra...)); err != nil {
				t.Fatalf("%v: %v", args, err)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auth) < 12 {
		t.Fatalf("requests: %v", auth)
	}
	for call, token := range auth {
		want := "Bearer old-token"
		if call == "GET /api/runner" {
			want = "Bearer minted-token" // the runner checks the token it just minted
		}
		if token != want {
			t.Errorf("%s used %q", call, token)
		}
	}
	// The file is not rewritten by reading it.
	if got := readFile(t, c.configPath); !strings.HasPrefix(got, "url = ") {
		t.Fatalf("file changed: %q", got)
	}
	out.Reset()
	if err := c.run(ctx, []string{"workspace", "list"}); err != nil || !strings.Contains(out.String(), "default  127.0.0.1:") || !strings.Contains(out.String(), "[기본]") {
		t.Fatalf("list: %v %q", err, out.String())
	}
}

// mt runner keeps using the default login until MY-87 gives it --workspace:
// MT_WORKSPACE and folder rules are for the board commands.
func TestRunnerRegisterUsesTheDefaultLogin(t *testing.T) {
	var mu sync.Mutex
	var minted []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/runners":
			minted = append(minted, r.Header.Get("Authorization"))
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"id":"r1","name":"mac","token":"minted-token"}`))
		default:
			_, _ = w.Write([]byte(`{"id":"r1","name":"mac"}`))
		}
	}))
	defer server.Close()
	c, _ := runnerCLI(t, server)
	ctx := context.Background()
	for _, args := range [][]string{
		{"login", "--workspace", "main", "--url", server.URL, "--token", "main-token"},
		{"login", "--workspace", "other", "--url", "https://other.example.test", "--token", "other-token"},
		{"workspace", "dir", t.TempDir(), "other"},
	} {
		if err := c.run(ctx, args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	f, err := c.readWorkspaces()
	if err != nil || len(f.Dirs) != 1 {
		t.Fatalf("%v %+v", err, f)
	}
	t.Chdir(f.Dirs[0].Path)
	t.Setenv("MT_WORKSPACE", "other")
	if err := c.run(ctx, []string{"runner", "register", "--tool", "fake", "--name", "mac"}); err != nil {
		t.Fatal(err)
	}
	if len(minted) != 1 || minted[0] != "Bearer main-token" {
		t.Fatalf("minted with %q", minted)
	}
}

// A new write moves the old shape to the new one and keeps values mt does not know.
func TestOldConfigShapeMigratesWithoutLosingValues(t *testing.T) {
	c, _ := workspaceCLI(t)
	writeConfig(t, c, "# mine\nurl = \"https://old.example.test\"\ntoken = \"old-token\"\nnote = \"keep\"\n\n[extra]\nkey = \"value\"\n")
	if err := c.saveWorkspace("work", config{URL: "https://work.example.test/", Token: "work-token"}); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, c.configPath)
	for _, want := range []string{
		"default_workspace = \"default\"\n", "# mine\n", "note = \"keep\"\n", "[extra]\nkey = \"value\"\n",
		"[workspaces.default]\nurl = \"https://old.example.test\"\ntoken = \"old-token\"\n",
		"[workspaces.work]\nurl = \"https://work.example.test\"\ntoken = \"work-token\"\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
	if strings.HasPrefix(got, "url") || strings.Contains(got, "\nurl = \"https://old.example.test\"\ntoken = \"old-token\"\nnote") {
		t.Fatalf("old shape left on top:\n%s", got)
	}
	// Writing again changes nothing.
	f, err := c.readWorkspaces()
	if err != nil || f.render() != got {
		t.Fatalf("not stable: %v\n%s\n---\n%s", err, f.render(), got)
	}
	if info, err := os.Stat(c.configPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions %v %v", info, err)
	}
}

func TestLoginSavesNamedWorkspaces(t *testing.T) {
	c, out := workspaceCLI(t)
	ctx := context.Background()
	login := func(args ...string) error {
		return c.run(ctx, append([]string{"login"}, args...))
	}
	if err := login("--workspace", "personal", "--url", "https://one.example.test", "--token", "t1"); err != nil {
		t.Fatal(err)
	}
	if err := login("--workspace", "work", "--url", "https://two.example.test", "--token", "t2"); err != nil {
		t.Fatal(err)
	}
	f, err := c.readWorkspaces()
	if err != nil || f.Default != "personal" || len(f.Names) != 2 || f.Workspaces["work"].Token != "t2" {
		t.Fatalf("%v %+v", err, f)
	}
	// Without --workspace the default workspace is replaced, as before.
	if err := login("--url", "https://three.example.test", "--token", "t3"); err != nil {
		t.Fatal(err)
	}
	if f, _ = c.readWorkspaces(); f.Workspaces["personal"].Token != "t3" || f.Workspaces["work"].Token != "t2" {
		t.Fatalf("%+v", f)
	}
	for _, name := range []string{"", "Work", "a_b", "a b", "한글"} {
		if err := login("--workspace", name, "--url", "https://x.example.test", "--token", "t"); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	info, err := os.Stat(c.configPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions %v %v", info, err)
	}
	// A file mt cannot read is kept, not lost.
	writeConfig(t, c, "url = nope\n")
	if err := login("--url", "https://four.example.test", "--token", "t4"); err != nil {
		t.Fatal(err)
	}
	if readFile(t, c.configPath+".bak") != "url = nope\n" {
		t.Fatal("unreadable file not kept")
	}
	_ = out
}

// The five ways to choose, in order, against two real servers.
func TestWorkspaceSelectionOrder(t *testing.T) {
	personal, seenPersonal := who(t, "personal")
	work, seenWork := who(t, "work")
	c, out := workspaceCLI(t)
	// Real paths: a symlinked folder and the folder it points at must both match.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(root, "work")
	deepDir := filepath.Join(workDir, "deep", "er")
	plainDir := filepath.Join(root, "plain")
	for _, d := range []string{deepDir, plainDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(workDir, link); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, args := range [][]string{
		{"login", "--workspace", "personal", "--url", personal.URL, "--token", "tp"},
		{"login", "--workspace", "work", "--url", work.URL, "--token", "tw"},
		{"workspace", "dir", workDir, "work"},
		{"workspace", "dir", filepath.Join(deepDir), "personal"},
	} {
		if err := c.run(ctx, args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	t.Chdir(plainDir)

	t.Run("5 default ignores the removed environment variable", func(t *testing.T) {
		t.Setenv("MT_PROFILE", "work")
		if got := listed(t, c, out); !strings.Contains(got, "from personal") {
			t.Fatal(got)
		}
	})
	t.Run("4 folder rule, deepest wins, links resolve", func(t *testing.T) {
		t.Chdir(workDir)
		if got := listed(t, c, out); !strings.Contains(got, "from work") {
			t.Fatal(got)
		}
		t.Chdir(deepDir)
		if got := listed(t, c, out); !strings.Contains(got, "from personal") {
			t.Fatalf("longest path did not win: %s", got)
		}
		t.Chdir(link)
		if got := listed(t, c, out); !strings.Contains(got, "from work") {
			t.Fatalf("symlinked folder: %s", got)
		}
		// A folder that only shares a name prefix is outside the rule.
		sibling := filepath.Join(root, "work-other")
		if err := os.MkdirAll(sibling, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(sibling)
		if got := listed(t, c, out); !strings.Contains(got, "from personal") {
			t.Fatalf("prefix sibling matched: %s", got)
		}
	})
	t.Run("3 MT_WORKSPACE beats the folder rule", func(t *testing.T) {
		t.Chdir(workDir)
		t.Setenv("MT_WORKSPACE", "personal")
		if got := listed(t, c, out); !strings.Contains(got, "from personal") {
			t.Fatal(got)
		}
	})
	t.Run("2 --workspace beats MT_WORKSPACE, before or after the command", func(t *testing.T) {
		t.Setenv("MT_WORKSPACE", "personal")
		if got := listed(t, c, out, "--workspace", "work"); !strings.Contains(got, "from work") {
			t.Fatal(got)
		}
		out.Reset()
		if err := c.run(ctx, []string{"--workspace=work", "issue", "list"}); err != nil || !strings.Contains(out.String(), "from work") {
			t.Fatalf("%v %q", err, out.String())
		}
	})
	if len(seenPersonal()) == 0 || len(seenWork()) == 0 {
		t.Fatal("a server was never reached")
	}
	for _, token := range seenPersonal() {
		if token != "Bearer tp" {
			t.Fatalf("personal server got %q", token)
		}
	}
	for _, token := range seenWork() {
		if token != "Bearer tw" {
			t.Fatalf("work server got %q", token)
		}
	}
	t.Run("unknown name lists the choices", func(t *testing.T) {
		for _, args := range [][]string{{"issue", "list", "--workspace", "nope"}, {"workspace", "use", "nope"}, {"workspace", "dir", plainDir, "nope"}, {"workspace", "remove", "nope"}} {
			err := c.run(ctx, args)
			if err == nil || !strings.Contains(err.Error(), "없는 워크스페이스: nope") || !strings.Contains(err.Error(), "personal, work") {
				t.Errorf("%v: %v", args, err)
			}
		}
		t.Setenv("MT_WORKSPACE", "nope")
		if err := c.run(ctx, []string{"issue", "list"}); err == nil || !strings.Contains(err.Error(), "personal, work") {
			t.Errorf("MT_WORKSPACE: %v", err)
		}
	})
}

// Inside a run's worktree the run's token decides; no workspace can change that.
func TestRunTokenBeatsWorkspaces(t *testing.T) {
	runServer, seenRun := who(t, "run")
	other, seenOther := who(t, "other")
	c, out := workspaceCLI(t)
	ctx := context.Background()
	if err := c.run(ctx, []string{"login", "--workspace", "other", "--url", other.URL, "--token", "tother"}); err != nil {
		t.Fatal(err)
	}
	state := runner.State{Dir: t.TempDir()}
	worktree := state.Worktree("TEST-1")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := state.Save(runner.RunFile{Run: "0193a000-0000-7000-8000-000000000001", Issue: "TEST-1", URL: runServer.URL, Token: "run-token", Worktree: worktree}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(worktree)
	t.Setenv("MT_WORKSPACE", "other")
	for _, args := range [][]string{{"issue", "list", "--workspace", "other"}, {"--workspace", "nope", "issue", "list"}, {"issue", "list"}} {
		out.Reset()
		if err := c.run(ctx, args); err != nil || !strings.Contains(out.String(), "from run") {
			t.Fatalf("%v: %v %q", args, err, out.String())
		}
	}
	if len(seenOther()) != 0 {
		t.Fatalf("the workspace server was reached: %q", seenOther())
	}
	for _, token := range seenRun() {
		if token != "Bearer run-token" {
			t.Fatalf("token %q", token)
		}
	}
}

func TestWorkspaceCommands(t *testing.T) {
	c, out := workspaceCLI(t)
	ctx := context.Background()
	run := func(args ...string) error {
		out.Reset()
		return c.run(ctx, args)
	}
	for _, args := range [][]string{
		{"login", "--workspace", "personal", "--url", "https://ticket.example.test", "--token", "secret-one"},
		{"login", "--workspace", "work", "--url", "http://localhost:8123", "--token", "secret-two"},
	} {
		if err := c.run(ctx, args); err != nil {
			t.Fatal(err)
		}
	}
	workDir := filepath.Join(c.home, "Dev", "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := run("workspace", "dir", "~/Dev/work", "work"); err != nil {
		t.Fatal(err)
	}

	if err := run("workspace", "list"); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"personal  ticket.example.test  [기본]\n", "work  localhost:8123  폴더: ~/Dev/work\n"} {
		if !strings.Contains(text, want) {
			t.Fatalf("list %q missing %q", text, want)
		}
	}
	if err := run("workspace", "list", "--json"); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-one", "secret-two", "token"} {
		if strings.Contains(text+out.String(), secret) {
			t.Fatalf("list shows %q", secret)
		}
	}
	var rows []struct {
		Name, Host string
		Default    bool
		Dirs       []string
	}
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 2 || !rows[0].Default || rows[1].Default || len(rows[1].Dirs) != 1 || rows[0].Host != "ticket.example.test" {
		t.Fatalf("json %v %+v", err, rows)
	}

	// A rule for the same folder is replaced, however the folder is spelled.
	if err := run("workspace", "dir", workDir+"/", "personal"); err != nil {
		t.Fatal(err)
	}
	if f, _ := c.readWorkspaces(); len(f.Dirs) != 1 || f.Dirs[0].Workspace != "personal" {
		t.Fatalf("%+v", f.Dirs)
	}
	if err := run("workspace", "dir", "~/Dev/work", "work"); err != nil {
		t.Fatal(err)
	}

	// The default workspace cannot be removed; others can, with their rules.
	if err := run("workspace", "remove", "personal"); err == nil || !strings.Contains(err.Error(), "기본 워크스페이스") {
		t.Fatalf("removed the default: %v", err)
	}
	if err := run("workspace", "use", "work"); err != nil {
		t.Fatal(err)
	}
	if err := run("workspace", "remove", "work"); err == nil {
		t.Fatal("removed the new default")
	}
	if err := run("workspace", "use", "personal"); err != nil {
		t.Fatal(err)
	}
	if err := run("workspace", "remove", "work"); err != nil {
		t.Fatal(err)
	}
	if f, _ := c.readWorkspaces(); len(f.Dirs) != 0 || len(f.Names) != 1 || f.Default != "personal" {
		t.Fatalf("%+v", f)
	}

	// Rules can be removed by folder.
	if err := run("workspace", "dir", workDir, "personal"); err != nil {
		t.Fatal(err)
	}
	if err := run("workspace", "dir", "~/Dev/work", "--remove"); err != nil {
		t.Fatal(err)
	}
	if err := run("workspace", "dir", "--remove", "~/Dev/work"); err == nil {
		t.Fatal("removed a rule that is not there")
	}
	if f, _ := c.readWorkspaces(); len(f.Dirs) != 0 {
		t.Fatalf("%+v", f.Dirs)
	}
	for _, args := range [][]string{{"workspace"}, {"workspace", "list", "x"}, {"workspace", "use"}, {"workspace", "dir", "x"}, {"workspace", "dir", "x", "personal", "--remove"}, {"workspace", "list", "--bad", "1"}} {
		if err := run(args...); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	if err := run("workspace"); err == nil || !strings.Contains(err.Error(), "폴더 규칙은 mt가 어느 워크스페이스로 요청을 보낼지") {
		t.Fatalf("usage: %v", err)
	}
	if info, err := os.Stat(c.configPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions %v %v", info, err)
	}
	// No workspaces at all is not an error for list.
	empty, emptyOut := workspaceCLI(t)
	if err := empty.run(ctx, []string{"workspace", "list", "--json"}); err != nil || strings.TrimSpace(emptyOut.String()) != "[]" {
		t.Fatalf("%v %q", err, emptyOut.String())
	}
}

func TestRemovedProfileCLI(t *testing.T) {
	c, _ := workspaceCLI(t)
	writeConfig(t, c, "default = \"work\"\n\n[profiles.work]\nurl = \"https://ticket.example.test\"\ntoken = \"test-token\"\n")
	if f, err := c.readWorkspaces(); err != nil || len(f.Names) != 0 || f.Default != "" {
		t.Fatalf("old config was recognized: %+v, %v", f, err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"profile", "list"}, "unknown command"},
		{[]string{"issue", "list", "--profile=work"}, "unknown option --profile"},
		{[]string{"login", "--profile", "work"}, "unknown option --profile"},
		{[]string{"runner", "start", "--profile", "work"}, "unknown option --profile"},
	} {
		if err := c.run(t.Context(), tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: got %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestSkillShowsTheWorkspace(t *testing.T) {
	c, out := workspaceCLI(t)
	ctx := context.Background()
	// One workspace or none: no line, no login needed.
	if err := c.run(ctx, []string{"skill"}); err != nil || strings.HasPrefix(out.String(), "워크스페이스:") {
		t.Fatalf("%v %q", err, out.String())
	}
	login := func(name string) {
		t.Helper()
		if err := c.run(ctx, []string{"login", "--workspace", name, "--url", "https://" + name + ".example.test", "--token", "t-" + name}); err != nil {
			t.Fatal(err)
		}
	}
	login("personal")
	out.Reset()
	if err := c.run(ctx, []string{"skill"}); err != nil || strings.HasPrefix(out.String(), "워크스페이스:") {
		t.Fatalf("%v %q", err, out.String())
	}
	login("work")
	workDir := filepath.Join(c.home, "Dev", "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"workspace", "dir", "~/Dev/work", "work"}); err != nil {
		t.Fatal(err)
	}
	first := func(args ...string) string {
		t.Helper()
		out.Reset()
		if err := c.run(ctx, args); err != nil {
			t.Fatal(err)
		}
		return strings.SplitN(out.String(), "\n", 2)[0]
	}
	t.Chdir(c.home)
	if got := first("skill"); got != "워크스페이스: personal (기본)" {
		t.Fatal(got)
	}
	t.Chdir(workDir)
	if got := first("skill"); got != "워크스페이스: work (폴더 규칙 ~/Dev/work)" {
		t.Fatal(got)
	}
	if got := first("skill", "--workspace", "personal"); got != "워크스페이스: personal (--workspace)" {
		t.Fatal(got)
	}
	t.Setenv("MT_WORKSPACE", "personal")
	if got := first("skill"); got != "워크스페이스: personal (MT_WORKSPACE)" {
		t.Fatal(got)
	}
	if err := c.run(ctx, []string{"skill", "--workspace", "nope"}); err == nil || !strings.Contains(err.Error(), "personal, work") {
		t.Fatalf("unknown workspace: %v", err)
	}
}

func TestProjectRepoSetPrefersWorkspaceRunner(t *testing.T) {
	var mu sync.Mutex
	var runnerIDs []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/sync/bootstrap":
			_, _ = w.Write([]byte(`{"rows":{"projects":[{"id":"p1","key":"APP","name":"App","deleted_at":null}],"runners":[{"id":"r-default","name":"mac","deleted_at":null},{"id":"r-work","name":"mac-work","deleted_at":null}],"project_repos":[]}}`))
		case "/api/mutations":
			var body struct {
				Mutations []struct {
					Args struct {
						RunnerID string `json:"runner_id"`
					} `json:"args"`
				} `json:"mutations"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			if len(body.Mutations) == 1 {
				runnerIDs = append(runnerIDs, body.Mutations[0].Args.RunnerID)
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{"results":[{"ok":true}]}`))
		}
	}))
	defer server.Close()

	c, out := runnerCLI(t, server)
	t.Setenv("MT_WORKSPACE", "")
	ctx := context.Background()
	for _, args := range [][]string{
		{"login", "--workspace", "personal", "--url", server.URL, "--token", "tp"},
		{"login", "--workspace", "work", "--url", server.URL, "--token", "tw"},
	} {
		if err := c.run(ctx, args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if err := runner.SaveConfig(c.runnerPaths("").config, runner.Config{URL: server.URL, Token: "rt1", ID: "r-default", Name: "mac", Tool: "fake"}); err != nil {
		t.Fatal(err)
	}
	if err := runner.SaveConfig(c.runnerPaths("work").config, runner.Config{URL: server.URL, Token: "rt2", ID: "r-work", Name: "mac-work", Tool: "fake"}); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()

	// Workspace with a matching runners/NAME.toml picks that runner without --runner.
	out.Reset()
	if err := c.run(ctx, []string{"project", "repo", "set", "APP", repo, "--workspace", "work"}); err != nil {
		t.Fatalf("work workspace: %v", err)
	}
	// Workspace without a matching runners/NAME.toml falls back to runner.toml.
	out.Reset()
	if err := c.run(ctx, []string{"project", "repo", "set", "APP", repo, "--workspace", "personal"}); err != nil {
		t.Fatalf("personal workspace: %v", err)
	}
	// Explicit --runner still wins over the workspace runner.
	out.Reset()
	if err := c.run(ctx, []string{"project", "repo", "set", "APP", repo, "--workspace", "work", "--runner", "mac"}); err != nil {
		t.Fatalf("explicit runner: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"r-work", "r-default", "r-default"}
	if len(runnerIDs) != len(want) {
		t.Fatalf("runner IDs %v, want %v", runnerIDs, want)
	}
	for i := range want {
		if runnerIDs[i] != want[i] {
			t.Errorf("call %d used runner %q, want %q", i, runnerIDs[i], want[i])
		}
	}
}

func TestAuthFailureNamesWorkspaceWhenMultiple(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()

	c, _ := workspaceCLI(t)
	ctx := context.Background()
	if err := c.run(ctx, []string{"login", "--workspace", "personal", "--url", server.URL, "--token", "bad1"}); err != nil {
		t.Fatal(err)
	}
	// One workspace: keep the existing message as-is.
	err := c.run(ctx, []string{"issue", "list"})
	if err == nil || err.Error() != "authentication failed; run mt login" {
		t.Fatalf("single workspace 401: %v", err)
	}

	// Two workspaces: name the chosen workspace and the exact login command.
	if err := c.run(ctx, []string{"login", "--workspace", "work", "--url", server.URL, "--token", "bad2"}); err != nil {
		t.Fatal(err)
	}
	if err := c.run(ctx, []string{"issue", "list", "--workspace", "work"}); err == nil || err.Error() != "authentication failed (workspace work); run mt login --workspace work" {
		t.Fatalf("work workspace 401: %v", err)
	}
	if err := c.run(ctx, []string{"issue", "list"}); err == nil || err.Error() != "authentication failed (workspace personal); run mt login --workspace personal" {
		t.Fatalf("default workspace 401: %v", err)
	}
}

func TestWorkspaceListAccountsAndOffline(t *testing.T) {
	var hits atomic.Int32
	okServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/api/me" || r.Header.Get("Authorization") != "Bearer t-ok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"a1","login":"minsu","name":"민수","admin":true,"inbox":0}`))
	}))
	defer okServer.Close()

	noLoginServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"a2","login":null,"name":"나","admin":true,"inbox":0}`))
	}))
	defer noLoginServer.Close()

	unauthServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer unauthServer.Close()

	slowServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-r.Context().Done()
	}))
	defer slowServer.Close()

	c, out := workspaceCLI(t)
	c.workspaceTimeout = 100 * time.Millisecond
	ctx := context.Background()
	for _, args := range [][]string{
		{"login", "--workspace", "ok", "--url", okServer.URL, "--token", "t-ok"},
		{"login", "--workspace", "nologin", "--url", noLoginServer.URL, "--token", "t-nl"},
		{"login", "--workspace", "unauth", "--url", unauthServer.URL, "--token", "t-bad"},
		{"login", "--workspace", "slow", "--url", slowServer.URL, "--token", "t-slow"},
	} {
		if err := c.run(ctx, args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}

	out.Reset()
	if err := c.run(ctx, []string{"workspace", "list"}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "ok  ") || !strings.Contains(text, "  @minsu  [기본]\n") {
		t.Fatalf("text missing account: %q", text)
	}
	for _, name := range []string{"nologin", "unauth", "slow"} {
		if !strings.Contains(text, name+"  ") {
			t.Fatalf("text missing %s: %q", name, text)
		}
	}
	if strings.Count(text, "@") != 1 {
		t.Fatalf("unexpected @ in text: %q", text)
	}

	out.Reset()
	if err := c.run(ctx, []string{"workspace", "list", "--json"}); err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Name    string `json:"name"`
		Account string `json:"account"`
	}
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("json %v %+v", err, rows)
	}
	wantAccounts := map[string]string{"ok": "minsu", "nologin": "", "unauth": "", "slow": ""}
	for _, r := range rows {
		if r.Account != wantAccounts[r.Name] {
			t.Errorf("workspace %s account %q, want %q", r.Name, r.Account, wantAccounts[r.Name])
		}
	}

	// --offline skips all network calls and leaves account empty.
	hits.Store(0)
	out.Reset()
	if err := c.run(ctx, []string{"workspace", "list", "--offline", "--json"}); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatalf("--offline made %d requests", hits.Load())
	}
	rows = nil
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 4 || rows[0].Account != "" {
		t.Fatalf("offline json %v %+v", err, rows)
	}
}
