package runner

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"my-ticket/server/internal/ade"
)

// ConfigDir is ~/.config/my-ticket, or $XDG_CONFIG_HOME/my-ticket.
func ConfigDir() (string, error) { return xdgDir("XDG_CONFIG_HOME", ".config") }

// StateDir is ~/.local/state/my-ticket, or $XDG_STATE_HOME/my-ticket.
func StateDir() (string, error) { return xdgDir("XDG_STATE_HOME", filepath.Join(".local", "state")) }

func xdgDir(env, fallback string) (string, error) {
	if dir := os.Getenv(env); filepath.IsAbs(dir) {
		return filepath.Join(dir, "my-ticket"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home: %w", err)
	}
	return filepath.Join(home, fallback, "my-ticket"), nil
}

// Config is runner.toml. ADEs overrides detection when set. Commands maps an
// ADE to the start of its command line (`command.pi = ["env", "PATH=…", "/…/pi"]`)
// for machines where the bare name is not enough. IdleAfter is how long an
// agent may sit idle before the runner reports it (`idle_after = "30s"`);
// zero leaves the default. Env is the [env] table as written, before ~ is
// expanded.
type Config struct {
	URL       string
	Token     string
	ID        string
	Name      string
	Tool      string
	ADEs      []string
	Commands  map[string][]string
	IdleAfter time.Duration
	Env       ade.Env
	// Sessions is Separate when runs get a Tern apart from the person's own;
	// empty and Shared put them into theirs.
	Sessions string
	// Workspace is the runner workspace the file belongs to, "" for the default
	// one. mt sets it; it is not stored in the file.
	Workspace string
	// TernHome is where a separate Tern lives. mt sets it as well.
	TernHome string
}

// Values of Config.Sessions.
const (
	Shared   = "shared"
	Separate = "separate"
)

// DefaultTool is the execution tool of a runner that names none.
const DefaultTool = "tern"

// LoadConfig reads the flat `key = value` subset of TOML that SaveConfig writes.
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, errors.New("runner not registered; run mt runner register")
	}
	var cfg Config
	table := ""
	for n, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if name, ok := strings.CutPrefix(line, "["); ok {
			if table, ok = strings.CutSuffix(name, "]"); !ok || table != "env" {
				return cfg, fmt.Errorf("runner.toml line %d: unknown table %s; only [env] is known", n+1, line)
			}
			if cfg.Env != nil {
				return cfg, fmt.Errorf("runner.toml line %d: [env] appears twice", n+1)
			}
			cfg.Env = ade.Env{}
			continue
		}
		key, raw, ok := strings.Cut(line, "=")
		if !ok {
			return cfg, fmt.Errorf("runner.toml line %d: expected key = value", n+1)
		}
		key, raw = strings.TrimSpace(key), strings.TrimSpace(raw)
		if table == "env" {
			if err := ade.CheckEnvKey(key); err != nil {
				return cfg, fmt.Errorf("runner.toml line %d: %w", n+1, err)
			}
			if _, ok := cfg.Env[key]; ok {
				return cfg, fmt.Errorf("runner.toml line %d: %s appears twice in [env]", n+1, key)
			}
			value, err := strconv.Unquote(raw)
			if err != nil {
				return cfg, fmt.Errorf("runner.toml line %d: value must be a quoted string", n+1)
			}
			cfg.Env[key] = value
			continue
		}
		if name, ok := strings.CutPrefix(key, "command."); key == "ades" || ok {
			list, err := parseList(raw)
			if err != nil {
				return cfg, fmt.Errorf("runner.toml line %d: %w", n+1, err)
			}
			switch {
			case key == "ades":
				cfg.ADEs = list
			case !slices.Contains(ade.Names(), name):
				return cfg, fmt.Errorf("runner.toml line %d: unknown ADE %q", n+1, name)
			case len(list) == 0:
				return cfg, fmt.Errorf("runner.toml line %d: command must not be empty", n+1)
			default:
				if cfg.Commands == nil {
					cfg.Commands = map[string][]string{}
				}
				cfg.Commands[name] = list
			}
			continue
		}
		value, err := strconv.Unquote(raw)
		if err != nil {
			return cfg, fmt.Errorf("runner.toml line %d: value must be a quoted string", n+1)
		}
		switch key {
		case "url":
			cfg.URL = value
		case "token":
			cfg.Token = value
		case "id":
			cfg.ID = value
		case "name":
			cfg.Name = value
		case "tool":
			cfg.Tool = value
		case "sessions":
			if value != Shared && value != Separate {
				return cfg, fmt.Errorf("runner.toml line %d: sessions must be %q or %q", n+1, Shared, Separate)
			}
			cfg.Sessions = value
		case "idle_after":
			d, err := time.ParseDuration(value)
			if err != nil || d < time.Second {
				return cfg, fmt.Errorf("runner.toml line %d: idle_after must be a duration of at least 1s, like \"30s\"", n+1)
			}
			cfg.IdleAfter = d
		}
	}
	if cfg.URL == "" || cfg.Token == "" {
		return cfg, errors.New("runner not registered; run mt runner register")
	}
	if cfg.Tool == "" {
		cfg.Tool = DefaultTool
	}
	return cfg, nil
}

// Set changes one text setting in runner.toml and leaves every other line, a
// person's comments among them, as it is.
func Set(path, setting, value string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read runner.toml: %w", err)
	}
	line := setting + " = " + strconv.Quote(value)
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "[") {
			break
		}
		if key, _, ok := strings.Cut(l, "="); ok && strings.TrimSpace(key) == setting {
			lines[i] = line
			return writePrivate(path, []byte(strings.Join(lines, "\n")))
		}
	}
	return writePrivate(path, []byte(line+"\n"+string(data)))
}

func parseList(raw string) ([]string, error) {
	inner, ok := strings.CutPrefix(raw, "[")
	if inner, ok = strings.CutSuffix(inner, "]"); !ok {
		return nil, errors.New(`list must look like ["a", "b"]`)
	}
	list := []string{}
	// Items are read one quoted string at a time: a comma inside one is text.
	for rest := strings.TrimSpace(inner); rest != ""; {
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil, errors.New("list items must be quoted strings")
		}
		value, err := strconv.Unquote(quoted)
		if err != nil {
			return nil, errors.New("list items must be quoted strings")
		}
		list = append(list, value)
		rest = strings.TrimSpace(rest[len(quoted):])
		if rest == "" {
			break
		}
		if rest, ok = strings.CutPrefix(rest, ","); !ok {
			return nil, errors.New("list items must be separated by commas")
		}
		rest = strings.TrimSpace(rest)
	}
	return list, nil
}

// SaveConfig writes runner.toml with owner-only permissions.
func SaveConfig(path string, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config folder: %w", err)
	}
	var b strings.Builder
	for _, kv := range [][2]string{{"url", cfg.URL}, {"token", cfg.Token}, {"id", cfg.ID}, {"name", cfg.Name}, {"tool", cfg.Tool}, {"sessions", cfg.Sessions}} {
		if kv[1] != "" {
			fmt.Fprintf(&b, "%s = %s\n", kv[0], strconv.Quote(kv[1]))
		}
	}
	if cfg.ADEs != nil {
		fmt.Fprintf(&b, "ades = %s\n", quoteList(cfg.ADEs))
	}
	if cfg.IdleAfter > 0 {
		fmt.Fprintf(&b, "idle_after = %s\n", strconv.Quote(cfg.IdleAfter.String()))
	}
	for _, name := range ade.Names() {
		if command := cfg.Commands[name]; len(command) > 0 {
			fmt.Fprintf(&b, "command.%s = %s\n", name, quoteList(command))
		}
	}
	// A table holds every line after it, so it comes last.
	if len(cfg.Env) > 0 {
		b.WriteString("\n[env]\n")
		for _, key := range cfg.Env.Keys() {
			fmt.Fprintf(&b, "%s = %s\n", key, strconv.Quote(cfg.Env[key]))
		}
	}
	return writePrivate(path, []byte(b.String()))
}

func quoteList(list []string) string {
	quoted := make([]string, len(list))
	for i, item := range list {
		quoted[i] = strconv.Quote(item)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// DetectADEs lists the known ADEs (SPEC §3) found on PATH or given a command
// in runner.toml.
func DetectADEs(commands map[string][]string) []string {
	found := []string{}
	for _, name := range ade.Names() {
		_, err := exec.LookPath(name)
		if err == nil || len(commands[name]) > 0 {
			found = append(found, name)
		}
	}
	return found
}

// LaunchdLabel names the launchd job that keeps `mt runner start` alive.
const LaunchdLabel = "my-ticket.runner"

// SystemdUnit names the systemd user unit that does the same on Linux.
const SystemdUnit = "my-ticket-runner.service"

// ServiceNames are the launchd label and systemd unit of a runner workspace.
// The default workspace ("") keeps the names runners were installed under
// before workspaces existed.
func ServiceNames(workspace string) (label, unit string) {
	if workspace == "" {
		return LaunchdLabel, SystemdUnit
	}
	return LaunchdLabel + "." + workspace, "my-ticket-runner-" + workspace + ".service"
}

// Plist builds the launchd agent label that runs program with args. env
// carries PATH so the agent finds ADEs that launchd's minimal PATH would miss.
func Plist(label, program string, args []string, env map[string]string, logPath string) []byte {
	var b strings.Builder
	esc := func(s string) string {
		var out strings.Builder
		_ = xml.EscapeText(&out, []byte(s))
		return out.String()
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + esc(label) + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + esc(program) + `</string>
`)
	for _, arg := range args {
		b.WriteString("\t\t<string>" + esc(arg) + "</string>\n")
	}
	b.WriteString(`	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ProcessType</key>
	<string>Interactive</string>
`)
	if len(env) > 0 {
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		keys := make([]string, 0, len(env))
		for key := range env {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			b.WriteString("\t\t<key>" + esc(key) + "</key>\n\t\t<string>" + esc(env[key]) + "</string>\n")
		}
		b.WriteString("\t</dict>\n")
	}
	b.WriteString("\t<key>StandardOutPath</key>\n\t<string>" + esc(logPath) + "</string>\n")
	b.WriteString("\t<key>StandardErrorPath</key>\n\t<string>" + esc(logPath) + "</string>\n")
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String())
}

// Unit builds the systemd user unit for `mt runner start`: the same program,
// arguments and environment as Plist, restarted when it dies. Output goes to
// the journal. No network target: a user manager has none, and the runner
// reconnects on its own.
func Unit(program string, args []string, env map[string]string) []byte {
	// Values sit inside double quotes; % and $ are expanded by systemd, and a
	// newline would start another directive.
	esc := func(s string) string {
		return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "\n", `\n`).Replace(s)
	}
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=my-ticket runner\n\n[Service]\n")
	// The arguments are mt's own words and workspace names, which need no quoting.
	b.WriteString("ExecStart=\"" + strings.ReplaceAll(esc(program), "$", "$$") + "\" " + strings.Join(args, " ") + "\n")
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		b.WriteString("Environment=\"" + esc(key+"="+env[key]) + "\"\n")
	}
	// A pause keeps a runner that exits at once from spinning.
	b.WriteString("Restart=always\nRestartSec=5\n\n[Install]\nWantedBy=default.target\n")
	return []byte(b.String())
}
