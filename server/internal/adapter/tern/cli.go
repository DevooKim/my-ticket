package tern

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"my-ticket/server/internal/adapter"
)

// callTimeout bounds one tern command; the runner calls them from its socket loop.
const callTimeout = 30 * time.Second

func (a *Adapter) bin() string {
	if a.Bin != "" {
		return a.Bin
	}
	return "tern"
}

// call runs one tern command. A pane given is found in whichever window has
// it; without one the command names the window itself.
func (a *Adapter) call(ctx context.Context, pane int64, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.bin(), args...)
	cmd.Env = a.environ(os.Environ(), pane)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, describe(args[0], err, stderr.Bytes())
	}
	return out, nil
}

// environ drops what ties a command to the pane the runner itself was
// started in: Tern would look in that pane's window. The other TERN_* stay;
// they are how tern finds its daemon. With Home set they name the one there,
// and the programs it runs inherit that.
func (a *Adapter) environ(env []string, pane int64) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		return slices.Contains([]string{"TERN_PANE", "TERN_PANE_SOCKET", "TERN_WINDOW_KEY", "TERN_WINDOW_SOCKET", "TERN_IDENTITY", "TERN_ACP"}, key)
	})
	if a.Home != "" {
		env = append(env, "TERN_CONFIG_DIR="+a.Home, "TERN_DAEMON_SOCKET="+socket(a.Home))
	}
	if pane != 0 {
		env = append(env, "TERN_PANE="+strconv.FormatInt(pane, 10))
	}
	return env
}

func missing(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
}

// describe adds what tern printed. Its words follow the system language, so
// nothing is ever decided by them.
func describe(command string, err error, stderr []byte) error {
	if missing(err) {
		return fmt.Errorf("tern 없음: %w", err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(stderr)), "\n")
	if line = strings.TrimPrefix(line, "tern "+command+": "); line != "" {
		return fmt.Errorf("tern %s: %s: %w", command, adapter.Clip(line, 300), err)
	}
	return fmt.Errorf("tern %s: %w", command, err)
}

// look reads Tern's sessions and panes. When no daemon answers it starts
// one: Tern then brings the sessions of the last one back, so a terminal is
// either there or known to be gone.
func (a *Adapter) look(ctx context.Context) (*state, error) {
	s, err := a.inspect(ctx)
	if err == nil || missing(err) || ctx.Err() != nil {
		return s, err
	}
	a.starting.Lock()
	defer a.starting.Unlock()
	// A daemon without sessions ends by itself, and one about to end still
	// keeps another from starting, so it is asked for again.
	for range 5 {
		if s, err = a.inspect(ctx); err == nil {
			return s, nil
		}
		if err := a.daemon(ctx); err != nil {
			return nil, err
		}
		for range 20 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			if s, err = a.inspect(ctx); err == nil {
				return s, nil
			}
		}
	}
	return nil, err
}

func (a *Adapter) inspect(ctx context.Context) (*state, error) {
	out, err := a.call(ctx, 0, "inspect", "--window", "", "--json")
	if err != nil {
		return nil, err
	}
	var s state
	if err := json.Unmarshal(out, &s); err != nil {
		return nil, fmt.Errorf("tern inspect: unexpected output %q", adapter.Clip(string(out), 200))
	}
	return &s, nil
}

// daemon starts Tern's session daemon in the background. It outlives the
// runner on macOS, but systemd ends everything a unit started along with it:
// there the daemon gets a scope of its own, or restarting the runner would
// end every session, the user's own too.
func (a *Adapter) daemon(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := a.prepare(); err != nil {
		return err
	}
	// mt's folders are the runner's; every program in Tern would inherit them.
	env := slices.DeleteFunc(a.environ(os.Environ(), 0), func(kv string) bool { return strings.HasPrefix(kv, "MT_") })
	start := func(argv ...string) error {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			return describe("daemon", err, out)
		}
		return nil
	}
	a.log().Info("starting the Tern session daemon")
	if runtime.GOOS == "linux" {
		if err := start("systemd-run", "--user", "--scope", "--quiet", "--", a.bin(), "daemon", "--login"); err == nil {
			return nil
		}
	}
	return start(a.bin(), "daemon", "--login")
}

// state is what `tern inspect --json` tells: the sessions of a window, and
// the panes of every window.
type state struct {
	Sessions []session  `json:"sessions"`
	Panes    []paneInfo `json:"panes"`
}

type paneInfo struct {
	Pane   int64    `json:"pane"`
	Args   []string `json:"args"`
	Exited *int     `json:"exited"`
	Title  string   `json:"title"`
	Quiet  int64    `json:"quiet_ms"`
}

type session struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Tabs []struct {
		Blocks []struct {
			ID      int64  `json:"id"`
			Command string `json:"command"`
		} `json:"blocks"`
	} `json:"tabs"`
	Parked []json.RawMessage `json:"parked"`
}

// free is name, or with a number while another session has it: Tern refuses
// a name twice, and an ended terminal keeps its session.
func (s *state) free(name string) string {
	taken := func(name string) bool {
		return slices.ContainsFunc(s.Sessions, func(s session) bool { return s.Name == name })
	}
	free := name
	for n := 2; taken(free); n++ {
		free = fmt.Sprintf("%s (%d)", name, n)
	}
	return free
}

// term is one pane this app started.
type term struct {
	label
	pane int64
	// live says the agent it was started with may still run.
	live bool
	// restored says Tern lost the program in a crash or a reboot and put a
	// shell, or the agent's resumed session, in its place.
	restored bool
	exited   *int
	title    string
	quiet    time.Duration
	// session and name are empty for a pane in a window other than the first.
	session int64
	name    string
	// alone says the session has no other pane.
	alone bool
	// handed is the tag of the run that took the terminal over.
	handed string
}

func (t term) of(run string) bool {
	if t.handed != "" {
		return t.handed == tag(run)
	}
	return t.run == run
}

// label marks a terminal as this app's, inside its command line.
type label struct{ issue, run, runner string }

func (l label) String() string { return "my-ticket:" + l.issue + ":" + l.run + ":" + l.runner }

// labeled finds a label where wrap puts it, before anything a message says.
var labeled = regexp.MustCompile(`^/bin/sh -c .*? '?my-ticket:([\w-]*):([\w-]*):([\w-]*)`)

func labelOf(command string) (label, bool) {
	m := labeled.FindStringSubmatch(command)
	if m == nil {
		return label{}, false
	}
	return label{issue: m[1], run: m[2], runner: m[3]}, true
}

// terminals lists the panes this app started and still knows of, live or not.
func (a *Adapter) terminals(ctx context.Context) ([]term, error) {
	s, err := a.look(ctx)
	if err != nil {
		return nil, err
	}
	var list []term
	for _, p := range s.Panes {
		t := term{pane: p.Pane, exited: p.Exited, title: p.Title, quiet: time.Duration(p.Quiet) * time.Millisecond}
		ours := false
		for _, arg := range p.Args {
			if l, ok := labelOf(arg); ok {
				t.label, t.live, ours = l, p.Exited == nil, true
				break
			}
		}
		for _, in := range s.Sessions {
			panes, command, here := len(in.Parked), "", false
			for _, tab := range in.Tabs {
				panes += len(tab.Blocks)
				for _, b := range tab.Blocks {
					if b.ID == p.Pane {
						command, here = b.Command, true
					}
				}
			}
			if !here {
				continue
			}
			t.session, t.name, t.alone = in.ID, in.Name, panes == 1
			if !ours {
				// Only the session still tells what the pane once ran.
				t.label, ours = labelOf(command)
				t.restored = ours
			}
		}
		if !ours {
			continue
		}
		if m := handed.FindStringSubmatch(t.name); m != nil && strings.HasPrefix(t.name, t.issue) {
			t.handed = m[2]
		}
		a.note(t.pane, func(n *notes) {
			if n.run != "" {
				t.handed = tag(n.run)
			}
		})
		list = append(list, t)
	}
	return list, nil
}

// titleRunes keeps a session's name readable in Tern's sidebar.
const titleRunes = 40

// sessionName is what a person sees in Tern: the issue and its title.
func sessionName(issue, title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if utf8.RuneCountInString(title) > titleRunes {
		title = strings.TrimSpace(string([]rune(title)[:titleRunes])) + "…"
	}
	return strings.TrimSpace(issue + " " + title)
}

// handed matches a session's name that ends in the run it was handed to.
var handed = regexp.MustCompile(`^(.*) · (\w{1,6})$`)

func handedTo(name, run string) string {
	if m := handed.FindStringSubmatch(name); m != nil {
		name = m[1]
	}
	return name + " · " + tag(run)
}

// tag is the end of a run's id, the part of a UUIDv7 that is random.
func tag(run string) string {
	run = strings.ReplaceAll(run, "-", "")
	return run[max(0, len(run)-6):]
}

// process is what runs in a pane: the program it was started with, and the
// one in the foreground.
type process struct {
	Child *struct {
		PID int `json:"pid"`
	} `json:"child"`
	Group      int `json:"group"`
	Foreground *struct {
		PID int `json:"pid"`
	} `json:"foreground"`
}

// busy says a person started something in the shell that stands in the pane.
func (p process) busy() bool {
	return p.Child != nil && p.Foreground != nil && p.Child.PID != p.Foreground.PID
}

func (a *Adapter) process(ctx context.Context, pane int64) (process, error) {
	out, err := a.call(ctx, pane, "process", strconv.FormatInt(pane, 10), "--json")
	if err != nil {
		return process{}, err
	}
	var p process
	if err := json.Unmarshal(out, &p); err != nil {
		return p, fmt.Errorf("tern process: unexpected output %q", adapter.Clip(string(out), 200))
	}
	return p, nil
}
