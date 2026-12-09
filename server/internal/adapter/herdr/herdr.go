// Package herdr drives Herdr Core through its `hc` CLI (SPEC §8.5). Each run
// is one hc terminal labeled app=my-ticket, issue=<key>, run=<id> and
// runner=<runner id>; runners on one machine share the core.
package herdr

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/ade"
)

// callTimeout bounds one hc command; the runner calls them from its socket loop.
const callTimeout = 30 * time.Second

// Adapter is the Herdr execution tool.
type Adapter struct {
	// HC is the hc executable; empty means "hc" on PATH.
	HC string
	// Commands replaces an ADE's executable (runner.toml command.<ade>).
	Commands map[string][]string
	// Tools is put first on the terminal's PATH so the agent finds `mt`.
	// hc terminals take the core's environment, not the runner's.
	Tools string
	// Env is the runner's [env], set on the agent's command line for the
	// same reason.
	Env ade.Env
	// Runner is the runner's ID, labeled on its terminals so it removes only
	// its own. Empty labels nothing and removes any app terminal.
	Runner string
	// Workspace is the runner workspace, "" for the default one. It names the
	// terminals apart, and the default runner also owns the terminals
	// started before runners were labeled.
	Workspace string
	Log       *slog.Logger
	// Retry is the first wait before following events again after hc
	// stopped answering; it doubles up to MaxRetry.
	Retry    time.Duration
	MaxRetry time.Duration

	mu sync.Mutex
	// pending holds first messages hc reported as not delivered.
	pending map[string]*firstMessage
}

// firstMessage is a first message still to resend, with the resends tried.
type firstMessage struct {
	text  string
	tries int
}

// firstMessageTries caps resends of a first message: an agent that never
// got its task would sit idle with nothing to report.
const firstMessageTries = 3

var _ adapter.Adapter = (*Adapter)(nil)

func New(commands map[string][]string, log *slog.Logger) *Adapter {
	return &Adapter{Commands: commands, Log: log}
}

// Name is the hc terminal name of an issue's run. hc names are unique among
// live terminals and at most 32 characters; issue keys are at most 11, and
// the same key can come from two servers, so a workspace runner adds its name.
func Name(workspace, issue string) string {
	if workspace == "" {
		return "mt-" + strings.ToLower(issue)
	}
	return "mt-" + workspace[:min(len(workspace), 16)] + "-" + strings.ToLower(issue)
}

// Error is a failure hc reported on stderr as {error: {kind, message}}.
type Error struct {
	Command string
	Kind    string
	Message string
}

func (e *Error) Error() string { return "hc " + e.Command + ": " + e.Message }

func (a *Adapter) bin() string {
	if a.HC != "" {
		return a.HC
	}
	return "hc"
}

func (a *Adapter) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

func (a *Adapter) call(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.bin(), args...)
	cmd.Env = senderless(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, describe(args[0], err, stderr.Bytes())
	}
	return out, nil
}

// senderless drops the variable that names the calling terminal. hc tags a
// sent text with it (<hc from=…>), and an agent treats a tagged text as a
// report from another agent rather than as its instructions. The rest of
// HC_* stays: it is how hc finds the core (SPEC §8.5).
func senderless(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		return strings.HasPrefix(kv, "HC_TERMINAL_ID=")
	})
}

func describe(command string, err error, stderr []byte) error {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("hc 없음: %w", err)
	}
	lines := bytes.Split(bytes.TrimSpace(stderr), []byte("\n"))
	var body struct {
		Error struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(lines[len(lines)-1], &body) == nil && body.Error.Message != "" {
		return &Error{Command: command, Kind: body.Error.Kind, Message: body.Error.Message}
	}
	if msg := strings.TrimSpace(string(stderr)); msg != "" {
		return fmt.Errorf("hc %s: %s: %w", command, clip(msg, 300), err)
	}
	return fmt.Errorf("hc %s: %w", command, err)
}

func gone(err error) bool {
	var hcErr *Error
	return errors.As(err, &hcErr) && (hcErr.Kind == "not_found" || hcErr.Kind == "finished")
}

// Start opens the run's terminal with its ADE and first message.
func (a *Adapter) Start(ctx context.Context, job adapter.Job) (string, error) {
	message := job.Message
	argv, err := ade.Command(job.ADE, a.Commands[job.ADE], job.Model, job.Effort, job.Mode, message)
	if err != nil {
		return "", err
	}
	argv = withTools(a.Tools, a.Env, argv)
	args := []string{
		"run", "--json", "--bg", "--no-parent", "--name", Name(a.Workspace, job.Issue), "--cwd", job.Worktree,
		"--label", "app=my-ticket", "--label", "issue=" + job.Issue, "--label", "run=" + job.Run,
	}
	if a.Runner != "" {
		args = append(args, "--label", "runner="+a.Runner)
	}
	args = append(args, "--")
	out, err := a.call(ctx, append(args, argv...)...)
	if err != nil {
		return "", err
	}
	var started struct {
		Address      string `json:"address"`
		FirstMessage *struct {
			Sent   bool   `json:"sent"`
			Reason string `json:"reason"`
		} `json:"first_message"`
	}
	if err := json.Unmarshal(out, &started); err != nil || started.Address == "" {
		return "", fmt.Errorf("hc run: unexpected output %q", clip(string(out), 200))
	}
	if started.FirstMessage != nil && !started.FirstMessage.Sent {
		// It may still have arrived, so it is resent only once the agent is
		// ready and its screen does not show it.
		a.log().Warn("first message not sent", "terminal", started.Address, "reason", started.FirstMessage.Reason)
		a.mu.Lock()
		if a.pending == nil {
			a.pending = map[string]*firstMessage{}
		}
		a.pending[started.Address] = &firstMessage{text: message}
		a.mu.Unlock()
	}
	return started.Address, nil
}

// withTools puts dir first on the PATH the ADE sees and applies env. A shell
// prepends dir at launch so the rest of the core's PATH stays; a
// command.<ade> that sets PATH through env gets dir added there too, since
// env replaces it. The values stay separate arguments, never shell text.
func withTools(dir string, env ade.Env, argv []string) []string {
	argv = slices.Clone(argv)
	if dir != "" && len(argv) > 0 && filepath.Base(argv[0]) == "env" {
		for i := 1; i < len(argv) && strings.Contains(argv[i], "="); i++ {
			if value, ok := strings.CutPrefix(argv[i], "PATH="); ok {
				argv[i] = "PATH=" + dir + string(filepath.ListSeparator) + value
			}
		}
	}
	argv = env.Wrap(argv)
	if dir == "" {
		return argv
	}
	return append([]string{"/bin/sh", "-c", `PATH="$0${PATH:+:$PATH}"; export PATH; exec "$@"`, dir}, argv...)
}

// Adopt relabels the terminal so `hc events --label run=<run>` follows it.
func (a *Adapter) Adopt(ctx context.Context, terminal, run string) error {
	var info terminalInfo
	out, err := a.call(ctx, "get", "--json", "--", terminal)
	if err != nil {
		return err
	}
	if json.Unmarshal(out, &info) != nil || info.State != "live" {
		return fmt.Errorf("hc get: terminal %s is not live", terminal)
	}
	labels := []string{"run=" + run}
	if a.Runner != "" {
		// A terminal from before runner labels becomes this runner's.
		labels = append(labels, "runner="+a.Runner)
	}
	_, err = a.call(ctx, append([]string{"label", "--json", "--", terminal}, labels...)...)
	return err
}

// Evict closes the live terminals this runner started for the run, so a
// start after a crash between hc run and saving the address does not meet its
// own name (hc names are unique among live terminals). A run's new token
// replaces the old one, so the old agent is not adopted.
func (a *Adapter) Evict(ctx context.Context, issue, run string) error {
	args := []string{"ls", "--json", "--label", "app=my-ticket", "--label", "issue=" + issue, "--label", "run=" + run}
	live, err := a.list(ctx, args...)
	if err != nil {
		return err
	}
	if a.Runner != "" && len(live) > 0 {
		if live, err = a.own(ctx, args, live); err != nil {
			return err
		}
	}
	var failed []error
	for _, t := range live {
		if t.Address == "" || t.State != "live" {
			continue
		}
		if err := a.Cancel(ctx, t.Address); err != nil {
			failed = append(failed, err)
		}
	}
	if len(failed) == 0 && len(live) > 0 {
		failed = append(failed, a.Remove(ctx, issue, run))
	}
	return errors.Join(failed...)
}

// Deliver pastes text into the terminal and submits it. hc refuses while
// the terminal is blocked; that decision belongs to a person.
func (a *Adapter) Deliver(ctx context.Context, terminal, text string) error {
	_, err := a.call(ctx, "send", "--json", "--", terminal, text)
	return err
}

// SendInput is the human-only counterpart to Deliver. hc has no blocked-only
// send option, so check the live terminal and its run label just before typing.
func (a *Adapter) SendInput(ctx context.Context, run, terminal string, input adapter.TerminalInput) (string, error) {
	if !input.Valid() {
		return "", errors.New("invalid terminal input")
	}
	var info terminalInfo
	out, err := a.call(ctx, "get", "--json", "--", terminal)
	if err != nil {
		return "", err
	}
	if json.Unmarshal(out, &info) != nil || info.Address != terminal || info.Labels["run"] != run ||
		info.State != "live" || info.Status == nil || info.Status.State != "blocked" {
		return "", errors.New("terminal is not blocked for this run")
	}
	before := a.screen(ctx, terminal)
	if input.Key == "text" {
		_, err = a.call(ctx, "send", "--json", "--force", "--", terminal, input.Text)
	} else {
		_, err = a.call(ctx, "keys", "--json", "--", terminal, input.Key)
	}
	if err != nil {
		return "", err
	}
	// The PTY can acknowledge a key before the program redraws the dialog.
	for i := range 6 {
		if screen := a.screen(ctx, terminal); screen != "" && (screen != before || i == 5) {
			return joinedDialog(info.Status.Msg, screen), nil
		}
		if i < 5 {
			select {
			case <-ctx.Done():
				return "", nil
			case <-time.After(40 * time.Millisecond):
			}
		}
	}
	return "", nil
}

func joinedDialog(message, screen string) string {
	return join(orDefault(message, "터미널에서 확인 필요"), screen)
}

// Cancel stops the agent's turn, then ends the terminal. The finished
// terminal stays so its screen can still be read.
func (a *Adapter) Cancel(ctx context.Context, terminal string) error {
	a.takePending(terminal)
	// A blocked terminal shows a dialog only a person may answer, and it has
	// no turn to stop, so no key is pressed into it.
	var info terminalInfo
	out, err := a.call(ctx, "get", "--json", "--", terminal)
	if gone(err) {
		return nil
	}
	if err != nil || json.Unmarshal(out, &info) != nil || info.Status == nil || info.Status.State != "blocked" {
		if _, err := a.call(ctx, "interrupt", "--json", "--timeout", "3", "--", terminal); err != nil && !gone(err) {
			a.log().Warn("interrupt terminal", "terminal", terminal, "error", err)
		}
	}
	if _, err := a.call(ctx, "kill", "--json", "--", terminal); err != nil && !gone(err) {
		return err
	}
	return nil
}

// Remove deletes the finished terminals of an issue, or of one of its runs.
// Only terminals this app started carry these labels, and only this
// runner's are touched: another runner on the machine may run the same issue
// key for another server. Live ones are left alone; for a run that is an
// error, since its terminal should have ended.
func (a *Adapter) Remove(ctx context.Context, issue, run string) error {
	args := []string{"ls", "--all", "--json", "--label", "app=my-ticket", "--label", "issue=" + issue}
	if run != "" {
		args = append(args, "--label", "run="+run)
	}
	all, err := a.list(ctx, args...)
	if err != nil {
		return err
	}
	terminals := all
	if a.Runner != "" {
		if terminals, err = a.own(ctx, args, all); err != nil {
			return err
		}
	}
	var failed []error
	for _, t := range terminals {
		if t.State == "live" && run != "" {
			failed = append(failed, fmt.Errorf("terminal %s is still live", t.Address))
			continue
		}
		if t.State == "live" || t.Address == "" {
			continue
		}
		if _, err := a.call(ctx, "rm", "--json", "--", t.Address); err != nil && !gone(err) {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (a *Adapter) list(ctx context.Context, args ...string) ([]terminalInfo, error) {
	out, err := a.call(ctx, args...)
	if err != nil {
		return nil, err
	}
	// hc ls reports status as a plain word where hc get reports an object.
	var list struct {
		Terminals []struct {
			Address string            `json:"address"`
			State   string            `json:"state"`
			Labels  map[string]string `json:"labels"`
		} `json:"terminals"`
	}
	if err := json.Unmarshal(out, &list); err != nil {
		return nil, fmt.Errorf("hc ls: unexpected output %q", clip(string(out), 200))
	}
	terminals := make([]terminalInfo, len(list.Terminals))
	for i, t := range list.Terminals {
		terminals[i] = terminalInfo{Address: t.Address, State: t.State, Labels: t.Labels}
	}
	return terminals, nil
}

// own keeps this runner's terminals of all, which `hc ls args` listed. hc
// ls prints no labels, so the runner label is asked of hc ls once more; the
// default runner also checks the rest one by one for terminals with no
// runner label, which it started before runners were labeled.
func (a *Adapter) own(ctx context.Context, args []string, all []terminalInfo) ([]terminalInfo, error) {
	mine, err := a.list(ctx, append(slices.Clone(args), "--label", "runner="+a.Runner)...)
	if err != nil {
		return nil, err
	}
	if a.Workspace != "" {
		return mine, nil
	}
	for _, t := range all {
		if t.Address == "" || slices.ContainsFunc(mine, func(m terminalInfo) bool { return m.Address == t.Address }) {
			continue
		}
		var info terminalInfo
		out, err := a.call(ctx, "get", "--json", "--", t.Address)
		if err != nil {
			// Not known to be this runner's, so it stays; one unreachable
			// machine must not hold up removing the rest.
			if !gone(err) {
				a.log().Warn("check terminal owner", "terminal", t.Address, "error", err)
			}
			continue
		}
		if json.Unmarshal(out, &info) == nil && info.Labels != nil && info.Labels["runner"] == "" {
			mine = append(mine, t)
		}
	}
	return mine, nil
}

func (a *Adapter) takePending(terminal string) (*firstMessage, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	message, ok := a.pending[terminal]
	delete(a.pending, terminal)
	return message, ok
}

// Watch follows `hc events --label run=<id>`. If hc stops answering it
// follows again later; only hc itself can say the terminal is gone.
func (a *Adapter) Watch(ctx context.Context, run, terminal string) (<-chan adapter.Event, error) {
	retry, maxRetry := a.Retry, a.MaxRetry
	if retry <= 0 {
		retry = time.Second
	}
	if maxRetry <= 0 {
		maxRetry = 30 * time.Second
	}
	out := make(chan adapter.Event, 8)
	w := &watcher{a: a, run: run, terminal: terminal, out: out}
	go func() {
		defer close(out)
		delay := retry
		for {
			ended, followed, err := w.follow(ctx)
			if ended || ctx.Err() != nil {
				return
			}
			if followed {
				delay = retry
			}
			a.log().Warn("follow hc events", "terminal", terminal, "error", err, "retry", delay)
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(delay*2, maxRetry)
		}
	}()
	return out, nil
}

type status struct {
	State string `json:"state"`
	Kind  string `json:"kind"`
	Msg   string `json:"msg"`
}

type terminalInfo struct {
	Address string            `json:"address"`
	State   string            `json:"state"`
	Status  *status           `json:"status"`
	Labels  map[string]string `json:"labels"`
}

type watcher struct {
	a        *Adapter
	run      string
	terminal string
	out      chan<- adapter.Event
	last     string
}

// follow reads one `hc events` stream. ended means the terminal is gone and
// Exited was sent; followed means hc answered with a snapshot.
func (w *watcher) follow(ctx context.Context) (ended, followed bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, w.a.bin(), "events", "--json", "--label", "run="+w.run)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, false, fmt.Errorf("hc events: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return false, false, describe("events", err, nil)
	}
	waited := false
	wait := func() error {
		if waited {
			return nil
		}
		waited = true
		if err := cmd.Wait(); err != nil {
			return describe("events", err, stderr.Bytes())
		}
		return errors.New("hc events ended")
	}
	defer func() {
		cancel()
		_ = wait()
	}()
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 64*1024), 16<<20)
	if !lines.Scan() {
		return false, false, wait()
	}
	var snapshot struct {
		Terminals *[]terminalInfo `json:"terminals"`
	}
	if err := json.Unmarshal(lines.Bytes(), &snapshot); err != nil || snapshot.Terminals == nil {
		return false, false, fmt.Errorf("hc events: unexpected snapshot %q", clip(lines.Text(), 200))
	}
	var current *terminalInfo
	for i, info := range *snapshot.Terminals {
		if info.Address == w.terminal {
			current = &(*snapshot.Terminals)[i]
		}
	}
	if current == nil || current.State == "finished" {
		w.emit(ctx, adapter.Event{Kind: adapter.Exited})
		return true, true, nil
	}
	w.status(ctx, current.Status)
	for lines.Scan() {
		var event struct {
			Params struct {
				Terminal string          `json:"terminal"`
				Type     string          `json:"type"`
				Data     json.RawMessage `json:"data"`
			} `json:"params"`
		}
		if json.Unmarshal(lines.Bytes(), &event) != nil || event.Params.Terminal != w.terminal {
			continue
		}
		switch event.Params.Type {
		case "status":
			var data struct {
				Status *status `json:"status"`
			}
			if json.Unmarshal(event.Params.Data, &data) == nil {
				w.status(ctx, data.Status)
			}
		case "finished", "removed":
			w.emit(ctx, adapter.Event{Kind: adapter.Exited})
			return true, true, nil
		}
	}
	if err := lines.Err(); err != nil {
		return false, true, fmt.Errorf("hc events: %w", err)
	}
	return false, true, wait()
}

// status turns an OSC 7501 report into an event. Plain programs report none.
func (w *watcher) status(ctx context.Context, s *status) {
	if s == nil {
		return
	}
	var kind adapter.EventKind
	switch s.State {
	case "working":
		kind = adapter.Working
	case "idle", "done":
		kind = adapter.Idle
	case "blocked":
		kind = adapter.Blocked
	case "error":
		kind = adapter.Failed
	default:
		return
	}
	key := string(kind) + "\x00" + s.Msg
	if key == w.last {
		return
	}
	w.last = key
	event := adapter.Event{Kind: kind, Detail: s.Msg}
	switch kind {
	case adapter.Idle:
		if !w.a.resend(ctx, w.terminal) {
			w.emit(ctx, adapter.Event{Kind: adapter.Failed, Detail: "첫 메시지를 전달하지 못함"})
			return
		}
	case adapter.Blocked:
		event.Detail = joinedDialog(s.Msg, w.a.screen(ctx, w.terminal))
	case adapter.Failed:
		reason := "ADE 오류"
		if s.Msg != "" {
			reason += ": " + s.Msg
		}
		event.Detail = join(reason, w.a.screen(ctx, w.terminal))
	}
	w.emit(ctx, event)
}

func (w *watcher) emit(ctx context.Context, event adapter.Event) {
	select {
	case w.out <- event:
	case <-ctx.Done():
	}
}

// resend delivers a first message hc could not send, once the agent is idle
// and its screen does not already show it. A try that fails waits for the
// next idle; it returns false once the tries are used up.
func (a *Adapter) resend(ctx context.Context, terminal string) bool {
	message, ok := a.takePending(terminal)
	if !ok {
		return true
	}
	screen, err := a.call(ctx, "read", "--lines", "200", "--", terminal)
	if err != nil {
		a.log().Warn("read before resending first message", "terminal", terminal, "error", err)
		return a.retryFirst(terminal, message)
	}
	first, _, _ := strings.Cut(message.text, "\n")
	if strings.Contains(string(screen), first) {
		return true
	}
	if _, err := a.call(ctx, "send", "--json", "--if", "idle", "--", terminal, message.text); err != nil {
		a.log().Warn("resend first message", "terminal", terminal, "error", err)
		return a.retryFirst(terminal, message)
	}
	return true
}

// retryFirst keeps a first message for the next idle while tries are left.
func (a *Adapter) retryFirst(terminal string, message *firstMessage) bool {
	message.tries++
	if message.tries >= firstMessageTries {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil {
		a.pending = map[string]*firstMessage{}
	}
	a.pending[terminal] = message
	return true
}

// screen is the end of the visible screen, for a person deciding what the
// agent is waiting on.
func (a *Adapter) screen(ctx context.Context, terminal string) string {
	out, err := a.call(ctx, "read", "--", terminal)
	if err != nil {
		return ""
	}
	var kept []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimRight(line, " \t\r"); strings.TrimSpace(line) != "" {
			kept = append(kept, line)
		}
	}
	return clip(strings.Join(kept[max(0, len(kept)-12):], "\n"), 1500)
}

// Screen is the end of the terminal's screen for the live view.
func (a *Adapter) Screen(ctx context.Context, terminal string) (string, error) {
	out, err := a.call(ctx, "read", "--lines", strconv.Itoa(adapter.ScreenLines), "--", terminal)
	if err != nil {
		return "", err
	}
	return adapter.TailScreen(string(out)), nil
}

func join(head, body string) string {
	if body == "" {
		return head
	}
	return head + "\n\n" + body
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Cut on a rune boundary so stored reasons stay valid UTF-8.
	for n > 0 && (s[n]&0xC0) == 0x80 {
		n--
	}
	return s[:n] + "…"
}
