// Package tern drives Tern through its `tern` CLI (SPEC §8.5). Each run is
// one Tern session with one pane, whose id is the terminal's address.
//
// Tern has no labels. The pane's command line names the issue, the run and
// the runner, so a terminal is found again without its address; a run that
// takes a terminal over is named at the end of the session's name.
package tern

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/ade"
)

// Adapter is the Tern execution tool.
type Adapter struct {
	// Bin is the tern executable; empty means "tern" on PATH.
	Bin string
	// Commands replaces an ADE's executable (runner.toml command.<ade>).
	Commands map[string][]string
	// Tools is put first on the terminal's PATH so the agent finds `mt`.
	// Tern gives its programs the login shell's environment, not the runner's.
	Tools string
	// Env is the runner's [env], set on the agent's command line for the
	// same reason.
	Env ade.Env
	// Runner is the runner's ID. Runners on one machine share Tern, and each
	// touches only the terminals that carry its own.
	Runner string
	// Home is the folder of a Tern kept apart from the person's own, so runs
	// stay out of its list; empty means the person's Tern.
	Home string
	// Settings is the person's Tern settings folder; empty means its usual place.
	Settings string
	Log      *slog.Logger
	// Retry is the first wait before following events again after Tern
	// stopped answering; it doubles up to MaxRetry.
	Retry    time.Duration
	MaxRetry time.Duration
	// Look is how often a terminal is looked at while it waits for a person
	// or its agent has not started: Tern reports neither a second question
	// nor a dialog the agent itself does not report (3s).
	Look time.Duration
	// StartWait is how long an agent may take to start working before a
	// screen that stands still is taken for a question (20s).
	StartWait time.Duration
	// Grace is how long a stopped agent has to end before it is killed (5s).
	Grace time.Duration

	// starting keeps callers from starting Tern's daemon at the same time.
	starting sync.Mutex
	mu       sync.Mutex
	panes    map[int64]*notes
}

// notes is what this process knows about a pane beyond what Tern tells.
type notes struct {
	// started is set by Start and cleared once the agent works.
	started time.Time
	// run is the run the terminal was handed to.
	run string
	// asks is set while a still screen passes for a question.
	asks bool
	// asked is the question last handed on, by a watch or as a reply to input.
	asked string
}

var (
	_ adapter.Adapter  = (*Adapter)(nil)
	_ adapter.Screener = (*Adapter)(nil)
)

func New(commands map[string][]string, log *slog.Logger) *Adapter {
	return &Adapter{Commands: commands, Log: log}
}

func (a *Adapter) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

func orDefault(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

// note runs f on what is known of a pane.
func (a *Adapter) note(pane int64, f func(*notes)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.panes == nil {
		a.panes = map[int64]*notes{}
	}
	if a.panes[pane] == nil {
		a.panes[pane] = &notes{}
	}
	f(a.panes[pane])
}

func (a *Adapter) forget(pane int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.panes, pane)
}

// apart starts the addresses in a Tern of its own: both Terns count their
// panes from the start, so a bare number would name one in each.
const apart = "mt:"

// address is a pane's id. It is false for another tool's terminal and for one
// in the other Tern, from before the runner's settings changed.
func (a *Adapter) address(terminal string) (int64, bool) {
	number, own := strings.CutPrefix(terminal, apart)
	pane, err := strconv.ParseInt(number, 10, 64)
	return pane, err == nil && pane > 0 && own == (a.Home != "")
}

func (a *Adapter) terminal(pane int64) string {
	if a.Home != "" {
		return apart + id(pane)
	}
	return id(pane)
}

func id(pane int64) string { return strconv.FormatInt(pane, 10) }

var errGone = errors.New("terminal is gone")

// lookup finds a terminal of this runner, live or not.
func (a *Adapter) lookup(ctx context.Context, terminal string) (*term, error) {
	pane, ok := a.address(terminal)
	if !ok {
		return nil, fmt.Errorf("terminal %s: %w", terminal, errGone)
	}
	list, err := a.terminals(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range list {
		if t.pane == pane && t.runner == a.Runner {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("terminal %s: %w", terminal, errGone)
}

// find looks a live terminal of this runner up.
func (a *Adapter) find(ctx context.Context, terminal string) (*term, error) {
	t, err := a.lookup(ctx, terminal)
	if err == nil && !t.live {
		return nil, fmt.Errorf("terminal %s: %w", terminal, errGone)
	}
	return t, err
}

// Start opens a session whose one pane runs the job's ADE with its first message.
func (a *Adapter) Start(ctx context.Context, job adapter.Job) (string, error) {
	argv, err := ade.Command(job.ADE, a.Commands[job.ADE], job.Model, job.Effort, job.Mode, job.TrustFolder, job.Message)
	if err != nil {
		return "", err
	}
	// Tern starts a program in the home folder when its own folder is missing.
	if info, err := os.Stat(job.Worktree); err != nil {
		return "", fmt.Errorf("작업 폴더 없음: %w", err)
	} else if !info.IsDir() {
		return "", fmt.Errorf("작업 폴더 없음: %s", job.Worktree)
	}
	state, err := a.look(ctx)
	if err != nil {
		return "", err
	}
	args := []string{"new", "session", state.free(sessionName(job.Issue, job.Title)), "--window", "", "--cwd", job.Worktree, "--keep-open", "--json", "--"}
	out, err := a.call(ctx, 0, append(args, a.wrap(job, argv)...)...)
	if err != nil {
		return "", err
	}
	var made struct {
		Block int64 `json:"block"`
	}
	if err := json.Unmarshal(out, &made); err != nil || made.Block == 0 {
		return "", fmt.Errorf("tern new: unexpected output %q", adapter.Clip(string(out), 200))
	}
	a.forget(made.Block)
	a.note(made.Block, func(n *notes) { n.started = time.Now() })
	return a.terminal(made.Block), nil
}

// wrap puts the label, the mt folder and [env] around the ADE's command.
// The shell is there even with nothing to set: after a crash or a reboot
// Tern runs a bare `claude "…"` again from its first message, while a pane
// that ran a shell command comes back as a plain shell.
func (a *Adapter) wrap(job adapter.Job, argv []string) []string {
	argv = a.Env.Wrap(ade.WithTools(a.Tools, argv))
	mark := label{issue: job.Issue, run: job.Run, runner: a.Runner}.String()
	if a.Tools == "" {
		return append([]string{"/bin/sh", "-c", `exec "$@"`, mark}, argv...)
	}
	return append([]string{"/bin/sh", "-c", `PATH="$1${PATH:+:$PATH}"; export PATH; shift; exec "$@"`, mark, a.Tools}, argv...)
}

// Adopt hands the terminal to another run, named at the end of the session's
// name from then on.
func (a *Adapter) Adopt(ctx context.Context, terminal, run string) error {
	t, err := a.find(ctx, terminal)
	if err != nil {
		return err
	}
	if t.of(run) {
		return nil
	}
	a.note(t.pane, func(n *notes) { n.run = run })
	if !strings.HasPrefix(t.name, t.issue) {
		// A person renamed the session or moved the pane into one of theirs.
		return nil
	}
	_, err = a.call(ctx, t.pane, "rename", id(t.session), handedTo(t.name, run))
	return err
}

// Evict closes the live terminals this runner started for the run, so a
// start after a crash between `tern new` and saving the address leaves no
// second agent. A run's new token replaces the old one, so the old agent is
// not adopted.
func (a *Adapter) Evict(ctx context.Context, issue, run string) error {
	mine, err := a.mine(ctx, issue, run)
	if err != nil || len(mine) == 0 {
		return err
	}
	var failed []error
	for _, t := range mine {
		if t.live {
			failed = append(failed, a.stop(ctx, t))
		}
	}
	if err := errors.Join(failed...); err != nil {
		return err
	}
	return a.Remove(ctx, issue, run)
}

// Deliver pastes text into the terminal and submits it. Tern types into any
// terminal, so one that waits for a person is refused here: its question
// belongs to that person.
func (a *Adapter) Deliver(ctx context.Context, terminal, text string) error {
	t, err := a.find(ctx, terminal)
	if err != nil {
		return err
	}
	if asks, err := a.asks(ctx, t); err != nil {
		return err
	} else if asks {
		return errors.New("터미널이 사람의 답을 기다림")
	}
	if _, err := a.call(ctx, t.pane, "send", id(t.pane), "paste", "--", text); err != nil {
		return err
	}
	_, err = a.call(ctx, t.pane, "send", id(t.pane), "keys", "enter")
	return err
}

// SendInput is the human-only counterpart to Deliver: it types only while
// the run's terminal waits for a person.
func (a *Adapter) SendInput(ctx context.Context, run, terminal string, input adapter.TerminalInput) (string, error) {
	if !input.Valid() {
		return "", errors.New("invalid terminal input")
	}
	t, err := a.find(ctx, terminal)
	if err != nil {
		return "", err
	}
	if asks, err := a.asks(ctx, t); err != nil {
		return "", err
	} else if !asks || !t.of(run) {
		return "", errors.New("terminal is not waiting for this run")
	}
	before := a.dialog(ctx, t.pane)
	if input.Key != "text" {
		if _, err := a.call(ctx, t.pane, "send", id(t.pane), "keys", input.Key); err != nil {
			return "", err
		}
		return reply(a.redrawn(ctx, t.pane, before)), nil
	}
	if _, err := a.call(ctx, t.pane, "send", id(t.pane), "text", "--", input.Text); err != nil {
		return "", err
	}
	after := a.redrawn(ctx, t.pane, before)
	// A menu takes one character as a key, and Enter would then answer the
	// question after it. Only text that stands on the screen is submitted.
	typed := letters(input.Text)
	if utf8.RuneCountInString(typed) < 2 || strings.Count(letters(after), typed) <= strings.Count(letters(before), typed) {
		return reply(after), nil
	}
	if _, err := a.call(ctx, t.pane, "send", id(t.pane), "keys", "enter"); err != nil {
		return "", err
	}
	return reply(a.redrawn(ctx, t.pane, after)), nil
}

func reply(screen string) string {
	if screen == "" {
		return ""
	}
	return adapter.Dialog("", screen)
}

// redrawn waits a moment for the program to redraw the question that showed
// before, and returns what shows then.
func (a *Adapter) redrawn(ctx context.Context, pane int64, before string) string {
	screen := before
	for range 6 {
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(40 * time.Millisecond):
		}
		if screen = a.dialog(ctx, pane); screen != "" && screen != before {
			break
		}
	}
	if screen == "" {
		return ""
	}
	// The reply carries this question, so the watch need not report it again.
	a.note(pane, func(n *notes) { n.asked = screen })
	return screen
}

// letters is text without spaces, line breaks and frames, to find a line
// again that the terminal wrapped.
func letters(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || frame(r) {
			return -1
		}
		return r
	}, text)
}

// Cancel ends the terminal's agent. The pane stays so its screen can still
// be read. Nothing is typed: a key could answer a question on the screen.
// After a crash or a reboot there is no screen of the agent left to read, and
// what Tern put in its place goes.
func (a *Adapter) Cancel(ctx context.Context, terminal string) error {
	t, err := a.lookup(ctx, terminal)
	switch {
	case errors.Is(err, errGone):
		return nil
	case err != nil:
		return err
	case t.live:
		return a.stop(ctx, *t)
	case t.restored:
		return a.drop(ctx, *t)
	}
	return nil
}

// stop signals the agent's process group and waits until its pane ended.
func (a *Adapter) stop(ctx context.Context, t term) error {
	defer a.forget(t.pane)
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		child, err := a.process(ctx, t.pane)
		if err != nil {
			return err
		}
		if child.Group > 1 {
			if err := syscall.Kill(-child.Group, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
				return fmt.Errorf("stop terminal %d: %w", t.pane, err)
			}
		}
		for end := time.Now().Add(orDefault(a.Grace, 5*time.Second)); time.Now().Before(end); {
			live, err := a.live(ctx, t.pane)
			if err != nil || !live {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return fmt.Errorf("terminal %d did not end", t.pane)
}

func (a *Adapter) live(ctx context.Context, pane int64) (bool, error) {
	list, err := a.terminals(ctx)
	return slices.ContainsFunc(list, func(t term) bool { return t.pane == pane && t.live }), err
}

// Remove deletes the ended terminals of an issue, or of one of its runs. A
// live one is left alone; for a run that is an error, since its terminal
// should have ended.
func (a *Adapter) Remove(ctx context.Context, issue, run string) error {
	mine, err := a.mine(ctx, issue, run)
	if err != nil {
		return err
	}
	var failed []error
	for _, t := range mine {
		if t.live {
			if run != "" {
				failed = append(failed, fmt.Errorf("terminal %d is still live", t.pane))
			}
			continue
		}
		failed = append(failed, a.drop(ctx, t))
	}
	return errors.Join(failed...)
}

// drop deletes a terminal whose agent has ended. The shell a crash left in
// one may be in use by a person, and is theirs then.
func (a *Adapter) drop(ctx context.Context, t term) error {
	if t.restored {
		if child, err := a.process(ctx, t.pane); err != nil || child.busy() {
			return err
		}
	}
	args := []string{"close", id(t.pane)}
	if t.alone {
		// Closing the only pane would leave an empty session behind.
		args = []string{"kill", "session", id(t.session)}
	}
	if _, err := a.call(ctx, t.pane, args...); err != nil {
		return err
	}
	a.forget(t.pane)
	return nil
}

// mine lists this runner's terminals of an issue, or of one of its runs.
func (a *Adapter) mine(ctx context.Context, issue, run string) ([]term, error) {
	list, err := a.terminals(ctx)
	return slices.DeleteFunc(list, func(t term) bool {
		return t.runner != a.Runner || t.issue != issue || run != "" && !t.of(run)
	}), err
}

// Screen is the end of the terminal's output for the live view. The pane
// itself is only as tall as the window that shows it.
func (a *Adapter) Screen(ctx context.Context, terminal string) (string, error) {
	pane, ok := a.address(terminal)
	if !ok {
		return "", fmt.Errorf("terminal %s: %w", terminal, errGone)
	}
	out, err := a.call(ctx, pane, "capture", id(pane), "--scrollback", "--surfaces")
	if err != nil {
		return "", err
	}
	return adapter.TailScreen(string(out)), nil
}

const (
	dialogLines = 20
	dialogBytes = 2000
)

// dialog is the visible screen for a person deciding what the agent waits
// for, or empty when it cannot be read. Blank lines and rules go, so more of
// the question fits on a phone, and the end is kept: the choices are there.
func (a *Adapter) dialog(ctx context.Context, pane int64) string {
	out, err := a.call(ctx, pane, "capture", id(pane), "--surfaces")
	if err != nil {
		return ""
	}
	var kept []string
	for _, line := range strings.Split(string(out), "\n") {
		if letters(line) != "" {
			kept = append(kept, strings.TrimRight(line, " \t\r"))
		}
	}
	size, from := 0, len(kept)
	for from > 0 && len(kept)-from < dialogLines && size+len(kept[from-1]) < dialogBytes {
		from--
		size += len(kept[from]) + 1
	}
	return strings.Join(kept[from:], "\n")
}

// frame reports a character that only draws boxes and rules.
func frame(r rune) bool { return r >= 0x2500 && r <= 0x259F }
