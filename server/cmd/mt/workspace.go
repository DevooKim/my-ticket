package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A workspace is a server URL plus the token of one account. The server does not
// know workspaces: they only decide where mt sends a request (SPEC §8.7).
//
// config.toml holds them by name. The older shape, url and token at the top,
// is read as the workspace "default" and moves to the new shape the next time
// mt writes the file.

const defaultWorkspace = "default"

const folderRuleNote = "폴더 규칙은 mt가 어느 워크스페이스로 요청을 보낼지 고르는 데만 쓴다. 프로젝트의 저장소 경로나 봇이 일하는 폴더와는 상관없다."

const workspaceUsage = "사용법: mt workspace list [--offline] | use NAME | dir PATH NAME | dir PATH --remove | remove NAME\n" + folderRuleNote

var (
	workspaceNamePattern = regexp.MustCompile(`^[a-z0-9-]+$`)
	workspaceHeader      = regexp.MustCompile(`^\[workspaces\.([A-Za-z0-9_-]+)\]\s*(#.*)?$`)
	dirsHeader           = regexp.MustCompile(`^\[\[dirs\]\]\s*(#.*)?$`)
)

// workspaceEntry is one [workspaces.NAME] table. extra keeps lines mt does not
// know, so rewriting the file never drops them.
type workspaceEntry struct {
	URL, Token string
	extra      []string
}

// dirRule is one [[dirs]] entry: requests made from under Path use Workspace.
type dirRule struct {
	Path, Workspace string
	extra           []string
}

type workspaceFile struct {
	Default    string
	Names      []string
	Workspaces map[string]*workspaceEntry
	Dirs       []dirRule
	// extra is top-level lines mt does not know; tail is whole tables it does not know.
	extra, tail []string
}

func validWorkspaceName(name string) bool { return workspaceNamePattern.MatchString(name) }

// parseValue reads a TOML basic or literal string, with an optional trailing comment.
func parseValue(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	var s, rest string
	switch {
	case strings.HasPrefix(raw, `"`):
		q, err := strconv.QuotedPrefix(raw)
		if err != nil {
			return "", errors.New("value must be a quoted string")
		}
		if s, err = strconv.Unquote(q); err != nil {
			return "", errors.New("value must be a quoted string")
		}
		rest = raw[len(q):]
	case strings.HasPrefix(raw, "'"):
		end := strings.Index(raw[1:], "'")
		if end < 0 {
			return "", errors.New("value must be a quoted string")
		}
		s, rest = raw[1:1+end], raw[end+2:]
	default:
		return "", errors.New("value must be a quoted string")
	}
	if rest = strings.TrimSpace(rest); rest != "" && !strings.HasPrefix(rest, "#") {
		return "", errors.New("value must be a quoted string")
	}
	return s, nil
}

func parseWorkspaces(data string) (workspaceFile, error) {
	f := workspaceFile{Workspaces: map[string]*workspaceEntry{}}
	const (
		rootSec = iota
		workspaceSec
		dirSec
		otherSec
	)
	section, current := rootSec, ""
	var legacy struct {
		url, token string
		raw        []string
	}
	for n, line := range strings.Split(data, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			switch m := workspaceHeader.FindStringSubmatch(trimmed); {
			case m != nil:
				if _, dup := f.Workspaces[m[1]]; dup {
					return f, fmt.Errorf("line %d: workspace %q appears twice", n+1, m[1])
				}
				section, current = workspaceSec, m[1]
				f.Workspaces[current] = &workspaceEntry{}
				f.Names = append(f.Names, current)
			case dirsHeader.MatchString(trimmed):
				section = dirSec
				f.Dirs = append(f.Dirs, dirRule{})
			default:
				section = otherSec
				f.tail = append(f.tail, line)
			}
			continue
		}
		if section == otherSec {
			f.tail = append(f.tail, line)
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		known := ok && !strings.HasPrefix(trimmed, "#")
		if known {
			switch {
			case section == rootSec && (key == "default_workspace" || key == "url" || key == "token"),
				section == workspaceSec && (key == "url" || key == "token"),
				section == dirSec && (key == "path" || key == "workspace"):
			default:
				known = false
			}
		}
		if !known {
			switch section {
			case rootSec:
				f.extra = append(f.extra, line)
			case workspaceSec:
				f.Workspaces[current].extra = append(f.Workspaces[current].extra, line)
			case dirSec:
				d := &f.Dirs[len(f.Dirs)-1]
				d.extra = append(d.extra, line)
			}
			continue
		}
		s, err := parseValue(value)
		if err != nil {
			return f, fmt.Errorf("line %d: %w", n+1, err)
		}
		switch section {
		case rootSec:
			switch key {
			case "default_workspace":
				f.Default = s
			case "url":
				legacy.url = s
				legacy.raw = append(legacy.raw, line)
			case "token":
				legacy.token = s
				legacy.raw = append(legacy.raw, line)
			}
		case workspaceSec:
			if key == "url" {
				f.Workspaces[current].URL = s
			} else {
				f.Workspaces[current].Token = s
			}
		case dirSec:
			d := &f.Dirs[len(f.Dirs)-1]
			if key == "path" {
				d.Path = s
			} else {
				d.Workspace = s
			}
		}
	}
	if len(legacy.raw) > 0 {
		if _, taken := f.Workspaces[defaultWorkspace]; taken {
			// An explicit workspace wins; the old lines stay as they were.
			f.extra = append(f.extra, legacy.raw...)
		} else {
			f.Workspaces[defaultWorkspace] = &workspaceEntry{URL: legacy.url, Token: legacy.token}
			f.Names = append([]string{defaultWorkspace}, f.Names...)
			if f.Default == "" {
				f.Default = defaultWorkspace
			}
		}
	}
	// A rule without a path or workspace cannot do anything; drop it.
	kept := f.Dirs[:0]
	for _, d := range f.Dirs {
		if d.Path != "" && d.Workspace != "" {
			kept = append(kept, d)
		}
	}
	f.Dirs = kept
	return f, nil
}

func (f workspaceFile) render() string {
	var b strings.Builder
	if f.Default != "" {
		fmt.Fprintf(&b, "default_workspace = %s\n", strconv.Quote(f.Default))
	}
	for _, l := range f.extra {
		b.WriteString(l + "\n")
	}
	for _, name := range f.Names {
		p := f.Workspaces[name]
		fmt.Fprintf(&b, "\n[workspaces.%s]\nurl = %s\ntoken = %s\n", name, strconv.Quote(p.URL), strconv.Quote(p.Token))
		for _, l := range p.extra {
			b.WriteString(l + "\n")
		}
	}
	for _, d := range f.Dirs {
		fmt.Fprintf(&b, "\n[[dirs]]\npath = %s\nworkspace = %s\n", strconv.Quote(d.Path), strconv.Quote(d.Workspace))
		for _, l := range d.extra {
			b.WriteString(l + "\n")
		}
	}
	if len(f.tail) > 0 {
		b.WriteString("\n" + strings.Join(f.tail, "\n") + "\n")
	}
	return strings.TrimPrefix(b.String(), "\n")
}

// set stores cfg under name. The first workspace becomes the default.
func (f *workspaceFile) set(name string, cfg config) {
	if p, ok := f.Workspaces[name]; ok {
		p.URL, p.Token = cfg.URL, cfg.Token
	} else {
		f.Workspaces[name] = &workspaceEntry{URL: cfg.URL, Token: cfg.Token}
		f.Names = append(f.Names, name)
	}
	if f.Default == "" {
		f.Default = name
	}
}

// remove drops a workspace and the folder rules that point at it.
func (f *workspaceFile) remove(name string) {
	delete(f.Workspaces, name)
	names := f.Names[:0]
	for _, n := range f.Names {
		if n != name {
			names = append(names, n)
		}
	}
	f.Names = names
	rules := f.Dirs[:0]
	for _, d := range f.Dirs {
		if d.Workspace != name {
			rules = append(rules, d)
		}
	}
	f.Dirs = rules
}

func (f workspaceFile) unknown(name string) error {
	if len(f.Names) == 0 {
		return errors.New("not logged in; run mt login")
	}
	return fmt.Errorf("없는 워크스페이스: %s. 고를 수 있는 이름: %s", name, strings.Join(f.Names, ", "))
}

// readWorkspaces reads config.toml; a missing file is an empty one.
func (c *cli) readWorkspaces() (workspaceFile, error) {
	data, err := os.ReadFile(c.configPath)
	if errors.Is(err, os.ErrNotExist) {
		return workspaceFile{Workspaces: map[string]*workspaceEntry{}}, nil
	}
	if err != nil {
		return workspaceFile{}, fmt.Errorf("read config: %w", err)
	}
	f, err := parseWorkspaces(string(data))
	if err != nil {
		return workspaceFile{}, fmt.Errorf("invalid config (%w); run mt login", err)
	}
	return f, nil
}

// writeWorkspaces replaces config.toml through a temporary file, owner-only.
func (c *cli) writeWorkspaces(f workspaceFile) error {
	if err := os.MkdirAll(filepath.Dir(c.configPath), 0700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(c.configPath), ".config-*")
	if err != nil {
		return fmt.Errorf("open config: %w", err)
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err = tmp.Chmod(0600); err != nil {
		return fmt.Errorf("protect config: %w", err)
	}
	if _, err = tmp.WriteString(f.render()); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("close config: %w", err)
	}
	if err = os.Rename(tmp.Name(), c.configPath); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

func (c *cli) homeDir() string {
	if c.home != "" {
		return c.home
	}
	home, _ := os.UserHomeDir()
	return home
}

// canonPath makes p absolute: "~" is the home folder and symlinks are followed
// as far as the path exists, so a rule matches however the folder was reached.
func canonPath(p, home string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home == "" {
			return "", errors.New("홈 폴더를 알 수 없다")
		}
		p = filepath.Join(home, p[1:])
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	rest, cur := "", abs
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(resolved, rest), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest, cur = filepath.Join(filepath.Base(cur), rest), parent
	}
}

func under(dir, root string) bool {
	return dir == root || strings.HasPrefix(dir, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// tilde shows a path under home as ~/…, for messages and lists.
func tilde(p, home string) string {
	if home == "" {
		return p
	}
	// Paths here have their links resolved, so a home behind a link must too.
	for _, h := range []string{home, resolved(home)} {
		if under(p, h) {
			return "~" + strings.TrimPrefix(p, h)
		}
	}
	return p
}

func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// picked is the workspace a command runs as, and why. MY-87's runner commands
// choose with the same function.
type picked struct {
	Name   string
	Config config
	Reason string
}

// pickWorkspace chooses the workspace after a run's own token (which the caller
// handles first): --workspace, MT_WORKSPACE, the longest matching folder rule,
// then the default.
func (f workspaceFile) pickWorkspace(flag, env, cwd, home string) (picked, error) {
	name, reason := "", ""
	switch {
	case flag != "":
		name, reason = flag, "--workspace"
	case env != "":
		name, reason = env, "MT_WORKSPACE"
	default:
		best := -1
		for _, d := range f.Dirs {
			root, err := canonPath(d.Path, home)
			if err != nil || !under(cwd, root) || len(root) <= best {
				continue
			}
			best, name, reason = len(root), d.Workspace, "폴더 규칙 "+tilde(root, home)
		}
		if name == "" {
			if name, reason = f.Default, "기본"; name == "" {
				if len(f.Names) != 1 {
					if len(f.Names) == 0 {
						return picked{}, errors.New("not logged in; run mt login")
					}
					return picked{}, fmt.Errorf("기본 워크스페이스가 없다. mt workspace use로 정한다. 고를 수 있는 이름: %s", strings.Join(f.Names, ", "))
				}
				name = f.Names[0]
			}
		}
	}
	entry, ok := f.Workspaces[name]
	if !ok {
		return picked{}, f.unknown(name)
	}
	if entry.URL == "" || entry.Token == "" {
		return picked{}, errors.New("not logged in; run mt login")
	}
	cfg := config{URL: entry.URL, Token: entry.Token}
	if len(f.Names) > 1 {
		cfg.Workspace = name
	}
	return picked{Name: name, Config: cfg, Reason: reason}, nil
}

// pick reads the file, the environment and the current folder.
func (c *cli) pick(flag string) (picked, error) {
	f, err := c.readWorkspaces()
	if err != nil {
		return picked{}, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return picked{}, fmt.Errorf("현재 폴더를 알 수 없음: %w", err)
	}
	if cwd, err = canonPath(cwd, ""); err != nil {
		return picked{}, err
	}
	return f.pickWorkspace(flag, os.Getenv("MT_WORKSPACE"), cwd, c.homeDir())
}

// load reads the default workspace without flag, environment or folder rules.
func (c *cli) load() (config, error) {
	f, err := c.readWorkspaces()
	if err != nil {
		return config{}, err
	}
	p, err := f.pickWorkspace("", "", "", c.homeDir())
	return p.Config, err
}

// save writes cfg to the default workspace, or to "default" in a new file.
func (c *cli) save(cfg config) error { return c.saveWorkspace("", cfg) }

// saveWorkspace stores cfg under name; an empty name is the default workspace.
// A file mt cannot read is kept as config.toml.bak instead of being lost.
func (c *cli) saveWorkspace(name string, cfg config) error {
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if !validURL(cfg.URL) || cfg.Token == "" {
		return errors.New("invalid server URL or token; use HTTPS and a valid token")
	}
	f, err := c.readWorkspaces()
	if err != nil {
		if rerr := os.Rename(c.configPath, c.configPath+".bak"); rerr != nil {
			return fmt.Errorf("keep unreadable config: %w", rerr)
		}
		f = workspaceFile{Workspaces: map[string]*workspaceEntry{}}
	}
	if name == "" {
		if name = f.Default; name == "" {
			name = defaultWorkspace
		}
	}
	f.set(name, cfg)
	return c.writeWorkspaces(f)
}

// workspaceCommand is `mt workspace list|use|dir|remove`.
func (c *cli) workspaceCommand(ctx context.Context, p []string, opts map[string]string, jsonOut bool) error {
	if len(p) < 2 {
		return errors.New(workspaceUsage)
	}
	allowed := map[string]bool{}
	switch p[1] {
	case "list":
		allowed["offline"] = true
	case "dir":
		allowed["remove"] = true
	}
	for k := range opts {
		if !allowed[k] {
			return fmt.Errorf("unknown option --%s", k)
		}
	}
	f, err := c.readWorkspaces()
	if err != nil {
		return err
	}
	home := c.homeDir()
	switch {
	case p[1] == "list" && len(p) == 2 && (opts["offline"] == "" || opts["offline"] == "true"):
		return c.workspaceList(ctx, f, home, opts["offline"] == "true", jsonOut)
	case p[1] == "use" && len(p) == 3:
		if _, ok := f.Workspaces[p[2]]; !ok {
			return f.unknown(p[2])
		}
		f.Default = p[2]
		if err := c.writeWorkspaces(f); err != nil {
			return err
		}
		return c.say(jsonOut, map[string]string{"default_workspace": p[2]}, "기본 워크스페이스: "+p[2])
	case p[1] == "dir" && len(p) == 3 && opts["remove"] == "true":
		root, err := canonPath(p[2], home)
		if err != nil {
			return err
		}
		rules, found := f.Dirs[:0], false
		for _, d := range f.Dirs {
			if r, err := canonPath(d.Path, home); err == nil && r == root {
				found = true
				continue
			}
			rules = append(rules, d)
		}
		if !found {
			return fmt.Errorf("그 폴더 규칙이 없다: %s", tilde(root, home))
		}
		f.Dirs = rules
		if err := c.writeWorkspaces(f); err != nil {
			return err
		}
		return c.say(jsonOut, map[string]string{"removed": root}, "폴더 규칙을 지움: "+tilde(root, home))
	case p[1] == "dir" && len(p) == 4 && opts["remove"] == "":
		if _, ok := f.Workspaces[p[3]]; !ok {
			return f.unknown(p[3])
		}
		root, err := canonPath(p[2], home)
		if err != nil {
			return err
		}
		replaced := false
		for i, d := range f.Dirs {
			if r, err := canonPath(d.Path, home); err == nil && r == root {
				f.Dirs[i].Path, f.Dirs[i].Workspace, replaced = root, p[3], true
				break
			}
		}
		if !replaced {
			f.Dirs = append(f.Dirs, dirRule{Path: root, Workspace: p[3]})
		}
		if err := c.writeWorkspaces(f); err != nil {
			return err
		}
		return c.say(jsonOut, map[string]string{"path": root, "workspace": p[3]}, "폴더 규칙: "+tilde(root, home)+" → "+p[3])
	case p[1] == "remove" && len(p) == 3:
		if _, ok := f.Workspaces[p[2]]; !ok {
			return f.unknown(p[2])
		}
		if f.Default == p[2] || f.Default == "" && len(f.Names) == 1 {
			return fmt.Errorf("%s는 기본 워크스페이스입니다. 다른 워크스페이스를 mt workspace use로 기본으로 바꾼 뒤 지운다", p[2])
		}
		f.remove(p[2])
		if err := c.writeWorkspaces(f); err != nil {
			return err
		}
		return c.say(jsonOut, map[string]string{"removed": p[2]}, "워크스페이스를 지움: "+p[2])
	}
	return errors.New(workspaceUsage)
}

func (c *cli) say(jsonOut bool, v map[string]string, text string) error {
	if jsonOut {
		return json.NewEncoder(c.out).Encode(v)
	}
	_, err := fmt.Fprintln(c.out, text)
	return err
}

// workspaceList never shows a token. When online, each workspace asks GET /api/me
// for its account login (within 2s) and leaves the field empty on failure.
func (c *cli) workspaceList(ctx context.Context, f workspaceFile, home string, offline, jsonOut bool) error {
	type row struct {
		Name    string   `json:"name"`
		Host    string   `json:"host"`
		Account string   `json:"account"`
		Default bool     `json:"default"`
		Dirs    []string `json:"dirs"`
	}
	rows := make([]row, len(f.Names))
	var wg sync.WaitGroup
	for i, name := range f.Names {
		entry := f.Workspaces[name]
		r := row{Name: name, Default: name == f.Default || f.Default == "" && len(f.Names) == 1, Dirs: []string{}}
		if u, err := url.Parse(entry.URL); err == nil {
			r.Host = u.Host
		}
		for _, d := range f.Dirs {
			if d.Workspace == name {
				r.Dirs = append(r.Dirs, d.Path)
			}
		}
		rows[i] = r
		if !offline && validURL(entry.URL) && entry.Token != "" {
			wg.Add(1)
			go func(idx int, cfg config) {
				defer wg.Done()
				rows[idx].Account = c.workspaceAccount(ctx, cfg)
			}(i, config{URL: entry.URL, Token: entry.Token})
		}
	}
	wg.Wait()
	if jsonOut {
		return json.NewEncoder(c.out).Encode(rows)
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(c.out, "워크스페이스가 없다. mt login으로 만든다.")
		return err
	}
	for _, r := range rows {
		line := r.Name + "  " + r.Host
		if r.Account != "" {
			line += "  @" + r.Account
		}
		if r.Default {
			line += "  [기본]"
		}
		if len(r.Dirs) > 0 {
			shown := make([]string, len(r.Dirs))
			for i, d := range r.Dirs {
				shown[i] = tilde(d, home)
			}
			line += "  폴더: " + strings.Join(shown, ", ")
		}
		fmt.Fprintln(c.out, line)
	}
	return nil
}

func (c *cli) workspaceAccount(ctx context.Context, cfg config) string {
	timeout := c.workspaceTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	pctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	b, _, err := c.call(pctx, cfg, http.MethodGet, "/api/me", nil, nil)
	if err != nil {
		return ""
	}
	var me struct {
		Login string `json:"login"`
	}
	if json.Unmarshal(b, &me) != nil {
		return ""
	}
	return strings.TrimSpace(me.Login)
}
