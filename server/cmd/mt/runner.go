package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/adapter/fake"
	"my-ticket/server/internal/adapter/herdr"
	"my-ticket/server/internal/adapter/tern"
	"my-ticket/server/internal/runner"
	"my-ticket/server/internal/trust"
	"my-ticket/server/internal/version"
)

// newAdapter maps runner.toml's tool to its adapter; each tool adds a case.
func newAdapter(cfg runner.Config, log *slog.Logger) (adapter.Adapter, error) {
	// Agents call mt from their terminal, whose PATH does not come from the runner.
	tools := ""
	if exe, err := os.Executable(); err == nil {
		if exe, err := filepath.EvalSymlinks(exe); err == nil {
			tools = filepath.Dir(exe)
		}
	}
	switch cfg.Tool {
	case "tern":
		tool := tern.New(cfg.Commands, log)
		tool.Env, tool.Runner, tool.Tools = cfg.Env, cfg.ID, tools
		if cfg.Sessions == runner.Separate {
			tool.Home = cfg.TernHome
			if err := tern.CheckHome(tool.Home); err != nil {
				return nil, err
			}
		}
		return tool, nil
	case "herdr":
		tool := herdr.New(cfg.Commands, log)
		tool.Env, tool.Runner, tool.Workspace, tool.Tools = cfg.Env, cfg.ID, cfg.Workspace, tools
		return tool, nil
	case "fake":
		// In-memory terminals for checking the runner without an execution tool.
		return fake.New(), nil
	}
	return nil, fmt.Errorf("no adapter for tool %q; set tool in runner.toml", cfg.Tool)
}

// programOf is the program a tool's adapter calls, or empty when it calls none.
func programOf(tool string) string {
	switch tool {
	case "tern":
		return "tern"
	case "herdr":
		return "hc"
	}
	return ""
}

func launchctl(ctx context.Context, args ...string) error { return runTool(ctx, "launchctl", args...) }

func systemctl(ctx context.Context, args ...string) error {
	return runTool(ctx, "systemctl", append([]string{"--user"}, args...)...)
}

func runTool(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// runnerPaths is where one runner workspace keeps its files (SPEC §8.4). The
// default runner ("") keeps the names it had before workspaces, so a runner
// installed then starts the same after mt is replaced.
type runnerPaths struct {
	workspace string
	config    string
	state     string
	label     string
	unit      string
}

func (c *cli) runnerPaths(workspace string) runnerPaths {
	p := runnerPaths{workspace: workspace, config: c.runnerPath, state: c.stateDir}
	if workspace != "" {
		p.config = filepath.Join(filepath.Dir(c.runnerPath), "runners", workspace+".toml")
		p.state = filepath.Join(c.stateDir, "runners", workspace)
	}
	p.label, p.unit = runner.ServiceNames(workspace)
	return p
}

// flag is how a command names this runner.
func (p runnerPaths) flag() string {
	if p.workspace == "" {
		return ""
	}
	return " --workspace " + p.workspace
}

// runnerWorkspaces lists the registered runners: "" for the default one
// first, then the workspaces by name.
func (c *cli) runnerWorkspaces() []string {
	var names []string
	if _, err := os.Stat(c.runnerPath); err == nil {
		names = append(names, "")
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(c.runnerPath), "runners", "*.toml"))
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".toml")
		if validWorkspaceName(name) && name != "default" {
			names = append(names, name)
		}
	}
	return names
}

const runnerUsage = "usage: mt runner register|start|status|install [--workspace NAME] [--tool NAME (register, install)] [--sessions shared|separate (install, Tern only)]"

func (c *cli) runnerCommand(ctx context.Context, p []string, opts map[string]string, jsonOut bool) error {
	usage := errors.New(runnerUsage)
	if len(p) != 2 {
		return usage
	}
	allowed := map[string][]string{
		"register": {"url", "token", "name", "tool", "workspace"},
		"start":    {"workspace"}, "status": {"workspace"}, "install": {"workspace", "tool", "sessions"},
	}
	keys, ok := allowed[p[1]]
	if !ok {
		return usage
	}
	for k := range opts {
		if !slices.Contains(keys, k) {
			return fmt.Errorf("unknown option --%s", k)
		}
	}
	workspace, named := opts["workspace"]
	delete(opts, "workspace")
	if named && !validWorkspaceName(workspace) {
		return errors.New("워크스페이스 이름은 영문 소문자, 숫자, -만 쓴다")
	}
	// The runner of workspace default is the one that had no workspace.
	paths := c.runnerPaths(workspace)
	if workspace == "default" {
		paths = c.runnerPaths("")
	}
	switch p[1] {
	case "register":
		return c.runnerRegister(ctx, paths, workspace, opts, jsonOut)
	case "start":
		return c.runnerStart(ctx, paths)
	case "status":
		if !named {
			return c.runnerStatusAll(ctx, jsonOut)
		}
		return c.runnerStatus(ctx, paths, jsonOut, false)
	default:
		return c.runnerInstall(ctx, paths, opts, jsonOut)
	}
}

// runnerRegister writes the runner file of paths. login names the mt
// workspace whose login creates the token; without it, the default workspace.
func (c *cli) runnerRegister(ctx context.Context, paths runnerPaths, login string, opts map[string]string, jsonOut bool) error {
	cfg := runner.Config{URL: strings.TrimRight(opts["url"], "/"), Token: opts["token"], Tool: opts["tool"]}
	if previous, err := runner.LoadConfig(paths.config); err == nil {
		cfg.ADEs, cfg.Commands, cfg.IdleAfter, cfg.Env, cfg.Sessions = previous.ADEs, previous.Commands, previous.IdleAfter, previous.Env, previous.Sessions
		if cfg.Tool == "" {
			cfg.Tool = previous.Tool
		}
	}
	if cfg.Tool == "" {
		cfg.Tool = runner.DefaultTool
	}
	if cfg.Token == "" {
		// Without a token, mint one with the `mt login` credentials.
		human, err := c.load()
		if login != "" {
			if human, err = c.loginOf(login); err != nil {
				return fmt.Errorf("pass --token, or run mt login --workspace %s first to create one: %w", login, err)
			}
		}
		if err != nil {
			return errors.New("pass --token, or run mt login first to create one")
		}
		if cfg.URL == "" {
			cfg.URL = human.URL
		}
		if cfg.URL != human.URL {
			return errors.New("--url differs from mt login; pass --token")
		}
		name := opts["name"]
		if name == "" {
			host, err := os.Hostname()
			if err != nil || host == "" {
				host = "runner"
			}
			name = strings.TrimSuffix(host, ".local")
			if paths.workspace != "" {
				name += "-" + paths.workspace
			}
		}
		data, _, err := c.call(ctx, human, "POST", "/api/runners", map[string]string{"name": name}, nil)
		if err != nil {
			return err
		}
		var created struct{ Token string }
		if err := json.Unmarshal(data, &created); err != nil || created.Token == "" {
			return errors.New("server did not return a runner token")
		}
		cfg.Token = created.Token
	}
	if !validURL(cfg.URL) {
		return errors.New("invalid server URL; use HTTPS or localhost")
	}
	data, _, err := c.call(ctx, config{URL: cfg.URL, Token: cfg.Token}, "GET", "/api/runner", nil, nil)
	if err != nil {
		return fmt.Errorf("check runner token: %w", err)
	}
	var self struct{ ID, Name string }
	if err := json.Unmarshal(data, &self); err != nil {
		return fmt.Errorf("read runner: %w", err)
	}
	cfg.ID, cfg.Name = self.ID, self.Name
	if err := runner.SaveConfig(paths.config, cfg); err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(c.out).Encode(map[string]string{"id": cfg.ID, "name": cfg.Name, "tool": cfg.Tool, "workspace": workspaceName(paths.workspace), "config": paths.config})
	}
	fmt.Fprintf(c.out, "Registered runner %s (tool: %s, workspace: %s).\n", cfg.Name, cfg.Tool, workspaceName(paths.workspace))
	return nil
}

// loginOf is the login of the mt workspace name, without the folder rules and
// environment variable that pick other commands’ workspace.
func (c *cli) loginOf(name string) (config, error) {
	f, err := c.readWorkspaces()
	if err != nil {
		return config{}, err
	}
	p, err := f.pickWorkspace(name, "", "", c.homeDir())
	return p.Config, err
}

func workspaceName(workspace string) string {
	if workspace == "" {
		return "default"
	}
	return workspace
}

func (c *cli) runnerConfig(paths runnerPaths) (runner.Config, error) {
	if _, err := os.Stat(paths.config); err != nil && paths.workspace != "" {
		return runner.Config{}, fmt.Errorf("runner of workspace %s not registered; run mt runner register%s", paths.workspace, paths.flag())
	}
	cfg, err := runner.LoadConfig(paths.config)
	if err != nil {
		return cfg, err
	}
	if !validURL(cfg.URL) {
		return cfg, fmt.Errorf("invalid server URL in %s; run mt runner register%s", filepath.Base(paths.config), paths.flag())
	}
	if cfg.ADEs == nil {
		cfg.ADEs = runner.DetectADEs(cfg.Commands)
	}
	cfg.Workspace, cfg.Env, cfg.TernHome = paths.workspace, cfg.Env.Expand(c.homeDir()), c.ternHome()
	return cfg, nil
}

func (c *cli) runnerStart(ctx context.Context, paths runnerPaths) error {
	cfg, err := c.runnerConfig(paths)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(c.errout, nil))
	tool, err := c.newAdapter(cfg, log)
	if err != nil {
		return err
	}
	// The ADEs read their trust where [env] points them.
	files, err := trust.DefaultFiles(cfg.Env.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	r := &runner.Runner{
		URL: cfg.URL, Token: cfg.Token, Name: cfg.Name, Tool: cfg.Tool, ADEs: cfg.ADEs, Version: version.Current().String(), Commands: cfg.Commands, IdleAfter: cfg.IdleAfter,
		Workspace: paths.workspace, Env: cfg.Env, State: runner.State{Dir: paths.state}, Adapter: tool, Log: log, Trust: files,
	}
	// Only the [env] names: the values stay out of the log.
	r.Log.Info("runner starting", "workspace", workspaceName(paths.workspace), "tool", cfg.Tool, "ades", strings.Join(cfg.ADEs, ","), "env", strings.Join(cfg.Env.Keys(), ","), "state", paths.state)
	return r.Run(ctx)
}

// runnerStatusAll shows every runner registered on this machine. The JSON
// stays the default runner's object, as before workspaces, and lists the
// workspaces beside it.
func (c *cli) runnerStatusAll(ctx context.Context, jsonOut bool) error {
	names := c.runnerWorkspaces()
	if len(names) == 0 || jsonOut && names[0] != "" {
		if len(names) > 0 {
			return fmt.Errorf("default runner not registered; registered workspaces: %s; pass --workspace NAME", strings.Join(names, ", "))
		}
		_, err := c.runnerConfig(c.runnerPaths(""))
		return err
	}
	if jsonOut {
		return c.runnerStatus(ctx, c.runnerPaths(""), true, len(names) > 1)
	}
	for i, name := range names {
		if i > 0 {
			fmt.Fprintln(c.out)
		}
		if err := c.runnerStatus(ctx, c.runnerPaths(name), false, len(names) > 1); err != nil {
			return err
		}
	}
	return nil
}

// runnerStatus prints one runner. many says other runners exist, so its
// workspace is named.
func (c *cli) runnerStatus(ctx context.Context, paths runnerPaths, jsonOut, many bool) error {
	cfg, err := c.runnerConfig(paths)
	if err != nil {
		return err
	}
	files, err := runner.State{Dir: paths.state}.List()
	if err != nil {
		return err
	}
	env := cfg.Env.Keys()
	status := map[string]any{
		"name": cfg.Name, "id": cfg.ID, "url": cfg.URL, "tool": cfg.Tool, "ades": cfg.ADEs, "state": paths.state,
		"workspace": workspaceName(paths.workspace), "config": paths.config, "env": env,
	}
	if cfg.Tool == "tern" {
		status["sessions"] = cmp.Or(cfg.Sessions, runner.Shared)
	}
	if many {
		workspaces := []string{}
		for _, name := range c.runnerWorkspaces() {
			workspaces = append(workspaces, workspaceName(name))
		}
		status["workspaces"] = workspaces
	}
	var server struct {
		Connected  bool    `json:"connected"`
		LastSeenAt *string `json:"last_seen_at"`
	}
	data, _, callErr := c.call(ctx, config{URL: cfg.URL, Token: cfg.Token}, "GET", "/api/runner", nil, nil)
	if callErr == nil {
		callErr = json.Unmarshal(data, &server)
	}
	if callErr == nil {
		status["connected"], status["last_seen_at"] = server.Connected, server.LastSeenAt
	} else {
		status["server_error"] = callErr.Error()
	}
	runs := []map[string]string{}
	for _, f := range files {
		runs = append(runs, map[string]string{"run": f.Run, "issue": f.Issue, "worktree": f.Worktree, "terminal": f.Terminal})
	}
	status["runs"] = runs
	if jsonOut {
		enc := json.NewEncoder(c.out)
		enc.SetIndent("", "  ")
		return enc.Encode(status)
	}
	if many || paths.workspace != "" {
		fmt.Fprintf(c.out, "Workspace: %s\n", workspaceName(paths.workspace))
	}
	fmt.Fprintf(c.out, "Runner: %s\nServer: %s\nTool: %s\nADEs: %s\nState: %s\n", cfg.Name, cfg.URL, cfg.Tool, strings.Join(cfg.ADEs, ", "), paths.state)
	if cfg.Tool == "tern" {
		fmt.Fprintf(c.out, "Sessions: %s\n", status["sessions"])
	}
	if len(env) > 0 {
		fmt.Fprintf(c.out, "Env: %s\n", strings.Join(env, ", "))
	}
	if callErr != nil {
		fmt.Fprintf(c.out, "Connection: unknown (%v)\n", callErr)
	} else {
		seen := "never"
		if server.LastSeenAt != nil {
			seen = *server.LastSeenAt
		}
		connected := "disconnected"
		if server.Connected {
			connected = "connected"
		}
		fmt.Fprintf(c.out, "Connection: %s (last seen %s)\n", connected, seen)
	}
	fmt.Fprintf(c.out, "Runs: %d\n", len(files))
	for _, f := range files {
		fmt.Fprintf(c.out, "  %s  %s  %s\n", f.Issue, f.Run, f.Worktree)
	}
	return nil
}

// ternHome is the Tern of runners that keep their sessions apart. The runners
// of one machine share it, so one window shows them all.
func (c *cli) ternHome() string { return filepath.Join(c.stateDir, "tern") }

// openTerminal is `mt open ID`: the command the web gives for a terminal in
// that Tern, whose number says nothing to the person's own.
func (c *cli) openTerminal(ctx context.Context, p []string, opts map[string]string) error {
	if len(p) != 2 || len(opts) > 0 {
		return errors.New("사용법: mt open 터미널번호")
	}
	pane, err := strconv.ParseInt(p[1], 10, 64)
	if err != nil {
		return errors.New("사용법: mt open 터미널번호")
	}
	tool := tern.New(nil, slog.New(slog.NewTextHandler(c.errout, nil)))
	tool.Home = c.ternHome()
	if err := tool.Open(ctx, pane); err != nil {
		return fmt.Errorf("이 기기의 봇 전용 Tern에서 터미널 %d을 열지 못함: %w", pane, err)
	}
	return nil
}

// settle changes what decides where a registered runner's terminals are. The
// runner stays the same one on the server, and its bots stay with it.
func (c *cli) settle(paths runnerPaths, was runner.Config, tool, sessions string) error {
	files, err := runner.State{Dir: paths.state}.List()
	if err != nil {
		return err
	}
	var open []string
	for _, f := range files {
		if f.Terminal != "" && !f.Ended {
			open = append(open, f.Issue)
		}
	}
	if len(open) > 0 {
		// The other tool, or the other Tern, cannot find these terminals, so their runs would fail.
		return fmt.Errorf("runs still have a terminal in %s: %s; change this once they end or are canceled", was.Tool, strings.Join(open, ", "))
	}
	if tool != was.Tool {
		if err := runner.Set(paths.config, "tool", tool); err != nil {
			return err
		}
	}
	if sessions != was.Sessions {
		return runner.Set(paths.config, "sessions", sessions)
	}
	return nil
}

// runnerInstall registers the runner to start by itself, first with the tool
// and the place for its sessions that are given.
func (c *cli) runnerInstall(ctx context.Context, paths runnerPaths, opts map[string]string, jsonOut bool) error {
	if c.goos != "darwin" && c.goos != "linux" {
		return fmt.Errorf("mt runner install supports macOS and Linux, not %s", c.goos)
	}
	cfg, err := c.runnerConfig(paths)
	if err != nil {
		return err
	}
	was := cfg
	cfg.Tool = cmp.Or(opts["tool"], cfg.Tool)
	if sessions, ok := opts["sessions"]; ok {
		if sessions != runner.Shared && sessions != runner.Separate {
			return fmt.Errorf("--sessions must be %s or %s", runner.Shared, runner.Separate)
		}
		if cfg.Tool != "tern" {
			return fmt.Errorf("--sessions is for tern; this runner uses %s", cfg.Tool)
		}
		cfg.Sessions = sessions
	}
	// launchd and systemd would restart a runner that exits at once, forever.
	if _, err := c.newAdapter(cfg, slog.Default()); err != nil {
		return err
	}
	// The job keeps this shell's PATH, and one without a login often lacks ~/.local/bin: every run would fail then.
	if name := programOf(cfg.Tool); name != "" {
		if _, err := c.lookPath(name); err != nil {
			return fmt.Errorf("the runner would keep this shell's PATH, which lacks %s; run this from a login shell: %w", name, err)
		}
	}
	changed := cfg.Tool != was.Tool || cfg.Sessions != was.Sessions
	if changed {
		if err := c.settle(paths, was, cfg.Tool, cfg.Sessions); err != nil {
			return err
		}
	}
	program, err := c.executable()
	if err != nil {
		return fmt.Errorf("find mt binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(program); err == nil {
		program = resolved
	}
	if err := os.MkdirAll(paths.state, 0o700); err != nil {
		return fmt.Errorf("create state folder: %w", err)
	}
	// The folders travel under mt's own names. XDG_* is not forwarded because the execution tool reads it too and would look for its daemon elsewhere.
	// They are the base folders: --workspace finds the workspace's files inside them.
	env := map[string]string{
		"PATH":       os.Getenv("PATH"),
		configDirEnv: filepath.Dir(c.runnerPath),
		stateDirEnv:  c.stateDir,
	}
	args := []string{"runner", "start"}
	if paths.workspace != "" {
		args = append(args, "--workspace", paths.workspace)
	}
	if c.goos == "linux" {
		return c.installUnit(ctx, paths, program, args, env, cfg.Tool, changed, jsonOut)
	}
	plist := runner.Plist(paths.label, program, args, env, filepath.Join(paths.state, "runner.log"))
	if err := os.MkdirAll(c.agentsDir, 0o755); err != nil {
		return fmt.Errorf("create LaunchAgents folder: %w", err)
	}
	path := filepath.Join(c.agentsDir, paths.label+".plist")
	if err := os.WriteFile(path, plist, 0o644); err != nil {
		return fmt.Errorf("write launchd plist: %w", err)
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	// Reinstalling replaces a loaded job; bootout fails harmlessly when none is loaded.
	_ = c.launchctl(ctx, "bootout", domain+"/"+paths.label)
	// It returns before the old job is gone, and launchd refuses a new one until then.
	for try := 0; ; try++ {
		err := c.launchctl(ctx, "bootstrap", domain, path)
		if err == nil {
			break
		}
		if try == 20 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cmp.Or(c.launchWait, 500*time.Millisecond)):
		}
	}
	remove := fmt.Sprintf("launchctl bootout %s/%s && rm %s", domain, paths.label, path)
	if jsonOut {
		return json.NewEncoder(c.out).Encode(map[string]string{"plist": path, "label": paths.label, "tool": cfg.Tool, "remove": remove})
	}
	fmt.Fprintf(c.out, "Installed %s (tool: %s); the runner starts at login.\nTo remove it: %s\n", path, cfg.Tool, remove)
	return nil
}

// installUnit registers the runner as a systemd user unit. It starts at login,
// or at boot once `loginctl enable-linger` is set for the user. restart makes
// a runner that is already up read its changed settings.
func (c *cli) installUnit(ctx context.Context, paths runnerPaths, program string, args []string, env map[string]string, tool string, restart, jsonOut bool) error {
	if err := os.MkdirAll(c.unitsDir, 0o755); err != nil {
		return fmt.Errorf("create systemd user folder: %w", err)
	}
	path := filepath.Join(c.unitsDir, paths.unit)
	if err := os.WriteFile(path, runner.Unit(program, args, env), 0o644); err != nil {
		return fmt.Errorf("write systemd unit: %w", err)
	}
	if err := c.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if err := c.systemctl(ctx, "enable", "--now", paths.unit); err != nil {
		return err
	}
	if restart {
		if err := c.systemctl(ctx, "restart", paths.unit); err != nil {
			return err
		}
	}
	remove := fmt.Sprintf("systemctl --user disable --now %s && rm %s", paths.unit, path)
	if jsonOut {
		return json.NewEncoder(c.out).Encode(map[string]string{"unit": path, "name": paths.unit, "tool": tool, "remove": remove})
	}
	fmt.Fprintf(c.out, "Installed %s (tool: %s); the runner starts at login.\nTo remove it: %s\n", path, tool, remove)
	return nil
}

type snapshotRows struct {
	Rows struct {
		Projects     []map[string]any `json:"projects"`
		Runners      []map[string]any `json:"runners"`
		ProjectRepos []map[string]any `json:"project_repos"`
	} `json:"rows"`
}

func liveRows(rows []map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, row := range rows {
		if row["deleted_at"] == nil {
			out = append(out, row)
		}
	}
	return out
}

func (c *cli) projectRepo(ctx context.Context, cfg config, workspace string, p []string, opts map[string]string, jsonOut bool) error {
	usage := errors.New("usage: mt project repo set KEY [PATH] [--runner NAME] | mt project repo remove KEY [--runner NAME]")
	if len(p) < 4 || (p[2] != "set" && p[2] != "remove") || (p[2] == "set" && len(p) > 5) || (p[2] == "remove" && len(p) != 4) {
		return usage
	}
	for k := range opts {
		if k != "runner" {
			return fmt.Errorf("unknown option --%s", k)
		}
	}
	data, _, err := c.call(ctx, cfg, "GET", "/api/sync/bootstrap", nil, nil)
	if err != nil {
		return err
	}
	var snap snapshotRows
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("read projects: %w", err)
	}
	var project map[string]any
	for _, row := range liveRows(snap.Rows.Projects) {
		if strings.EqualFold(fmt.Sprint(row["key"]), p[3]) {
			project = row
		}
	}
	if project == nil {
		return fmt.Errorf("project %s not found", p[3])
	}
	runners := liveRows(snap.Rows.Runners)
	var target map[string]any
	want := opts["runner"]
	if want == "" {
		// Prefer the runner config matching the chosen mt workspace, if any.
		if workspace != "" && workspace != defaultWorkspace {
			if local, err := runner.LoadConfig(c.runnerPaths(workspace).config); err == nil && local.ID != "" {
				want = local.ID
			}
		}
		if want == "" {
			if local, err := runner.LoadConfig(c.runnerPath); err == nil {
				want = local.ID
			}
		}
	}
	for _, row := range runners {
		if want != "" && (row["id"] == want || row["name"] == want) {
			target = row
		}
	}
	if target == nil && opts["runner"] == "" && len(runners) == 1 {
		target = runners[0]
	}
	if target == nil {
		return errors.New("runner not found; pass --runner NAME")
	}
	mutation := map[string]any{}
	var path string
	if p[2] == "set" {
		path = "."
		if len(p) == 5 {
			path = p[4]
		}
		if path, err = filepath.Abs(path); err != nil {
			return fmt.Errorf("resolve path: %w", err)
		}
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("generate ID: %w", err)
		}
		mutation["name"] = "project.repo.set"
		mutation["args"] = map[string]any{"id": id.String(), "project_id": project["id"], "runner_id": target["id"], "path": path}
	} else {
		var repo map[string]any
		for _, row := range liveRows(snap.Rows.ProjectRepos) {
			if row["project_id"] == project["id"] && row["runner_id"] == target["id"] {
				repo = row
			}
		}
		if repo == nil {
			return fmt.Errorf("%s has no repository on runner %v", project["key"], target["name"])
		}
		mutation["name"] = "project.repo.remove"
		mutation["args"] = map[string]any{"id": repo["id"]}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate ID: %w", err)
	}
	mutation["id"] = id.String()
	data, _, err = c.call(ctx, cfg, "POST", "/api/mutations", map[string]any{"mutations": []any{mutation}}, nil)
	if err != nil {
		return err
	}
	var result struct {
		Results []struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	if err := json.Unmarshal(data, &result); err != nil || len(result.Results) != 1 {
		return errors.New("unexpected server response")
	}
	if !result.Results[0].OK {
		return fmt.Errorf("%s; check the command and try again", result.Results[0].Error)
	}
	if jsonOut {
		return json.NewEncoder(c.out).Encode(map[string]any{"project": project["key"], "runner": target["name"], "path": path})
	}
	if path == "" {
		fmt.Fprintf(c.out, "Removed %v repository on runner %v.\n", project["key"], target["name"])
	} else {
		fmt.Fprintf(c.out, "%v repository on runner %v: %s\n", project["key"], target["name"], path)
	}
	return nil
}
