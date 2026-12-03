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

// A profile is a server URL plus the token of one account. The server does not
// know profiles: they only decide where mt sends a request (SPEC §8.7).
//
// config.toml holds them by name. The older shape, url and token at the top,
// is read as the profile "default" and moves to the new shape the next time
// mt writes the file.

const defaultProfile = "default"

const folderRuleNote = "폴더 규칙은 mt가 어느 프로필로 요청을 보낼지 고르는 데만 쓴다. 프로젝트의 저장소 경로나 봇이 일하는 폴더와는 상관없다."

const profileUsage = "사용법: mt profile list [--offline] | use NAME | dir PATH NAME | dir PATH --remove | remove NAME\n" + folderRuleNote

var (
	profileNamePattern = regexp.MustCompile(`^[a-z0-9-]+$`)
	profileHeader      = regexp.MustCompile(`^\[profiles\.([A-Za-z0-9_-]+)\]\s*(#.*)?$`)
	dirsHeader         = regexp.MustCompile(`^\[\[dirs\]\]\s*(#.*)?$`)
)

// profileEntry is one [profiles.NAME] table. extra keeps lines mt does not
// know, so rewriting the file never drops them.
type profileEntry struct {
	URL, Token string
	extra      []string
}

// dirRule is one [[dirs]] entry: requests made from under Path use Profile.
type dirRule struct {
	Path, Profile string
	extra         []string
}

type profileFile struct {
	Default  string
	Names    []string
	Profiles map[string]*profileEntry
	Dirs     []dirRule
	// extra is top-level lines mt does not know; tail is whole tables it does not know.
	extra, tail []string
}

func validProfileName(name string) bool { return profileNamePattern.MatchString(name) }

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

func parseProfiles(data string) (profileFile, error) {
	f := profileFile{Profiles: map[string]*profileEntry{}}
	const (
		rootSec = iota
		profileSec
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
			switch m := profileHeader.FindStringSubmatch(trimmed); {
			case m != nil:
				if _, dup := f.Profiles[m[1]]; dup {
					return f, fmt.Errorf("line %d: profile %q appears twice", n+1, m[1])
				}
				section, current = profileSec, m[1]
				f.Profiles[current] = &profileEntry{}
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
			case section == rootSec && (key == "default" || key == "url" || key == "token"),
				section == profileSec && (key == "url" || key == "token"),
				section == dirSec && (key == "path" || key == "profile"):
			default:
				known = false
			}
		}
		if !known {
			switch section {
			case rootSec:
				f.extra = append(f.extra, line)
			case profileSec:
				f.Profiles[current].extra = append(f.Profiles[current].extra, line)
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
			case "default":
				f.Default = s
			case "url":
				legacy.url = s
				legacy.raw = append(legacy.raw, line)
			case "token":
				legacy.token = s
				legacy.raw = append(legacy.raw, line)
			}
		case profileSec:
			if key == "url" {
				f.Profiles[current].URL = s
			} else {
				f.Profiles[current].Token = s
			}
		case dirSec:
			d := &f.Dirs[len(f.Dirs)-1]
			if key == "path" {
				d.Path = s
			} else {
				d.Profile = s
			}
		}
	}
	if len(legacy.raw) > 0 {
		if _, taken := f.Profiles[defaultProfile]; taken {
			// An explicit profile wins; the old lines stay as they were.
			f.extra = append(f.extra, legacy.raw...)
		} else {
			f.Profiles[defaultProfile] = &profileEntry{URL: legacy.url, Token: legacy.token}
			f.Names = append([]string{defaultProfile}, f.Names...)
			if f.Default == "" {
				f.Default = defaultProfile
			}
		}
	}
	// A rule without a path or profile cannot do anything; drop it.
	kept := f.Dirs[:0]
	for _, d := range f.Dirs {
		if d.Path != "" && d.Profile != "" {
			kept = append(kept, d)
		}
	}
	f.Dirs = kept
	return f, nil
}

func (f profileFile) render() string {
	var b strings.Builder
	if f.Default != "" {
		fmt.Fprintf(&b, "default = %s\n", strconv.Quote(f.Default))
	}
	for _, l := range f.extra {
		b.WriteString(l + "\n")
	}
	for _, name := range f.Names {
		p := f.Profiles[name]
		fmt.Fprintf(&b, "\n[profiles.%s]\nurl = %s\ntoken = %s\n", name, strconv.Quote(p.URL), strconv.Quote(p.Token))
		for _, l := range p.extra {
			b.WriteString(l + "\n")
		}
	}
	for _, d := range f.Dirs {
		fmt.Fprintf(&b, "\n[[dirs]]\npath = %s\nprofile = %s\n", strconv.Quote(d.Path), strconv.Quote(d.Profile))
		for _, l := range d.extra {
			b.WriteString(l + "\n")
		}
	}
	if len(f.tail) > 0 {
		b.WriteString("\n" + strings.Join(f.tail, "\n") + "\n")
	}
	return strings.TrimPrefix(b.String(), "\n")
}

// set stores cfg under name. The first profile becomes the default.
func (f *profileFile) set(name string, cfg config) {
	if p, ok := f.Profiles[name]; ok {
		p.URL, p.Token = cfg.URL, cfg.Token
	} else {
		f.Profiles[name] = &profileEntry{URL: cfg.URL, Token: cfg.Token}
		f.Names = append(f.Names, name)
	}
	if f.Default == "" {
		f.Default = name
	}
}

// remove drops a profile and the folder rules that point at it.
func (f *profileFile) remove(name string) {
	delete(f.Profiles, name)
	names := f.Names[:0]
	for _, n := range f.Names {
		if n != name {
			names = append(names, n)
		}
	}
	f.Names = names
	rules := f.Dirs[:0]
	for _, d := range f.Dirs {
		if d.Profile != name {
			rules = append(rules, d)
		}
	}
	f.Dirs = rules
}

func (f profileFile) unknown(name string) error {
	if len(f.Names) == 0 {
		return errors.New("not logged in; run mt login")
	}
	return fmt.Errorf("없는 프로필: %s. 고를 수 있는 이름: %s", name, strings.Join(f.Names, ", "))
}

// readProfiles reads config.toml; a missing file is an empty one.
func (c *cli) readProfiles() (profileFile, error) {
	data, err := os.ReadFile(c.configPath)
	if errors.Is(err, os.ErrNotExist) {
		return profileFile{Profiles: map[string]*profileEntry{}}, nil
	}
	if err != nil {
		return profileFile{}, fmt.Errorf("read config: %w", err)
	}
	f, err := parseProfiles(string(data))
	if err != nil {
		return profileFile{}, fmt.Errorf("invalid config (%w); run mt login", err)
	}
	return f, nil
}

// writeProfiles replaces config.toml through a temporary file, owner-only.
func (c *cli) writeProfiles(f profileFile) error {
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

// picked is the profile a command runs as, and why. MY-87's runner commands
// choose with the same function.
type picked struct {
	Name   string
	Config config
	Reason string
}

// pickProfile chooses the profile after a run's own token (which the caller
// handles first): --profile, MT_PROFILE, the longest matching folder rule,
// then the default.
func (f profileFile) pickProfile(flag, env, cwd, home string) (picked, error) {
	name, reason := "", ""
	switch {
	case flag != "":
		name, reason = flag, "--profile"
	case env != "":
		name, reason = env, "MT_PROFILE"
	default:
		best := -1
		for _, d := range f.Dirs {
			root, err := canonPath(d.Path, home)
			if err != nil || !under(cwd, root) || len(root) <= best {
				continue
			}
			best, name, reason = len(root), d.Profile, "폴더 규칙 "+tilde(root, home)
		}
		if name == "" {
			if name, reason = f.Default, "기본"; name == "" {
				if len(f.Names) != 1 {
					if len(f.Names) == 0 {
						return picked{}, errors.New("not logged in; run mt login")
					}
					return picked{}, fmt.Errorf("기본 프로필이 없다. mt profile use로 정한다. 고를 수 있는 이름: %s", strings.Join(f.Names, ", "))
				}
				name = f.Names[0]
			}
		}
	}
	entry, ok := f.Profiles[name]
	if !ok {
		return picked{}, f.unknown(name)
	}
	if entry.URL == "" || entry.Token == "" {
		return picked{}, errors.New("not logged in; run mt login")
	}
	cfg := config{URL: entry.URL, Token: entry.Token}
	if len(f.Names) > 1 {
		cfg.Profile = name
	}
	return picked{Name: name, Config: cfg, Reason: reason}, nil
}

// pick reads the file, the environment and the current folder.
func (c *cli) pick(flag string) (picked, error) {
	f, err := c.readProfiles()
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
	return f.pickProfile(flag, os.Getenv("MT_PROFILE"), cwd, c.homeDir())
}

// load is the default profile alone: no flag, MT_PROFILE or folder rule. mt
// runner uses it until MY-87 gives that command its own --profile.
func (c *cli) load() (config, error) {
	f, err := c.readProfiles()
	if err != nil {
		return config{}, err
	}
	p, err := f.pickProfile("", "", "", c.homeDir())
	return p.Config, err
}

// save writes cfg to the default profile, or to "default" in a new file.
func (c *cli) save(cfg config) error { return c.saveProfile("", cfg) }

// saveProfile stores cfg under name; an empty name is the default profile.
// A file mt cannot read is kept as config.toml.bak instead of being lost.
func (c *cli) saveProfile(name string, cfg config) error {
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if !validURL(cfg.URL) || cfg.Token == "" {
		return errors.New("invalid server URL or token; use HTTPS and a valid token")
	}
	f, err := c.readProfiles()
	if err != nil {
		if rerr := os.Rename(c.configPath, c.configPath+".bak"); rerr != nil {
			return fmt.Errorf("keep unreadable config: %w", rerr)
		}
		f = profileFile{Profiles: map[string]*profileEntry{}}
	}
	if name == "" {
		if name = f.Default; name == "" {
			name = defaultProfile
		}
	}
	f.set(name, cfg)
	return c.writeProfiles(f)
}

// profileCommand is `mt profile list|use|dir|remove`.
func (c *cli) profileCommand(ctx context.Context, p []string, opts map[string]string, jsonOut bool) error {
	if len(p) < 2 {
		return errors.New(profileUsage)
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
	f, err := c.readProfiles()
	if err != nil {
		return err
	}
	home := c.homeDir()
	switch {
	case p[1] == "list" && len(p) == 2 && (opts["offline"] == "" || opts["offline"] == "true"):
		return c.profileList(ctx, f, home, opts["offline"] == "true", jsonOut)
	case p[1] == "use" && len(p) == 3:
		if _, ok := f.Profiles[p[2]]; !ok {
			return f.unknown(p[2])
		}
		f.Default = p[2]
		if err := c.writeProfiles(f); err != nil {
			return err
		}
		return c.say(jsonOut, map[string]string{"default": p[2]}, "기본 프로필: "+p[2])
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
		if err := c.writeProfiles(f); err != nil {
			return err
		}
		return c.say(jsonOut, map[string]string{"removed": root}, "폴더 규칙을 지움: "+tilde(root, home))
	case p[1] == "dir" && len(p) == 4 && opts["remove"] == "":
		if _, ok := f.Profiles[p[3]]; !ok {
			return f.unknown(p[3])
		}
		root, err := canonPath(p[2], home)
		if err != nil {
			return err
		}
		replaced := false
		for i, d := range f.Dirs {
			if r, err := canonPath(d.Path, home); err == nil && r == root {
				f.Dirs[i].Path, f.Dirs[i].Profile, replaced = root, p[3], true
				break
			}
		}
		if !replaced {
			f.Dirs = append(f.Dirs, dirRule{Path: root, Profile: p[3]})
		}
		if err := c.writeProfiles(f); err != nil {
			return err
		}
		return c.say(jsonOut, map[string]string{"path": root, "profile": p[3]}, "폴더 규칙: "+tilde(root, home)+" → "+p[3])
	case p[1] == "remove" && len(p) == 3:
		if _, ok := f.Profiles[p[2]]; !ok {
			return f.unknown(p[2])
		}
		if f.Default == p[2] || f.Default == "" && len(f.Names) == 1 {
			return fmt.Errorf("%s는 기본 프로필이다. 다른 프로필을 mt profile use로 기본으로 바꾼 뒤 지운다", p[2])
		}
		f.remove(p[2])
		if err := c.writeProfiles(f); err != nil {
			return err
		}
		return c.say(jsonOut, map[string]string{"removed": p[2]}, "프로필을 지움: "+p[2])
	}
	return errors.New(profileUsage)
}

func (c *cli) say(jsonOut bool, v map[string]string, text string) error {
	if jsonOut {
		return json.NewEncoder(c.out).Encode(v)
	}
	_, err := fmt.Fprintln(c.out, text)
	return err
}

// profileList never shows a token. When online, each profile asks GET /api/me
// for its account login (within 2s) and leaves the field empty on failure.
func (c *cli) profileList(ctx context.Context, f profileFile, home string, offline, jsonOut bool) error {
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
		entry := f.Profiles[name]
		r := row{Name: name, Default: name == f.Default || f.Default == "" && len(f.Names) == 1, Dirs: []string{}}
		if u, err := url.Parse(entry.URL); err == nil {
			r.Host = u.Host
		}
		for _, d := range f.Dirs {
			if d.Profile == name {
				r.Dirs = append(r.Dirs, d.Path)
			}
		}
		rows[i] = r
		if !offline && validURL(entry.URL) && entry.Token != "" {
			wg.Add(1)
			go func(idx int, cfg config) {
				defer wg.Done()
				rows[idx].Account = c.profileAccount(ctx, cfg)
			}(i, config{URL: entry.URL, Token: entry.Token})
		}
	}
	wg.Wait()
	if jsonOut {
		return json.NewEncoder(c.out).Encode(rows)
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(c.out, "프로필이 없다. mt login으로 만든다.")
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

func (c *cli) profileAccount(ctx context.Context, cfg config) string {
	timeout := c.profileTimeout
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
