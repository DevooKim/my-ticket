package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/runner"
)

type config struct {
	URL       string
	Token     string
	Workspace string
}
type cli struct {
	in               io.Reader
	out              io.Writer
	errout           io.Writer
	client           *http.Client
	workspaceTimeout time.Duration
	configPath       string
	runnerPath       string
	stateDir         string
	agentsDir        string
	home             string
	unitsDir         string
	goos             string
	newAdapter       func(cfg runner.Config, log *slog.Logger) (adapter.Adapter, error)
	launchctl        func(ctx context.Context, args ...string) error
	// launchWait is the pause before launchctl is asked again (500ms).
	launchWait time.Duration
	systemctl  func(ctx context.Context, args ...string) error
	executable func() (string, error)
	lookPath   func(program string) (string, error)
}

func newCLI() (*cli, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home: %w", err)
	}
	configDir, err := folder(configDirEnv, runner.ConfigDir)
	if err != nil {
		return nil, err
	}
	stateDir, err := folder(stateDirEnv, runner.StateDir)
	if err != nil {
		return nil, err
	}
	return &cli{
		in: os.Stdin, out: os.Stdout, errout: os.Stderr,
		configPath: filepath.Join(configDir, "config.toml"),
		runnerPath: filepath.Join(configDir, "runner.toml"),
		stateDir:   stateDir,
		home:       home,
		agentsDir:  filepath.Join(home, "Library", "LaunchAgents"),
		unitsDir:   filepath.Join(home, ".config", "systemd", "user"),
		goos:       runtime.GOOS,
		newAdapter: newAdapter, launchctl: launchctl, systemctl: systemctl, executable: os.Executable, lookPath: exec.LookPath,
		client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}
func validURL(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return u.Scheme == "https" || u.Scheme == "http" && (host == "localhost" || ip != nil && ip.IsLoopback())
}
func (c *cli) call(ctx context.Context, cfg config, method, path string, body any, cookie *http.Cookie) (json.RawMessage, *http.Response, error) {
	var data io.Reader
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			return nil, nil, fmt.Errorf("encode request: %w", e)
		}
		data = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(cfg.URL, "/")+path, data)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid server URL: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("contact server; check URL and connection: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, resp, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode == 401 {
		if cfg.Workspace != "" {
			return nil, resp, fmt.Errorf("authentication failed (workspace %s); run mt login --workspace %s", cfg.Workspace, cfg.Workspace)
		}
		return nil, resp, errors.New("authentication failed; run mt login")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Detail == "" {
			e.Detail = http.StatusText(resp.StatusCode)
		}
		return nil, resp, fmt.Errorf("%s; check the command and try again", strings.ReplaceAll(e.Detail, "\n", " "))
	}
	return b, resp, nil
}
func parse(args []string) ([]string, map[string]string, bool, error) {
	positional := []string{}
	opts := map[string]string{}
	jsonOut := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--json" {
			jsonOut = true
			continue
		}
		if !strings.HasPrefix(a, "--") {
			positional = append(positional, a)
			continue
		}
		key, val, has := strings.Cut(strings.TrimPrefix(a, "--"), "=")
		if !has && (key == "remove" || key == "offline") {
			// A switch, not an option with a value.
			val, has = "true", true
		}
		if !has {
			i++
			if i >= len(args) {
				return nil, nil, false, fmt.Errorf("missing value for --%s", key)
			}
			val = args[i]
		}
		if _, ok := opts[key]; ok {
			return nil, nil, false, fmt.Errorf("duplicate --%s", key)
		}
		opts[key] = val
	}
	return positional, opts, jsonOut, nil
}

const loginUsage = "usage: mt login [--workspace NAME] [--login ID] [--url URL] [--token TOKEN]"

func (c *cli) login(ctx context.Context, opts map[string]string, jsonOut bool) error {
	for k := range opts {
		if k != "url" && k != "token" && k != "workspace" && k != "login" {
			return fmt.Errorf("unknown option --%s", k)
		}
	}
	name := opts["workspace"]
	if _, ok := opts["workspace"]; ok && !validWorkspaceName(name) {
		return errors.New("워크스페이스 이름은 영문 소문자, 숫자, -만 쓴다")
	}
	r := bufio.NewReader(c.in)
	cfg := config{URL: opts["url"], Token: opts["token"]}
	if cfg.URL == "" {
		fmt.Fprint(c.errout, "Server URL: ")
		s, e := r.ReadString('\n')
		if e != nil && s == "" {
			return errors.New("enter a server URL")
		}
		cfg.URL = strings.TrimSpace(s)
	}
	if !validURL(cfg.URL) {
		return errors.New("invalid server URL; use HTTPS or localhost")
	}
	if cfg.Token == "" {
		fmt.Fprint(c.errout, "Password: ")
		if f, ok := c.in.(*os.File); ok {
			if st, e := f.Stat(); e == nil && st.Mode()&os.ModeCharDevice != 0 {
				off := exec.Command("stty", "-echo")
				off.Stdin = f
				if e = off.Run(); e != nil {
					return fmt.Errorf("disable password echo: %w", e)
				}
				defer func() { on := exec.Command("stty", "echo"); on.Stdin = f; _ = on.Run(); fmt.Fprintln(c.errout) }()
			}
		}
		password, e := r.ReadString('\n')
		if e != nil && password == "" {
			return errors.New("enter a password")
		}
		// Since 0.2.0 an account signs in with its login (SPEC §13.1); the
		// first account before it chose one signs in without.
		body := map[string]string{"password": strings.TrimRight(password, "\r\n")}
		if login, ok := opts["login"]; ok {
			body["login"] = login
		}
		_, resp, e := c.call(ctx, cfg, "POST", "/api/login", body, nil)
		if e != nil {
			return e
		}
		var cookie *http.Cookie
		var actor string
		for _, v := range resp.Cookies() {
			// Since 0.2.0 the cookie is per account and its name carries the account (SPEC §13.1).
			if id, ok := strings.CutPrefix(v.Name, "mt_session_"); ok {
				cookie, actor = v, id
			} else if v.Name == "mt_session" && cookie == nil {
				cookie = v
			}
		}
		if cookie == nil {
			return errors.New("login did not return a session; check server")
		}
		b, _, e := c.call(ctx, cfg, "GET", "/api/sync/bootstrap", nil, cookie)
		if e != nil {
			return e
		}
		var snap struct {
			Rows struct {
				Actors []struct {
					ID, Kind  string
					DeletedAt *string `json:"deleted_at"`
				} `json:"actors"`
			} `json:"rows"`
		}
		if e = json.Unmarshal(b, &snap); e != nil {
			return fmt.Errorf("read actors: %w", e)
		}
		for _, a := range snap.Rows.Actors {
			if actor == "" && a.Kind == "human" && a.DeletedAt == nil {
				actor = a.ID
				break
			}
		}
		if actor == "" {
			return errors.New("no human actor; check server")
		}
		b, _, e = c.call(ctx, cfg, "POST", "/api/tokens", map[string]string{"actor_id": actor}, cookie)
		if e != nil {
			return e
		}
		var token struct {
			Token string `json:"token"`
		}
		if e = json.Unmarshal(b, &token); e != nil {
			return fmt.Errorf("read token: %w", e)
		}
		cfg.Token = token.Token
	}
	if err := c.saveWorkspace(name, cfg); err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(c.out).Encode(map[string]string{"status": "logged in"})
	}
	fmt.Fprintln(c.out, "Logged in.")
	return nil
}

// Inside a run's worktree the bot acts as itself, regardless of the selected workspace.
func (c *cli) commandConfig(workspaceFlag string) (cfg config, runID, workspace string, err error) {
	file, findErr := c.findRun()
	switch {
	case findErr == nil:
		cfg, runID = config{URL: file.URL, Token: file.Token}, file.Run
	case inRunWorktree():
		return config{}, "", "", errRunGone
	default:
		choice, err := c.pick(workspaceFlag)
		if err != nil {
			return config{}, "", "", err
		}
		cfg, workspace = choice.Config, choice.Name
	}
	if !validURL(cfg.URL) {
		return config{}, "", "", errors.New("invalid server URL; run mt login")
	}
	return cfg, runID, workspace, nil
}

func (c *cli) run(ctx context.Context, args []string) error {
	if len(args) == 2 && args[1] == "--help" {
		switch args[0] {
		case "workspace":
			_, err := fmt.Fprintln(c.out, workspaceUsage)
			return err
		case "runner":
			_, err := fmt.Fprintln(c.out, runnerUsage)
			return err
		case "login":
			_, err := fmt.Fprintln(c.out, loginUsage)
			return err
		}
	}
	p, opts, jsonOut, err := parse(args)
	if err != nil {
		return err
	}
	if len(p) == 0 {
		return errors.New("choose a command; run mt --help")
	}
	if p[0] == "login" {
		if len(p) != 1 {
			return errors.New(loginUsage)
		}
		return c.login(ctx, opts, jsonOut)
	}
	if p[0] == "workspace" {
		return c.workspaceCommand(ctx, p, opts, jsonOut)
	}
	// Runner selection is independent of board commands.
	if p[0] == "runner" {
		return c.runnerCommand(ctx, p, opts, jsonOut)
	}
	if p[0] == "open" {
		return c.openTerminal(ctx, p, opts)
	}
	// --workspace works before or after any command. A run's worktree ignores
	// it: there the run's own token decides.
	workspaceFlag, hasWorkspace := opts["workspace"]
	delete(opts, "workspace")
	if hasWorkspace && workspaceFlag == "" {
		return errors.New("--workspace needs a workspace name")
	}
	if p[0] == "skill" {
		return c.skillCommand(p, opts, jsonOut, workspaceFlag)
	}
	if agentCommands[p[0]] {
		return c.agent(ctx, p, opts, jsonOut)
	}
	if p[0] == "project" && len(p) >= 2 && p[1] == "repo" {
		cfg, _, workspace, err := c.commandConfig(workspaceFlag)
		if err != nil {
			return err
		}
		return c.projectRepo(ctx, cfg, workspace, p, opts, jsonOut)
	}
	method, path := "GET", ""
	var body any
	allowed := map[string]bool{}
	var n int
	switch {
	case len(p) >= 2 && p[0] == "issue" && p[1] == "list":
		n = 2
		path = "/api/v1/issues"
		q := url.Values{}
		for _, k := range []string{"project", "status", "assignee", "parent"} {
			allowed[k] = true
			if opts[k] != "" {
				q.Set(k, opts[k])
			}
		}
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
	case len(p) >= 2 && p[0] == "issue" && p[1] == "show":
		n = 3
		if len(p) < n {
			return errors.New("usage: mt issue show KEY")
		}
		path = "/api/v1/issues/" + url.PathEscape(p[2])
	case len(p) >= 2 && p[0] == "issue" && (p[1] == "create" || p[1] == "update"):
		n = 2
		method = "POST"
		path = "/api/v1/issues"
		if p[1] == "update" {
			n = 3
			if len(p) < n {
				return errors.New("usage: mt issue update KEY [options]")
			}
			method = "PATCH"
			path += "/" + url.PathEscape(p[2])
		}
		m := map[string]any{}
		mapping := map[string]string{"title": "title", "status": "status", "assign": "assignee_id", "model": "assign_model", "effort": "assign_effort"}
		if p[1] == "create" {
			mapping["project"] = "project_id"
			mapping["parent"] = "parent_id"
		} else {
			mapping["priority"] = "priority"
		}
		mapping["desc"] = "description"
		allowed["blocked-by"] = true
		if v, ok := opts["blocked-by"]; ok {
			keys := strings.Split(v, ",")
			for i, key := range keys {
				if keys[i] = strings.TrimSpace(key); keys[i] == "" {
					return errors.New("--blocked-by needs issue keys such as LIB-12")
				}
			}
			m["blocked_by"] = keys
		}
		for k, field := range mapping {
			allowed[k] = true
			if v, ok := opts[k]; ok {
				if k == "priority" {
					num, e := strconv.Atoi(v)
					if e != nil {
						return errors.New("invalid priority; use 0 to 4")
					}
					m[field] = num
				} else if k == "desc" && v == "-" {
					text, e := io.ReadAll(c.in)
					if e != nil {
						return fmt.Errorf("read description from stdin: %w", e)
					}
					m[field] = strings.TrimRight(string(text), "\r\n")
				} else if k == "assign" && v == "" && p[1] == "update" {
					// null clears the assignee; an empty name would fail the lookup.
					m[field] = nil
				} else {
					m[field] = v
				}
			}
		}
		body = m
	case p[0] == "comment":
		n = 3
		if len(p) < n {
			return errors.New("usage: mt comment KEY TEXT")
		}
		method = "POST"
		path = "/api/v1/issues/" + url.PathEscape(p[1]) + "/comments"
		body = map[string]string{"body": p[2]}
	case p[0] == "approve" || p[0] == "rework" || p[0] == "answer":
		n = 3
		usage := map[string]string{"approve": "mt approve KEY", "rework": `mt rework KEY "의견"`, "answer": `mt answer KEY "답"`}[p[0]]
		if p[0] == "approve" {
			n = 2
		} else if len(p) == n {
			body = map[string]string{"body": p[2]}
		}
		if len(p) != n || p[0] != "approve" && strings.TrimSpace(p[2]) == "" {
			return errors.New("사용법: " + usage)
		}
		method = "POST"
		path = "/api/v1/issues/" + url.PathEscape(p[1]) + "/" + p[0]
	case len(p) >= 2 && p[0] == "bot" && p[1] == "list", len(p) >= 2 && p[0] == "project" && p[1] == "list", p[0] == "inbox":
		n = 2
		if p[0] == "inbox" {
			n = 1
		}
		path = "/api/sync/bootstrap"
	default:
		return errors.New("unknown command; run mt --help")
	}
	if len(p) != n {
		return errors.New("unexpected arguments; check command usage")
	}
	for k := range opts {
		if !allowed[k] {
			return fmt.Errorf("unknown option --%s", k)
		}
	}
	cfg, inRun, _, err := c.commandConfig(workspaceFlag)
	if err != nil {
		return err
	}
	if p[0] == "inbox" && inRun != "" {
		return errors.New("확인함은 사람의 것이다. 봇 실행 안에서는 mt context로 할 일을 본다")
	}
	outcome := ""
	if p[0] == "approve" && !jsonOut {
		// Read before approving: the run leaves review with the approval.
		if snap, _, err := c.call(ctx, cfg, http.MethodGet, "/api/sync/bootstrap", nil, nil); err == nil {
			outcome = approvalOutcome(snap, p[1])
		}
	}
	data, _, err := c.call(ctx, cfg, method, path, body, nil)
	if err != nil {
		return err
	}
	if path == "/api/sync/bootstrap" {
		if data, err = readBootstrap(p[0], data, inRun); err != nil {
			return err
		}
	}
	if jsonOut {
		var v any
		if err = json.Unmarshal(data, &v); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
		enc := json.NewEncoder(c.out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	if p[0] == "approve" && outcome != "" {
		_, err = fmt.Fprintln(c.out, p[1]+" 승인함. "+outcome)
		return err
	}
	// A reviewer bot reads these, so they follow the first message's Korean.
	if text, ok := map[string]string{
		"approve": "승인함.",
		"rework":  "수정 요청함. 같은 브랜치에서 다시 일한다.",
		"answer":  "답함. 답이 그 터미널에 들어간다.",
	}[p[0]]; ok {
		_, err = fmt.Fprintln(c.out, p[1]+" "+text)
		return err
	}
	switch p[0] {
	case "project":
		return c.printProjects(data)
	case "inbox":
		return c.printInbox(data)
	}
	return c.printHuman(data)
}
func (c *cli) printHuman(data []byte) error {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	var printRow func(map[string]any)
	printRow = func(row map[string]any) {
		if key, ok := row["key"]; ok {
			fmt.Fprintf(c.out, "%v  %v  [%v]\n", key, row["title"], row["status"])
		} else if name, ok := row["name"]; ok {
			autonomous := row["model"] == nil || row["model"] == "" || row["effort"] == nil || row["effort"] == ""
			fmt.Fprintf(c.out, "%v  ADE: %v  model: %s  effort: %s  autonomous: %t  role: %v  scope: %v  runner: %s  enabled: %t\n", name, row["ade"], dash(row["model"]), dash(row["effort"]), autonomous, row["role"], row["scope"], dash(row["runner"]), row["enabled"] != false)
			printChoices(c.out, row)
		} else if body, ok := row["body"]; ok {
			fmt.Fprintln(c.out, body)
		} else if kind, ok := row["type"]; ok {
			fmt.Fprintf(c.out, "%v: %v → %v\n", kind, row["issue_key"], row["other_key"])
		} else {
			b, _ := json.Marshal(row)
			fmt.Fprintln(c.out, string(b))
		}
		if d, ok := row["description"].(string); ok && d != "" {
			fmt.Fprintln(c.out, d)
		}
		for _, k := range []string{"comments", "children", "relations"} {
			if list, ok := row[k].([]any); ok {
				fmt.Fprintf(c.out, "%s:\n", k)
				for _, item := range list {
					if sub, ok := item.(map[string]any); ok {
						printRow(sub)
					}
				}
			}
		}
	}
	switch x := v.(type) {
	case []any:
		for _, v := range x {
			if r, ok := v.(map[string]any); ok {
				printRow(r)
			}
		}
	case map[string]any:
		printRow(x)
	}
	return nil
}
