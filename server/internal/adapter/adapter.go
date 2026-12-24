// Package adapter defines how a runner drives an execution tool (SPEC §8.5).
// Each tool gets its own subpackage with the same shape.
package adapter

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"
)

const TerminalTextLimit = 200

// TerminalInput allows one named key or a short line of printable text.
type TerminalInput struct {
	Key  string `json:"key" enum:"up,down,enter,esc,text"`
	Text string `json:"text,omitempty" maxLength:"200"`
}

func (in TerminalInput) Valid() bool {
	switch in.Key {
	case "up", "down", "enter", "esc":
		return in.Text == ""
	case "text":
		return strings.TrimSpace(in.Text) != "" && utf8.ValidString(in.Text) &&
			utf8.RuneCountInString(in.Text) <= TerminalTextLimit && strings.IndexFunc(in.Text, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
	}
	return false
}

// Job is one agent session to start in a prepared worktree.
type Job struct {
	Run   string
	Issue string
	// Title is the issue's title, for a tool that shows its terminals by name.
	Title string
	// TrustFolder is passed to ade.Command.
	TrustFolder string
	ADE         string
	Model       string
	Effort      string
	// Mode is the bot's run mode; empty is the ADE's default.
	Mode     string
	Attempt  int64
	Worktree string
	// Message is the first prompt, the same for every ADE. It starts with
	// the issue key so an ADE never parses it as a flag.
	Message string
}

// EventKind is a terminal state the tool reports while watching.
type EventKind string

const (
	Working EventKind = "working"
	Idle    EventKind = "idle"
	Blocked EventKind = "blocked"
	Failed  EventKind = "failed"
	// Exited is final: the terminal is gone.
	Exited EventKind = "exited"
)

type Event struct {
	Kind   EventKind
	Detail string
}

// Adapter is one execution tool. Terminal addresses are opaque to the runner.
type Adapter interface {
	// Start opens a terminal running the job's ADE and returns its address.
	Start(ctx context.Context, job Job) (string, error)
	// Deliver types text into a live terminal.
	Deliver(ctx context.Context, terminal, text string) error
	// SendInput only types into a blocked terminal owned by run. After delivery
	// it returns the refreshed dialog if readable, or an empty string.
	SendInput(ctx context.Context, run, terminal string, input TerminalInput) (string, error)
	// Cancel stops the agent and closes its terminal.
	Cancel(ctx context.Context, terminal string) error
	// Evict closes the live terminals this runner started for run, which a
	// runner that died before saving the address left behind. Nothing live is
	// not an error.
	Evict(ctx context.Context, issue, run string) error
	// Adopt hands a live terminal to another run of the same issue (a
	// rework), so Watch(run) follows it. It fails if the terminal is gone.
	Adopt(ctx context.Context, terminal, run string) error
	// Remove deletes the ended terminals of an issue, or with run set only
	// those of that run, which fails while one of them is still live. Ended
	// terminals stay readable until nobody needs them (SPEC §8.6).
	Remove(ctx context.Context, issue, run string) error
	// Watch reports state changes of run's terminal until ctx ends or the
	// terminal exits. A terminal that is already gone yields Exited at once;
	// Exited is never sent while the tool cannot confirm the terminal is gone.
	Watch(ctx context.Context, run, terminal string) (<-chan Event, error)
}

// Screener is an optional Adapter capability: the end of a terminal's screen
// as plain text, for the live view (SPEC §8.4). The runner skips it when absent.
type Screener interface {
	Screen(ctx context.Context, terminal string) (string, error)
}

// Dialog is a question only a person at the terminal can answer, with the
// screen that shows it. Web and app take the first line off (SPEC §10.6).
func Dialog(question, screen string) string {
	if question == "" {
		question = "터미널에서 확인 필요"
	}
	return Join(question, screen)
}

// Join puts body under head, when there is one.
func Join(head, body string) string {
	if body == "" {
		return head
	}
	return head + "\n\n" + body
}

// Clip cuts s to n bytes on a rune boundary, so stored reasons stay valid UTF-8.
func Clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// Screen limits for a snapshot sent to the server.
const (
	ScreenLines = 60
	ScreenBytes = 8 << 10
)

// TailScreen keeps the last ScreenLines lines of a screen, without trailing
// spaces or blank lines at the end, and at most ScreenBytes bytes cut at a line start.
func TailScreen(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	lines = lines[max(0, len(lines)-ScreenLines):]
	size, from := 0, len(lines)
	for from > 0 && size+len(lines[from-1])+1 <= ScreenBytes {
		from--
		size += len(lines[from]) + 1
	}
	if from == len(lines) && from > 0 {
		// One line alone exceeds the cap: keep its end, on a rune boundary.
		last := lines[from-1][len(lines[from-1])-ScreenBytes:]
		for !utf8.RuneStart(last[0]) {
			last = last[1:]
		}
		return last
	}
	return strings.Join(lines[from:], "\n")
}
