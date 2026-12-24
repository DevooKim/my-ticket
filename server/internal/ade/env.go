package ade

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Env is a runner's [env] table (SPEC §8.4): the account folders its ADEs,
// gh and git use, such as CLAUDE_CONFIG_DIR. It wins over what the runner
// inherited, and an empty value unsets the variable. The values stay on the
// machine: not in logs, not sent to the server.
type Env map[string]string

var envKey = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// CheckEnvKey refuses names that are not plain variable names, and those
// the runner itself relies on: PATH puts mt in front of the agent's PATH,
// HOME anchors every default folder, MT_* picks mt's own folders, and TERN_*
// and HC_* tell a program which Tern pane or Herdr terminal it is in.
func CheckEnvKey(key string) error {
	switch {
	case !envKey.MatchString(key):
		return fmt.Errorf("env key %q: use capital letters, digits and _", key)
	case key == "PATH" || key == "HOME" || strings.HasPrefix(key, "MT_") || strings.HasPrefix(key, "TERN_") || strings.HasPrefix(key, "HC_"):
		return fmt.Errorf("env key %s: the runner relies on it and cannot take it from [env]", key)
	}
	return nil
}

// Keys returns the variable names, sorted.
func (e Env) Keys() []string {
	keys := make([]string, 0, len(e))
	for key := range e {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// Expand turns a leading ~ into home.
func (e Env) Expand(home string) Env {
	if e == nil {
		return nil
	}
	out := make(Env, len(e))
	for key, value := range e {
		if home != "" && (value == "~" || strings.HasPrefix(value, "~/")) {
			value = filepath.Join(home, value[1:])
		}
		out[key] = value
	}
	return out
}

// Getenv is what a process started with e would read for key.
func (e Env) Getenv(key string) string {
	if value, ok := e[key]; ok {
		return value
	}
	return os.Getenv(key)
}

// Environ applies e on top of base, a list of KEY=value.
func (e Env) Environ(base []string) []string {
	if len(e) == 0 {
		return base
	}
	out := make([]string, 0, len(base)+len(e))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if _, ok := e[key]; !ok {
			out = append(out, kv)
		}
	}
	for _, key := range e.Keys() {
		if e[key] != "" {
			out = append(out, key+"="+e[key])
		}
	}
	return out
}

// Wrap runs argv under env(1) with e applied, for tools that start a program
// from an argv alone: the execution tool's terminal takes its environment
// from the tool, not from the runner.
func (e Env) Wrap(argv []string) []string {
	if len(e) == 0 {
		return argv
	}
	out := []string{"env"}
	for _, key := range e.Keys() {
		if e[key] == "" {
			out = append(out, "-u", key)
		}
	}
	for _, key := range e.Keys() {
		if e[key] != "" {
			out = append(out, key+"="+e[key])
		}
	}
	return append(out, argv...)
}

// WithTools adds dir to a PATH that argv, a command.<ade> line, sets through
// env(1): env replaces the PATH the terminal got, where dir comes first.
func WithTools(dir string, argv []string) []string {
	argv = slices.Clone(argv)
	if dir == "" || len(argv) == 0 || filepath.Base(argv[0]) != "env" {
		return argv
	}
	for i := 1; i < len(argv) && strings.Contains(argv[i], "="); i++ {
		if value, ok := strings.CutPrefix(argv[i], "PATH="); ok {
			argv[i] = "PATH=" + dir + string(filepath.ListSeparator) + value
		}
	}
	return argv
}

// Redact replaces the values in text with $KEY, for output the runner
// passes on from a tool that may print the folders it was given.
func (e Env) Redact(text string) string {
	keys := e.Keys()
	// Longer values first, so one that contains another is replaced whole.
	slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(len(e[b]), len(e[a])) })
	for _, key := range keys {
		if e[key] != "" {
			text = strings.ReplaceAll(text, e[key], "$"+key)
		}
	}
	return text
}
