package tern

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	"my-ticket/server/internal/adapter"
)

// event is one line of `tern events`.
type event struct {
	Event   string `json:"event"`
	Pane    int64  `json:"pane"`
	State   string `json:"state"`
	Outcome string `json:"outcome"`
	Title   string `json:"title"`
	Status  *int   `json:"status"`
}

// stream follows the events of one pane until ctx ends or Tern stops. The
// channel closes then, and wait says why. Tern starts with a status_changed
// line for every running pane.
func (a *Adapter) stream(ctx context.Context, pane int64, kinds string) (events <-chan event, wait func() error, err error) {
	cmd := exec.CommandContext(ctx, a.bin(), "events", "--filter", kinds)
	cmd.Env = a.environ(os.Environ(), pane)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("tern events: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, describe("events", err, nil)
	}
	out, done := make(chan event), make(chan struct{})
	go func() {
		defer close(done)
		defer close(out)
		lines := bufio.NewScanner(stdout)
		lines.Buffer(make([]byte, 64*1024), 16<<20)
		for lines.Scan() {
			var e event
			if json.Unmarshal(lines.Bytes(), &e) != nil || e.Pane != pane {
				continue
			}
			select {
			case out <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, func() error {
		<-done
		if err := cmd.Wait(); err != nil {
			return describe("events", err, stderr.Bytes())
		}
		return errors.New("tern events ended")
	}, nil
}

// asks says whether a terminal waits for a person right now.
func (a *Adapter) asks(ctx context.Context, t *term) (bool, error) {
	streamed, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	events, wait, err := a.stream(streamed, t.pane, "status_changed")
	if err != nil {
		return false, err
	}
	first, ok := <-events
	if !ok {
		return false, fmt.Errorf("read the state of terminal %d: %w", t.pane, wait())
	}
	cancel()
	_ = wait()
	if first.State != "idle" || first.Outcome != "" {
		return first.State == "waiting_input", nil
	}
	asks := titled(t.title) == adapter.Blocked || choice(a.dialog(ctx, t.pane))
	a.note(t.pane, func(n *notes) { asks = asks || n.asks })
	return asks, nil
}

// titled reads the state an agent shows only in its terminal title: Codex
// reports none to Tern, and puts a spinner or "[ ! ] Action Required" first.
func titled(title string) adapter.EventKind {
	switch {
	case strings.HasPrefix(title, "[ ! ] ") || strings.HasPrefix(title, "[ . ] "):
		return adapter.Blocked
	case strings.IndexFunc(title, func(r rune) bool { return unicode.In(r, unicode.Braille) }) == 0:
		return adapter.Working
	}
	return ""
}

// choice says whether a screen ends in the line Codex puts under a question,
// such as its trust or hook review, that not even its title tells of.
func choice(screen string) bool {
	last := screen[strings.LastIndexByte(screen, '\n')+1:]
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(last)), "press enter to ")
}

// Watch follows `tern events`. If Tern stops answering it follows again
// later; only a daemon that answers can say the terminal is gone.
func (a *Adapter) Watch(ctx context.Context, _, terminal string) (<-chan adapter.Event, error) {
	out := make(chan adapter.Event, 8)
	pane, ok := a.address(terminal)
	if !ok {
		// Another tool's terminal: the runner no longer uses that tool.
		out <- adapter.Event{Kind: adapter.Exited}
		close(out)
		return out, nil
	}
	w := &watcher{a: a, pane: pane, out: out, since: time.Now()}
	go func() {
		defer close(out)
		retry, maxRetry := orDefault(a.Retry, time.Second), orDefault(a.MaxRetry, 30*time.Second)
		delay := retry
		for {
			ended, followed, err := w.follow(ctx)
			if ended || ctx.Err() != nil {
				return
			}
			if followed {
				delay = retry
			}
			a.log().Warn("follow tern events", "terminal", terminal, "error", err, "retry", delay)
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

type watcher struct {
	a     *Adapter
	pane  int64
	out   chan<- adapter.Event
	since time.Time

	// state and outcome are the agent's own report, title its terminal title.
	state, outcome, title string
	// still is how long the screen has stood still at the last look.
	still time.Duration
	// worked is set once the agent was seen at work.
	worked bool
	// last is the kind last sent, at changed.
	last    adapter.EventKind
	changed time.Time
	// next is a changed question seen once; it is sent when it shows again.
	next string
}

// follow reads one `tern events` stream. ended means the terminal is gone
// and the last event was sent; followed means Tern answered.
func (w *watcher) follow(ctx context.Context) (ended, followed bool, err error) {
	// This starts a daemon that is not running; events alone would not.
	if _, err := w.a.look(ctx); err != nil {
		return false, false, err
	}
	ctx, cancel := context.WithCancel(ctx)
	events, wait, err := w.a.stream(ctx, w.pane, "status_changed,title_changed,pane_exited,pane_closed")
	if err != nil {
		cancel()
		return false, false, err
	}
	reason := func() error { cancel(); return wait() }
	// The first line proves the subscription, so the look after it misses no
	// end. A pane that is not running has none.
	select {
	case e, ok := <-events:
		if !ok {
			return false, false, reason()
		}
		w.take(e)
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
	}
	if ended, err := w.look(ctx, true); ended || err != nil {
		_ = reason()
		return ended, true, err
	}
	tick := time.NewTicker(orDefault(w.a.Look, 3*time.Second))
	defer tick.Stop()
	for {
		select {
		case e, ok := <-events:
			switch {
			case !ok:
				return false, true, reason()
			case e.Event == "pane_exited" || e.Event == "pane_closed":
				w.end(ctx, e.Status)
				_ = reason()
				return true, true, nil
			case w.take(e):
				w.judge(ctx)
			}
		case <-tick.C:
			if w.settled() {
				continue
			}
			if ended, err := w.look(ctx, false); ended || err != nil {
				_ = reason()
				return ended, true, err
			}
		}
	}
}

// take keeps what an event tells and says whether it changes the state. An
// agent at work draws a new title several times a second.
func (w *watcher) take(e event) bool {
	before := w.kind()
	switch e.Event {
	case "status_changed":
		w.state, w.outcome, w.still = e.State, e.Outcome, 0
	case "title_changed":
		w.title = e.Title
	}
	return w.kind() != before
}

// look reads the terminal itself: whether it is still there, and its screen.
// The title is read on the first look only. From then on events tell it, and
// the ones still waiting to be read are older than what Tern shows now.
func (w *watcher) look(ctx context.Context, first bool) (ended bool, err error) {
	list, err := w.a.terminals(ctx)
	if err != nil {
		return false, err
	}
	for _, t := range list {
		if t.pane != w.pane || t.restored {
			continue
		}
		if !t.live {
			w.end(ctx, t.exited)
			return true, nil
		}
		w.still = t.quiet
		if first {
			w.title = t.title
		}
		w.judge(ctx)
		return false, nil
	}
	w.end(ctx, nil)
	return true, nil
}

// settled says events alone tell what happens next: not while a question
// may change or the agent has not started, nor right after an agent that
// reports nothing came to rest, when a question may still appear.
func (w *watcher) settled() bool {
	kind := w.kind()
	return kind != "" && kind != adapter.Blocked && w.last != adapter.Blocked &&
		!(kind == adapter.Idle && w.silent() && time.Since(w.changed) < w.startWait())
}

func (w *watcher) startWait() time.Duration { return orDefault(w.a.StartWait, 20*time.Second) }

// silent says the agent reports no state of its own.
func (w *watcher) silent() bool {
	return w.outcome == "" && w.state != "working" && w.state != "waiting_input"
}

func (w *watcher) fresh() (since time.Time, fresh bool) {
	w.a.note(w.pane, func(n *notes) { since, fresh = n.started, !n.started.IsZero() })
	return since, fresh
}

// kind is the state the terminal shows, or empty before its agent started.
func (w *watcher) kind() adapter.EventKind {
	switch {
	case w.state == "working":
		return adapter.Working
	case w.state == "waiting_input":
		return adapter.Blocked
	case w.outcome == "error":
		return adapter.Failed
	case w.outcome == "done":
		return adapter.Idle
	}
	if kind := titled(w.title); kind != "" {
		return kind
	}
	// At rest without a report. Agents name their terminal once they have a
	// session, so one with a title that this process did not start has worked.
	if _, fresh := w.fresh(); w.worked || !fresh && w.title != "" {
		return adapter.Idle
	}
	return ""
}

// judge sends the terminal's state when it changed.
func (w *watcher) judge(ctx context.Context) {
	kind := w.kind()
	screen, asks := "", false
	if w.silent() && (kind == "" || kind == adapter.Idle) {
		screen = w.a.dialog(ctx, w.pane)
		asks = choice(screen) || kind == "" && w.stuck()
		if asks {
			kind = adapter.Blocked
		}
	}
	w.a.note(w.pane, func(n *notes) {
		n.asks = asks
		if kind == adapter.Working {
			n.started = time.Time{}
		}
	})
	if kind == adapter.Blocked {
		if !w.loading() {
			w.ask(ctx)
		}
		return
	}
	w.worked = w.worked || kind == adapter.Working
	if kind == "" || kind == w.last {
		return
	}
	w.last, w.changed = kind, time.Now()
	event := adapter.Event{Kind: kind}
	if kind == adapter.Failed {
		event.Detail = adapter.Join("ADE 오류", w.a.dialog(ctx, w.pane))
	}
	w.emit(ctx, event)
}

// stuck says an agent should have started by now and its screen stands
// still, as at a login it does not report.
func (w *watcher) stuck() bool {
	since, fresh := w.fresh()
	if !fresh {
		since = w.since
	}
	return time.Since(since) >= w.startWait() && w.still >= orDefault(w.a.Look, 3*time.Second)
}

// loading says an agent that was just started claims to wait for a person
// while its screen still moves, as Antigravity does while it signs in.
func (w *watcher) loading() bool {
	since, fresh := w.fresh()
	return fresh && w.last != adapter.Blocked && w.state == "waiting_input" &&
		w.still < stands && time.Since(since) < w.startWait()
}

// stands is how long a screen without a spinner goes without output.
const stands = 500 * time.Millisecond

// settle is how long a new question gets to be drawn before it is read.
const settle = 200 * time.Millisecond

// ask sends the question on the screen, and sends it again when another
// takes its place, which Tern does not tell. A screen that keeps changing is
// not a new question until it shows the same twice.
func (w *watcher) ask(ctx context.Context) {
	if w.last != adapter.Blocked {
		select {
		case <-ctx.Done():
			return
		case <-time.After(settle):
		}
	}
	screen := w.a.dialog(ctx, w.pane)
	if w.last == adapter.Blocked {
		var asked string
		w.a.note(w.pane, func(n *notes) { asked = n.asked })
		words := wording(screen)
		if words == "" || words == wording(asked) {
			w.next = ""
			return
		}
		if words != w.next {
			w.next = words
			return
		}
	}
	w.last, w.changed, w.next = adapter.Blocked, time.Now(), ""
	w.a.note(w.pane, func(n *notes) { n.asked = screen })
	w.emit(ctx, adapter.Event{Kind: adapter.Blocked, Detail: adapter.Dialog("", screen)})
}

// wording is only the letters of a screen: a clock or a quota in it changes
// without anything new being asked.
func wording(screen string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return r
		}
		return -1
	}, screen)
}

// end sends the end of the terminal. An agent that never got to work says
// why on the screen it leaves, and nothing else would tell.
func (w *watcher) end(ctx context.Context, status *int) {
	defer w.a.forget(w.pane)
	if _, fresh := w.fresh(); !fresh || status == nil {
		w.emit(ctx, adapter.Event{Kind: adapter.Exited})
		return
	}
	reason := "에이전트가 시작하지 못함 (종료 코드 " + strconv.Itoa(*status) + ")"
	w.emit(ctx, adapter.Event{Kind: adapter.Failed, Detail: adapter.Join(reason, w.a.dialog(ctx, w.pane))})
}

func (w *watcher) emit(ctx context.Context, event adapter.Event) {
	select {
	case w.out <- event:
	case <-ctx.Done():
	}
}
