package tern

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"my-ticket/server/internal/adapter"
)

const wait = 10 * time.Second

func next(t *testing.T, events <-chan adapter.Event) adapter.Event {
	t.Helper()
	select {
	case event, ok := <-events:
		if !ok {
			t.Fatal("the watch ended")
		}
		return event
	case <-time.After(wait):
		t.Fatal("no event")
	}
	panic("unreachable")
}

func expect(t *testing.T, events <-chan adapter.Event, kind adapter.EventKind, detail string) {
	t.Helper()
	if got := next(t, events); got.Kind != kind || got.Detail != detail {
		t.Fatalf("got %q, want %q", got, adapter.Event{Kind: kind, Detail: detail})
	}
}

func quiet(t *testing.T, events <-chan adapter.Event, d time.Duration) {
	t.Helper()
	select {
	case event, ok := <-events:
		t.Fatalf("unexpected event %q (open: %v)", event, ok)
	case <-time.After(d):
	}
}

func ends(t *testing.T, events <-chan adapter.Event) {
	t.Helper()
	select {
	case event, ok := <-events:
		if ok {
			t.Fatalf("event after the last one: %q", event)
		}
	case <-time.After(wait):
		t.Fatal("the watch did not end")
	}
}

func watch(t *testing.T, a *Adapter, terminal string) <-chan adapter.Event {
	t.Helper()
	events, err := a.Watch(t.Context(), run1, terminal)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

const ask = "터미널에서 확인 필요\n\n"

func TestWatchFollowsWhatAnAgentReports(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	terminal, pane := start(t, a, testJob(t))
	events := watch(t, a, terminal)
	quiet(t, events, 300*time.Millisecond) // idle before it started
	f.set("screen.0", "⣟ Signing in...\n")
	f.status(pane, "waiting_input", "") // so says Antigravity while it signs in
	quiet(t, events, 300*time.Millisecond)
	f.set("screen.0", "Trust this folder?\n❯ 1. Yes\n")
	f.change(pane, func(p *fakePane) { p.Quiet = 1000 })
	expect(t, events, adapter.Blocked, ask+"Trust this folder?\n❯ 1. Yes")
	f.status(pane, "idle", "")
	quiet(t, events, 200*time.Millisecond)
	f.status(pane, "working", "")
	expect(t, events, adapter.Working, "")
	f.title(pane, "MY-7 thinking")
	f.status(pane, "idle", "done")
	expect(t, events, adapter.Idle, "")
	f.status(pane, "working", "")
	expect(t, events, adapter.Working, "")
	f.set("screen.0", "API Error: 401\n")
	f.status(pane, "idle", "error")
	expect(t, events, adapter.Failed, "ADE 오류\n\nAPI Error: 401")
	f.exit(pane, 1)
	expect(t, events, adapter.Exited, "")
	ends(t, events)
}

func TestWatchReadsCodexFromItsTitleAndScreen(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	a.StartWait = time.Hour
	terminal, pane := start(t, a, testJob(t))
	f.set("screen.0", "Hooks need review\n› 1. Review hooks\n  Press enter to confirm or esc to go back\n\n")
	events := watch(t, a, terminal)
	expect(t, events, adapter.Blocked, ask+"Hooks need review\n› 1. Review hooks\n  Press enter to confirm or esc to go back")
	f.set("screen.0", "• Working\n")
	for _, title := range []string{"⠙ my-7", "⠹ my-7", "⠸ Say hi | my-7"} {
		f.title(pane, title)
	}
	expect(t, events, adapter.Working, "")
	f.set("screen.0", "Would you like to run this?\n› 1. Yes\n")
	f.title(pane, "[ ! ] Action Required | my-7")
	expect(t, events, adapter.Blocked, ask+"Would you like to run this?\n› 1. Yes")
	f.title(pane, "[ . ] Action Required | my-7")
	f.title(pane, "⠹ my-7")
	expect(t, events, adapter.Working, "")
	f.set("screen.0", "• hi\n› Ask Codex to do anything\n")
	f.title(pane, "Say hi | my-7")
	expect(t, events, adapter.Idle, "")
	// A question that no title tells of can follow the end of a turn.
	f.set("screen.0", "Switch models?\n› 1. Yes\n  Press enter to confirm or esc to cancel\n")
	expect(t, events, adapter.Blocked, ask+"Switch models?\n› 1. Yes\n  Press enter to confirm or esc to cancel")
	quiet(t, events, 200*time.Millisecond)
}

func TestWatchTakesAStillScreenForAQuestion(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	a.StartWait = 400 * time.Millisecond
	f.set("screen.0", "Select login method:\n")
	terminal, pane := start(t, a, testJob(t))
	events := watch(t, a, terminal)
	quiet(t, events, 700*time.Millisecond) // still drawing
	f.change(pane, func(p *fakePane) { p.Quiet = 5000 })
	expect(t, events, adapter.Blocked, ask+"Select login method:")
	if _, err := a.SendInput(t.Context(), run1, terminal, adapter.TerminalInput{Key: "enter"}); err != nil {
		t.Fatalf("a person cannot answer it: %v", err)
	}
	if err := a.Deliver(t.Context(), terminal, "news"); err == nil {
		t.Fatal("typed into a question")
	}
	f.status(pane, "working", "")
	expect(t, events, adapter.Working, "")
}

func TestWatchSeesAQuestionFollowAnother(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	a.Look = 300 * time.Millisecond // two looks do not fit into one answer
	f.set("screen.0", "Allow A? 12:00\n")
	p := f.add("MY-7", fakePane{State: "waiting_input"}, command("MY-7", run1, "runner-1"))
	events := watch(t, a, "103")
	expect(t, events, adapter.Blocked, ask+"Allow A? 12:00")
	f.set("screen.0", "Allow A? 12:01\n") // only its clock moved
	quiet(t, events, time.Second)
	f.set("screen.0", "Allow B?\n")
	expect(t, events, adapter.Blocked, ask+"Allow B?")
	// The answer already carries the question after it.
	f.set("screen.1", "Allow C?\n")
	if got, err := a.SendInput(t.Context(), run1, "103", adapter.TerminalInput{Key: "enter"}); err != nil || got != ask+"Allow C?" {
		t.Fatalf("reply %q %v", got, err)
	}
	quiet(t, events, time.Second)
	f.status(p.Pane, "idle", "done")
	expect(t, events, adapter.Idle, "")
}

func TestWatchCatchesUpAfterARestart(t *testing.T) {
	t.Parallel()
	ended := 0
	mine := command("MY-7", run1, "runner-1")
	for _, tt := range []struct {
		name string
		pane fakePane
		kind adapter.EventKind
	}{
		{"at rest", fakePane{State: "idle", Outcome: "done"}, adapter.Idle},
		{"at rest without a report", fakePane{State: "idle", Title: "Say hi | my-7"}, adapter.Idle},
		{"at work", fakePane{State: "working"}, adapter.Working},
		{"ended", fakePane{Exited: &ended}, adapter.Exited},
		{"a shell after a reboot", fakePane{State: "idle", Args: []string{"-l"}}, adapter.Exited},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, a := newFake(t)
			f.add("MY-7", tt.pane, mine)
			events := watch(t, a, "103")
			expect(t, events, tt.kind, "")
			if tt.kind == adapter.Exited {
				ends(t, events)
			}
		})
	}
	for _, terminal := range []string{"999", "t98"} {
		t.Run("no such terminal "+terminal, func(t *testing.T) {
			t.Parallel()
			_, a := newFake(t)
			events := watch(t, a, terminal)
			expect(t, events, adapter.Exited, "")
			ends(t, events)
		})
	}
}

func TestWatchSaysWhyAnAgentDidNotStart(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.set("screen.0", "/bin/sh: claude: not found\n")
	terminal, pane := start(t, a, testJob(t))
	f.exit(pane, 127)
	events := watch(t, a, terminal)
	expect(t, events, adapter.Failed, "에이전트가 시작하지 못함 (종료 코드 127)\n\n/bin/sh: claude: not found")
	ends(t, events)
}

func TestWatchOutlivesTheDaemon(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.add("MY-7", fakePane{State: "working"}, command("MY-7", run1, "runner-1"))
	events := watch(t, a, "103")
	expect(t, events, adapter.Working, "")
	// An upgrade hands the programs to the next daemon.
	f.set("down", "")
	quiet(t, events, 200*time.Millisecond)
	f.status(103, "idle", "done")
	expect(t, events, adapter.Idle, "")
	// A crash leaves a shell where the agent was.
	f.change(103, func(p *fakePane) { p.Args, p.State, p.Outcome = []string{"-l"}, "idle", "" })
	f.set("down", "")
	expect(t, events, adapter.Exited, "")
	ends(t, events)
	if calls := f.calls(); slices.ContainsFunc(calls, func(c string) bool { return !strings.HasPrefix(c, "daemon ") && !strings.Contains(c, "daemon --login") }) {
		t.Fatalf("calls %q", calls)
	}
}

func TestWatchStopsWithItsContext(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.add("MY-7", fakePane{State: "working"}, command("MY-7", run1, "runner-1"))
	ctx, cancel := context.WithCancel(t.Context())
	events, err := a.Watch(ctx, run1, "103")
	if err != nil {
		t.Fatal(err)
	}
	expect(t, events, adapter.Working, "")
	cancel()
	ends(t, events)
}
