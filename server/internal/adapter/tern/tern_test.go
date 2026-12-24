package tern

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"my-ticket/server/internal/adapter"
)

const (
	run1 = "0193a000-0000-7000-8000-0000000000a1"
	run2 = "0193a000-0000-7000-8000-0000000000b2"
)

func testJob(t *testing.T) adapter.Job {
	return adapter.Job{
		Run: run1, Issue: "MY-7", Title: "Say hi", Message: "MY-7 Say hi\n\nAnswer in one line.",
		ADE: "claude", Model: "opus", Effort: "high", Worktree: t.TempDir(),
	}
}

func start(t *testing.T, a *Adapter, job adapter.Job) (string, int64) {
	t.Helper()
	terminal, err := a.Start(t.Context(), job)
	if err != nil {
		t.Fatal(err)
	}
	pane, ok := a.address(terminal)
	if !ok {
		t.Fatalf("address %q", terminal)
	}
	return terminal, pane
}

// command is what a pane of this app was started with.
func command(issue, run, runner string) string {
	return `/bin/sh -c 'exec "$@"' ` + label{issue, run, runner}.String() + ` claude 'MY-7 my-ticket:MY-9:x:y'`
}

func TestStart(t *testing.T) {
	t.Parallel()
	const plain, tools = `exec "$@"`, `PATH="$1${PATH:+:$PATH}"; export PATH; shift; exec "$@"`
	mark := "my-ticket:MY-7:" + run1 + ":runner-1"
	for _, tt := range []struct {
		name   string
		change func(*Adapter, *adapter.Job)
		want   []string
	}{
		{"always through a shell", func(*Adapter, *adapter.Job) {},
			[]string{"/bin/sh", "-c", plain, mark, "claude", "--permission-mode", "auto", "--model", "opus", "--effort", "high", "MY-7 Say hi\n\nAnswer in one line."}},
		{"mt folder first on the PATH", func(a *Adapter, _ *adapter.Job) { a.Tools = "/opt/mt" },
			[]string{"/bin/sh", "-c", tools, mark, "/opt/mt", "claude", "--permission-mode", "auto", "--model", "opus", "--effort", "high", "MY-7 Say hi\n\nAnswer in one line."}},
		{"mt folder also in a PATH that env replaces, inside [env]", func(a *Adapter, j *adapter.Job) {
			a.Tools, a.Env = "/opt/mt", map[string]string{"GH_CONFIG_DIR": "/gh", "NO_COLOR": ""}
			j.ADE, j.Model, j.Effort = "pi", "", ""
		},
			[]string{"/bin/sh", "-c", tools, mark, "/opt/mt", "env", "-u", "NO_COLOR", "GH_CONFIG_DIR=/gh", "env", "PATH=/opt/mt:/opt/node/bin", "/opt/node/bin/pi", "MY-7 Say hi\n\nAnswer in one line."}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, a := newFake(t)
			job := testJob(t)
			tt.change(a, &job)
			start(t, a, job)
			want := strings.Join(append([]string{"new", "session", "MY-7 Say hi", "--window", "", "--cwd", job.Worktree, "--keep-open", "--json", "--"}, tt.want...), " ")
			if calls := f.calls(); len(calls) != 1 || calls[0] != want {
				t.Fatalf("calls %q\nwant %q", calls, want)
			}
		})
	}
}

func TestStartNamesTheSessionAfterTheIssue(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.add("MY-7 Say hi", fakePane{}, "vim")
	job := testJob(t)
	start(t, a, job)
	job.Title = "  아주 긴\n제목 " + strings.Repeat("가나다라 ", 20)
	start(t, a, job)
	job.Title = ""
	start(t, a, job)
	want := []string{"MY-7 Say hi", "MY-7 Say hi (2)", "MY-7 아주 긴 제목 가나다라 가나다라 가나다라 가나다라 가나다라 가나다라 가나…", "MY-7"}
	if got := f.names(); !slices.Equal(got, want) {
		t.Fatalf("names %q\nwant %q", got, want)
	}
}

func TestStartBringsTheDaemonUp(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.set("down", "")
	start(t, a, testJob(t))
	if calls := f.calls(); !strings.HasSuffix(calls[0], "daemon --login") || len(calls) != 2 {
		t.Fatalf("calls %q", calls)
	}
}

func TestStartFailures(t *testing.T) {
	t.Parallel()
	t.Run("a missing folder, which Tern would replace with the home folder", func(t *testing.T) {
		t.Parallel()
		f, a := newFake(t)
		job := testJob(t)
		job.Worktree += "/gone"
		if _, err := a.Start(t.Context(), job); err == nil || !strings.Contains(err.Error(), "작업 폴더 없음") {
			t.Fatalf("error %v", err)
		}
		if calls := f.calls(); len(calls) != 0 {
			t.Fatalf("calls %q", calls)
		}
	})
	t.Run("tern refuses", func(t *testing.T) {
		t.Parallel()
		f, a := newFake(t)
		f.set("new.err", "tern new: name is taken\n\ntern new session NAME\n")
		if _, err := a.Start(t.Context(), testJob(t)); err == nil || err.Error() != "tern new: name is taken: exit status 1" {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("tern is not installed", func(t *testing.T) {
		t.Parallel()
		_, a := newFake(t)
		a.Bin = "/nowhere/tern"
		if _, err := a.Start(t.Context(), testJob(t)); err == nil || !strings.HasPrefix(err.Error(), "tern 없음") {
			t.Fatalf("error %v", err)
		}
	})
}

func TestCallsLoseThePaneOfTheRunner(t *testing.T) {
	t.Parallel()
	env := (&Adapter{}).environ([]string{"TERN_PANE=5", "TERN_PANE_SOCKET=/s", "TERN_WINDOW_KEY=2", "TERN_IDENTITY={}", "TERN_DAEMON_SOCKET=/d", "HOME=/h"}, 0)
	if want := []string{"TERN_DAEMON_SOCKET=/d", "HOME=/h"}; !slices.Equal(env, want) {
		t.Fatalf("env %q", env)
	}
	if env := (&Adapter{}).environ([]string{"TERN_PANE=5"}, 7); !slices.Equal(env, []string{"TERN_PANE=7"}) {
		t.Fatalf("env %q", env)
	}
}

func TestDeliver(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, state, outcome, title, screen string
		refused                             bool
	}{
		{name: "at rest", state: "idle", outcome: "done"},
		{name: "at work", state: "working"},
		{name: "a reported question", state: "waiting_input", refused: true},
		{name: "a question only in the title", state: "idle", title: "[ ! ] Action Required | my-7", refused: true},
		{name: "a question only on the screen", state: "idle", title: "my-7", screen: "Switch models?\n› 1. Yes\n  Press enter to confirm or esc to go back\n\n", refused: true},
		{name: "the same words earlier on the screen", state: "idle", title: "my-7", screen: "  Press enter to confirm\n› Ask Codex to do anything\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, a := newFake(t)
			f.set("screen.0", tt.screen)
			p := f.add("MY-7", fakePane{State: tt.state, Outcome: tt.outcome, Title: tt.title}, command("MY-7", run1, "runner-1"))
			terminal := strconv.FormatInt(p.Pane, 10)
			err := a.Deliver(t.Context(), terminal, "--json 답\n둘째 줄")
			want := []string{"send 103 paste -- --json 답\n둘째 줄 TERN_PANE=103", "send 103 keys enter TERN_PANE=103"}
			if tt.refused {
				want = nil
			}
			if calls := f.calls(); (err != nil) != tt.refused || !slices.Equal(calls, want) {
				t.Fatalf("error %v, calls %q", err, calls)
			}
		})
	}
	t.Run("a terminal that is gone", func(t *testing.T) {
		t.Parallel()
		f, a := newFake(t)
		status := 1
		f.add("MY-7", fakePane{Exited: &status}, command("MY-7", run1, "runner-1"))
		f.add("mine", fakePane{}, "claude")
		for _, terminal := range []string{"103", "203", "303", "t98"} {
			if err := a.Deliver(t.Context(), terminal, "hi"); err == nil {
				t.Fatalf("delivered to %s", terminal)
			}
		}
		if calls := f.calls(); len(calls) != 0 {
			t.Fatalf("calls %q", calls)
		}
	})
}

func TestSendInput(t *testing.T) {
	t.Parallel()
	const menu, field = "Trust this folder?\n❯ 1. Yes\n  2. No\n", "Which branch?\n> \n"
	for _, tt := range []struct {
		name   string
		input  adapter.TerminalInput
		before string
		after  []string
		calls  []string
		want   string
	}{
		{"a key", adapter.TerminalInput{Key: "down"}, menu, []string{"Trust this folder?\n  1. Yes\n❯ 2. No\n"},
			[]string{"keys down"}, "Trust this folder?\n  1. Yes\n❯ 2. No"},
		{"text in a field is submitted", adapter.TerminalInput{Key: "text", Text: "my main"}, field, []string{"Which branch?\n> my\nmain\n", "● Working\n"},
			[]string{"text -- my main", "keys enter"}, "● Working"},
		{"text a menu took is not followed by Enter", adapter.TerminalInput{Key: "text", Text: "yes"}, menu, []string{"Run the tests?\n❯ 1. Yes\n"},
			[]string{"text -- yes"}, "Run the tests?\n❯ 1. Yes"},
		{"one character is a key", adapter.TerminalInput{Key: "text", Text: "2"}, menu, []string{"Delete 22 files?\n❯ 1. Yes\n  2. No\n"},
			[]string{"text -- 2"}, "Delete 22 files?\n❯ 1. Yes\n  2. No"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, a := newFake(t)
			p := f.add("MY-7", fakePane{State: "waiting_input"}, command("MY-7", run1, "runner-1"))
			f.set("screen.0", tt.before)
			for i, screen := range tt.after {
				f.set("screen."+strconv.Itoa(i+1), screen)
			}
			got, err := a.SendInput(t.Context(), run1, strconv.FormatInt(p.Pane, 10), tt.input)
			if err != nil || got != "터미널에서 확인 필요\n\n"+tt.want {
				t.Fatalf("got %q %v", got, err)
			}
			var want []string
			for _, call := range tt.calls {
				want = append(want, "send 103 "+call+" TERN_PANE=103")
			}
			if calls := f.calls(); !slices.Equal(calls, want) {
				t.Fatalf("calls %q\nwant %q", calls, want)
			}
		})
	}
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		f, a := newFake(t)
		f.add("MY-7", fakePane{State: "working"}, command("MY-7", run1, "runner-1"))
		f.add("MY-8", fakePane{State: "waiting_input"}, command("MY-8", run2, "runner-1"))
		f.add("MY-9", fakePane{State: "waiting_input"}, command("MY-9", run1, "runner-2"))
		for _, terminal := range []string{"103", "203", "303"} {
			if _, err := a.SendInput(t.Context(), run1, terminal, adapter.TerminalInput{Key: "enter"}); err == nil {
				t.Fatalf("typed into %s", terminal)
			}
		}
		if _, err := a.SendInput(t.Context(), run2, "203", adapter.TerminalInput{Key: "f1"}); err == nil {
			t.Fatal("typed an unknown key")
		}
		if calls := f.calls(); len(calls) != 0 {
			t.Fatalf("calls %q", calls)
		}
	})
}

// program starts a real process in a group of its own, as a pane's agent is.
func program(t *testing.T, script string) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); <-done })
	return cmd.Process.Pid
}

func TestCancelEndsTheAgentAndKeepsItsScreen(t *testing.T) {
	t.Parallel()
	for name, script := range map[string]string{
		"an agent that ends when asked": "exec sleep 60",
		"one that does not":             "trap '' TERM; while :; do sleep 1; done",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, a := newFake(t)
			pid := program(t, script)
			time.Sleep(50 * time.Millisecond) // the trap has to be set
			f.add("MY-7", fakePane{State: "waiting_input", PID: pid}, command("MY-7", run1, "runner-1"))
			if err := a.Cancel(t.Context(), "103"); err != nil {
				t.Fatal(err)
			}
			if syscall.Kill(pid, 0) == nil {
				t.Fatal("still runs")
			}
			for _, call := range f.calls() {
				if !strings.HasPrefix(call, "process ") {
					t.Fatalf("calls %q", f.calls())
				}
			}
		})
	}
	t.Run("nothing to end", func(t *testing.T) {
		t.Parallel()
		f, a := newFake(t)
		pid := program(t, "exec sleep 60")
		ended := 0
		f.add("mine", fakePane{PID: pid}, "claude")
		f.add("MY-7", fakePane{Exited: &ended}, command("MY-7", run1, "runner-1"))
		f.add("MY-7 theirs", fakePane{PID: pid}, command("MY-7", run1, "runner-2"))
		for _, terminal := range []string{"103", "203", "303", "999", "t98"} {
			if err := a.Cancel(t.Context(), terminal); err != nil {
				t.Fatalf("cancel %s: %v", terminal, err)
			}
		}
		if calls := f.calls(); syscall.Kill(pid, 0) != nil || len(calls) != 0 {
			t.Fatalf("touched a terminal that is not the run's: %q", calls)
		}
	})
	t.Run("a shell in its place after a reboot", func(t *testing.T) {
		t.Parallel()
		f, a := newFake(t)
		shell := fakePane{Args: []string{"-l"}, PID: os.Getpid()}
		f.add("MY-7", shell, command("MY-7", run1, "runner-1"))
		shell.Front = shell.PID + 1
		f.add("MY-7 in use", shell, command("MY-7", run1, "runner-1"))
		for _, terminal := range []string{"103", "203"} {
			if err := a.Cancel(t.Context(), terminal); err != nil {
				t.Fatalf("cancel %s: %v", terminal, err)
			}
		}
		if got := f.names(); !slices.Equal(got, []string{"MY-7 in use"}) {
			t.Fatalf("sessions %q", got)
		}
	})
}

func TestRemove(t *testing.T) {
	t.Parallel()
	ended := 1
	shell := []string{"-l"}
	setup := func(t *testing.T) (*fake, *Adapter) {
		f, a := newFake(t)
		mine := command("MY-7", run1, "runner-1")
		f.add("MY-7 first", fakePane{Exited: &ended}, mine)                                         // 103
		f.add("MY-7 second", fakePane{Exited: &ended}, command("MY-7", run2, "runner-1"))           // 203
		f.add("MY-7 theirs", fakePane{Exited: &ended}, command("MY-7", run1, "runner-2"))           // 303
		f.add("MY-70", fakePane{Exited: &ended}, command("MY-70", run1, "runner-1"))                // 403
		f.add("MY-7 rebooted", fakePane{Args: shell, PID: os.Getpid()}, mine)                       // 503
		f.add("MY-7 in use", fakePane{Args: shell, PID: os.Getpid(), Front: os.Getpid() + 1}, mine) // 603
		w := readWorld(f.dir)
		// A person split the first one.
		w.Sessions[0].Tabs[0].Blocks = append(w.Sessions[0].Tabs[0].Blocks, fakeBlock{ID: 999, Command: "vim"})
		writeWorld(f.dir, w)
		return f, a
	}
	changes := func(f *fake) []string {
		return slices.DeleteFunc(f.calls(), func(call string) bool { return strings.HasPrefix(call, "process ") })
	}
	t.Run("one run", func(t *testing.T) {
		t.Parallel()
		f, a := setup(t)
		if err := a.Remove(t.Context(), "MY-7", run1); err != nil {
			t.Fatal(err)
		}
		if got, want := changes(f), []string{"close 103 TERN_PANE=103", "kill session 501 TERN_PANE=503"}; !slices.Equal(got, want) {
			t.Fatalf("calls %q", got)
		}
	})
	t.Run("the whole issue", func(t *testing.T) {
		t.Parallel()
		f, a := setup(t)
		if err := a.Remove(t.Context(), "MY-7", ""); err != nil {
			t.Fatal(err)
		}
		if got, want := changes(f), []string{"close 103 TERN_PANE=103", "kill session 201 TERN_PANE=203", "kill session 501 TERN_PANE=503"}; !slices.Equal(got, want) {
			t.Fatalf("calls %q", got)
		}
	})
	t.Run("a live one stays, which is an error for a run", func(t *testing.T) {
		t.Parallel()
		f, a := newFake(t)
		f.add("MY-7", fakePane{}, command("MY-7", run1, "runner-1"))
		if err := a.Remove(t.Context(), "MY-7", ""); err != nil {
			t.Fatal(err)
		}
		if err := a.Remove(t.Context(), "MY-7", run1); err == nil {
			t.Fatal("no error")
		}
		if calls := f.calls(); len(calls) != 0 {
			t.Fatalf("calls %q", calls)
		}
	})
}

func TestEvictClosesWhatARunLeftBehind(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	left, other := program(t, "exec sleep 60"), program(t, "exec sleep 60")
	f.add("MY-7", fakePane{PID: left}, command("MY-7", run1, "runner-1"))
	f.add("MY-7 (2)", fakePane{PID: other}, command("MY-7", run2, "runner-1"))
	if err := a.Evict(t.Context(), "MY-7", run1); err != nil {
		t.Fatal(err)
	}
	if syscall.Kill(left, 0) == nil || syscall.Kill(other, 0) != nil {
		t.Fatal("ended the wrong agent")
	}
	if got := f.names(); !slices.Equal(got, []string{"MY-7 (2)"}) {
		t.Fatalf("sessions %q", got)
	}
}

func TestAdoptHandsTheTerminalOver(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.add("MY-7 Say hi", fakePane{}, command("MY-7", run1, "runner-1"))
	ended := 0
	f.add("MY-8", fakePane{Exited: &ended}, command("MY-8", run1, "runner-1"))
	if err := a.Adopt(t.Context(), "103", run2); err != nil {
		t.Fatal(err)
	}
	if err := a.Adopt(t.Context(), "203", run2); err == nil {
		t.Fatal("took an ended terminal over")
	}
	if got := f.names(); got[0] != "MY-7 Say hi · 0000b2" {
		t.Fatalf("names %q", got)
	}
	// Another runner process knows only what Tern tells.
	restarted := &Adapter{Bin: a.Bin, Runner: a.Runner}
	f.change(103, func(p *fakePane) { p.Exited = &ended })
	if err := restarted.Remove(t.Context(), "MY-7", run1); err != nil || len(f.names()) != 2 {
		t.Fatalf("the first run still owns it: %v %q", err, f.names())
	}
	if err := restarted.Remove(t.Context(), "MY-7", run2); err != nil || len(f.names()) != 1 {
		t.Fatalf("the second run does not own it: %v %q", err, f.names())
	}
}

func TestAdoptKeepsANameAPersonGave(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.add("리뷰 중", fakePane{State: "waiting_input"}, command("MY-7", run1, "runner-1"))
	if err := a.Adopt(t.Context(), "103", run2); err != nil {
		t.Fatal(err)
	}
	if calls := f.calls(); len(calls) != 0 {
		t.Fatalf("calls %q", calls)
	}
	if _, err := a.SendInput(t.Context(), run2, "103", adapter.TerminalInput{Key: "enter"}); err != nil {
		t.Fatalf("the new run cannot answer: %v", err)
	}
}

func TestScreen(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.set("screen.0", "one\ntwo  \n\n\n")
	if got, err := a.Screen(t.Context(), "103"); err != nil || got != "one\ntwo" {
		t.Fatalf("screen %q %v", got, err)
	}
	if _, err := a.Screen(t.Context(), "t98"); err == nil {
		t.Fatal("read another tool's terminal")
	}
}

func TestDialogKeepsTheChoices(t *testing.T) {
	t.Parallel()
	f, a := newFake(t)
	f.set("screen.0", strings.Repeat("─", 80)+"\n │ first │\n\n"+strings.Repeat("filler\n", 30)+strings.Repeat("═", 80)+"\n❯ 1. Yes  \n  2. No\n")
	got := strings.Split(a.dialog(t.Context(), 103), "\n")
	if len(got) != dialogLines || got[0] != "filler" || got[dialogLines-2] != "❯ 1. Yes" || got[dialogLines-1] != "  2. No" {
		t.Fatalf("dialog %q", got)
	}
}
