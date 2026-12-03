package herdr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"my-ticket/server/internal/adapter"
)

// fakeHC is an hc stand-in. For each call it records the arguments, then
// prints <dir>/<command>.<n>.out (or <command>.out), prints <command>.err to
// stderr and exits with <command>.code. A missing events output keeps the
// stream open, like a live terminal with nothing new.
type fakeHC struct {
	t   *testing.T
	dir string
}

const fakeScript = `#!/bin/sh
dir=%q
cmd="$1"
n=$(cat "$dir/$cmd.n" 2>/dev/null || echo 0)
n=$((n + 1))
echo "$n" > "$dir/$cmd.n"
{ for arg in "$@"; do printf '%%s\037' "$arg"; done; printf '\036'; } >> "$dir/calls"
if [ -f "$dir/$cmd.$n.out" ]; then cat "$dir/$cmd.$n.out"
elif [ -f "$dir/$cmd.out" ]; then cat "$dir/$cmd.out"
elif [ "$cmd" = events ]; then exec sleep 30
fi
[ -f "$dir/$cmd.err" ] && cat "$dir/$cmd.err" >&2
exit $(cat "$dir/$cmd.code" 2>/dev/null || echo 0)
`

func newFake(t *testing.T) (*fakeHC, *Adapter) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hc")
	if err := os.WriteFile(path, []byte(fmt.Sprintf(fakeScript, dir)), 0o755); err != nil {
		t.Fatal(err)
	}
	a := New(map[string][]string{"pi": {"env", "PATH=/opt/node/bin", "/opt/node/bin/pi"}}, nil)
	a.HC, a.Retry, a.MaxRetry = path, 20*time.Millisecond, 40*time.Millisecond
	return &fakeHC{t: t, dir: dir}, a
}

func (f *fakeHC) set(name, content string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeHC) calls() [][]string {
	data, _ := os.ReadFile(filepath.Join(f.dir, "calls"))
	var out [][]string
	for _, record := range strings.Split(string(data), "\036") {
		if record == "" {
			continue
		}
		out = append(out, strings.Split(strings.TrimSuffix(record, "\037"), "\037"))
	}
	return out
}

func (f *fakeHC) commands() []string {
	var out []string
	for _, call := range f.calls() {
		out = append(out, call[0])
	}
	return out
}

var job = adapter.Job{
	Run: "0193a000-0000-7000-8000-000000000001", Issue: "MY-7", Message: "MY-7 Say hi\n\nAnswer in one line.",
	ADE: "claude", Model: "opus", Effort: "high", Worktree: "/work/my-7",
}

func TestStart(t *testing.T) {
	const wrap = `PATH="$0${PATH:+:$PATH}"; export PATH; exec "$@"`
	tests := []struct {
		name  string
		job   func(adapter.Job) adapter.Job
		argv  []string
		tools string
	}{
		{"claude with model and effort", func(j adapter.Job) adapter.Job { return j },
			[]string{"claude", "--permission-mode", "auto", "--model", "opus", "--effort", "high", "MY-7 Say hi\n\nAnswer in one line."}, ""},
		{"claude without model and effort", func(j adapter.Job) adapter.Job { j.Model, j.Effort = "", ""; return j },
			[]string{"claude", "--permission-mode", "auto", "MY-7 Say hi\n\nAnswer in one line."}, ""},
		{"pi through its configured command", func(j adapter.Job) adapter.Job {
			j.ADE, j.Model, j.Message = "pi", "openai/gpt", "MY-7 Say hi"
			return j
		},
			[]string{"env", "PATH=/opt/node/bin", "/opt/node/bin/pi", "--model", "openai/gpt:high", "MY-7 Say hi"}, ""},
		{"agy with a model picked from its list", func(j adapter.Job) adapter.Job {
			j.ADE, j.Model, j.Effort, j.Message = "agy", "claude-opus-5-5-low", "", "MY-7 Say hi"
			return j
		},
			[]string{"agy", "--model", "claude-opus-5-5-low", "--mode", "auto", "-i", "MY-7 Say hi"}, ""},
		{"codex with a model and effort picked from its list", func(j adapter.Job) adapter.Job {
			j.ADE, j.Model, j.Effort, j.Message = "codex", "gpt-6-astra", "high", "MY-7 Say hi"
			return j
		},
			[]string{"codex", "--approve-for-me", "--model", "gpt-6-astra", "-c", `model_reasoning_effort="high"`, "MY-7 Say hi"}, ""},
		{"mt folder first on the core's PATH", func(j adapter.Job) adapter.Job { j.Model, j.Effort = "", ""; return j },
			[]string{"/bin/sh", "-c", wrap, "/opt/mt", "claude", "--permission-mode", "auto", "MY-7 Say hi\n\nAnswer in one line."}, "/opt/mt"},
		{"mt folder also in a PATH that env replaces", func(j adapter.Job) adapter.Job {
			j.ADE, j.Model, j.Effort, j.Message = "pi", "", "", "MY-7 Say hi"
			return j
		},
			[]string{"/bin/sh", "-c", wrap, "/opt/mt", "env", "PATH=/opt/mt:/opt/node/bin", "/opt/node/bin/pi", "MY-7 Say hi"}, "/opt/mt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hc, a := newFake(t)
			a.Tools = tt.tools
			hc.set("run.out", `{"address":"t42","agent":"claude","name":"mt-my-7","state":"live","turn":0}`)
			address, err := a.Start(t.Context(), tt.job(job))
			if err != nil || address != "t42" {
				t.Fatalf("start: %q %v", address, err)
			}
			want := append([]string{"run", "--json", "--bg", "--no-parent", "--name", "mt-my-7", "--cwd", "/work/my-7",
				"--label", "app=my-ticket", "--label", "issue=MY-7", "--label", "run=" + job.Run, "--"}, tt.argv...)
			if calls := hc.calls(); len(calls) != 1 || !slices.Equal(calls[0], want) {
				t.Fatalf("calls %q\nwant %q", calls, want)
			}
		})
	}
}

func TestStartFailures(t *testing.T) {
	t.Run("hc reports an error", func(t *testing.T) {
		hc, a := newFake(t)
		hc.set("run.err", `{"error":{"kind":"unavailable","message":"core is not running","hint":"hc server start"}}`)
		hc.set("run.code", "1")
		_, err := a.Start(t.Context(), job)
		var hcErr *Error
		if !errors.As(err, &hcErr) || hcErr.Kind != "unavailable" || err.Error() != "hc run: core is not running" {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("hc is missing", func(t *testing.T) {
		_, a := newFake(t)
		a.HC = filepath.Join(t.TempDir(), "hc")
		if _, err := a.Start(t.Context(), job); err == nil || !strings.HasPrefix(err.Error(), "hc 없음") {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("unknown ADE never reaches hc", func(t *testing.T) {
		hc, a := newFake(t)
		bad := job
		bad.ADE = "vim"
		if _, err := a.Start(t.Context(), bad); err == nil || len(hc.calls()) != 0 {
			t.Fatalf("error %v calls %q", err, hc.calls())
		}
	})
}

func TestDeliverAndCancel(t *testing.T) {
	hc, a := newFake(t)
	hc.set("get.out", `{"address":"t42","state":"live","status":{"app":"claude-code","state":"working"}}`)
	if err := a.Deliver(t.Context(), "t42", "-looks like a flag"); err != nil {
		t.Fatal(err)
	}
	if err := a.Cancel(t.Context(), "t42"); err != nil {
		t.Fatal(err)
	}
	calls := hc.calls()
	want := [][]string{
		{"send", "--json", "--", "t42", "-looks like a flag"},
		{"get", "--json", "--", "t42"},
		{"interrupt", "--json", "--timeout", "3", "--", "t42"},
		{"kill", "--json", "--", "t42"},
	}
	if !slices.EqualFunc(calls, want, slices.Equal) {
		t.Fatalf("calls %q", calls)
	}

	// No key goes into a dialog that waits for a person; the terminal just ends.
	hc, a = newFake(t)
	hc.set("get.out", `{"address":"t42","state":"live","status":{"app":"claude-code","kind":"permission","msg":"trust this folder","state":"blocked"}}`)
	if err := a.Cancel(t.Context(), "t42"); err != nil {
		t.Fatal(err)
	}
	if got := hc.commands(); !slices.Equal(got, []string{"get", "kill"}) {
		t.Fatalf("cancel of a blocked terminal: %q", got)
	}

	// A terminal that is already gone counts as cancelled.
	hc, a = newFake(t)
	hc.set("get.err", `{"error":{"kind":"not_found","message":"no terminal \"t42\""}}`)
	hc.set("get.code", "3")
	if err := a.Cancel(t.Context(), "t42"); err != nil || !slices.Equal(hc.commands(), []string{"get"}) {
		t.Fatalf("cancel of a gone terminal: %v %q", err, hc.commands())
	}
	hc, a = newFake(t)
	hc.set("kill.err", `{"error":{"kind":"not_found","message":"no terminal \"t42\""}}`)
	hc.set("kill.code", "3")
	if err := a.Cancel(t.Context(), "t42"); err != nil {
		t.Fatal(err)
	}

	hc.set("send.err", `{"error":{"kind":"blocked","message":"t42 is blocked"}}`)
	hc.set("send.code", "9")
	if err := a.Deliver(t.Context(), "t42", "hi"); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("deliver to blocked terminal: %v", err)
	}
}

const (
	snapshotLive     = `{"channel":null,"seq":1,"terminals":[{"address":"t42","state":"live","status":null,"labels":{"run":"r"}}]}`
	snapshotWorking  = `{"channel":null,"seq":1,"terminals":[{"address":"t42","state":"live","status":{"app":"claude-code","state":"working"}}]}`
	snapshotFinished = `{"channel":null,"seq":1,"terminals":[{"address":"t42","state":"finished","status":null}]}`
	snapshotEmpty    = `{"channel":null,"seq":1,"terminals":[]}`
)

func TestSendInput(t *testing.T) {
	for _, tc := range []struct {
		name, state, label string
		input              adapter.TerminalInput
		want               []string
	}{
		{"down", "blocked", job.Run, adapter.TerminalInput{Key: "down"}, []string{"keys", "--json", "--", "t7", "down"}},
		{"text as one argument", "blocked", job.Run, adapter.TerminalInput{Key: "text", Text: "--example 문장"}, []string{"send", "--json", "--force", "--", "t7", "--example 문장"}},
		{"working", "working", job.Run, adapter.TerminalInput{Key: "enter"}, nil},
		{"wrong run", "blocked", "other", adapter.TerminalInput{Key: "enter"}, nil},
		{"not allowlisted", "blocked", job.Run, adapter.TerminalInput{Key: "ctrl+c"}, nil},
		{"not plain text", "blocked", job.Run, adapter.TerminalInput{Key: "text", Text: "no\nyes"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, a := newFake(t)
			f.set("get.out", fmt.Sprintf(`{"address":"t7","state":"live","labels":{"run":%q},"status":{"state":%q}}`, tc.label, tc.state))
			f.set("read.1.out", "> No\n  Yes\n")
			f.set("read.2.out", "> No\n  Yes\n")
			f.set("read.out", "  No\n> Yes\n")
			body, err := a.SendInput(t.Context(), job.Run, "t7", tc.input)
			if tc.want == nil {
				if err == nil || slices.Contains(f.commands(), "keys") || slices.Contains(f.commands(), "send") {
					t.Fatalf("must not type: %v; calls %v", err, f.calls())
				}
				return
			}
			if err != nil || !strings.HasSuffix(body, "\n  No\n> Yes") || !slices.ContainsFunc(f.calls(), func(call []string) bool { return slices.Equal(call, tc.want) }) {
				t.Fatalf("body %q, error %v, calls %v", body, err, f.calls())
			}
		})
	}
}

func statusLine(state, msg string) string {
	return `{"jsonrpc":"2.0","method":"event","params":{"data":{"records":{},"reported":true,"status":{"app":"claude-code","kind":"permission","msg":"` + msg + `","state":"` + state + `"}},"seq":2,"terminal":"t42","type":"status"}}`
}

const finishedLine = `{"jsonrpc":"2.0","method":"event","params":{"data":{"exit_code":0,"reason":"exited"},"seq":9,"terminal":"t42","type":"finished"}}`

func collect(t *testing.T, events <-chan adapter.Event) []adapter.Event {
	t.Helper()
	var out []adapter.Event
	timeout := time.After(5 * time.Second)
	for {
		select {
		case event, ok := <-events:
			if !ok {
				return out
			}
			out = append(out, event)
		case <-timeout:
			t.Fatalf("watch did not end; got %+v", out)
		}
	}
}

func kinds(events []adapter.Event) []adapter.EventKind {
	var out []adapter.EventKind
	for _, event := range events {
		out = append(out, event.Kind)
	}
	return out
}

func TestWatchMapsStatuses(t *testing.T) {
	hc, a := newFake(t)
	hc.set("events.1.out", strings.Join([]string{
		snapshotWorking,
		`{"jsonrpc":"2.0","method":"event","params":{"data":{},"seq":2,"terminal":"t99","type":"status"}}`,
		statusLine("working", ""),
		statusLine("blocked", "trust this folder"),
		statusLine("working", ""),
		statusLine("idle", ""),
		statusLine("done", "finished"),
		statusLine("error", "rate limited"),
		finishedLine,
	}, "\n")+"\n")
	hc.set("read.out", "\n  Quick safety check\n ❯ No, exit\n   Yes, I trust this folder\n\n")
	events, err := a.Watch(t.Context(), "r", "t42")
	if err != nil {
		t.Fatal(err)
	}
	got := collect(t, events)
	want := []adapter.EventKind{adapter.Working, adapter.Blocked, adapter.Working, adapter.Idle, adapter.Idle, adapter.Failed, adapter.Exited}
	if !slices.Equal(kinds(got), want) {
		t.Fatalf("events %+v", got)
	}
	if got[1].Detail != "trust this folder\n\n  Quick safety check\n ❯ No, exit\n   Yes, I trust this folder" {
		t.Fatalf("blocked detail %q", got[1].Detail)
	}
	if !strings.HasPrefix(got[5].Detail, "ADE 오류: rate limited\n\n") {
		t.Fatalf("failed detail %q", got[5].Detail)
	}
	if calls := hc.calls(); !slices.Equal(calls[0], []string{"events", "--json", "--label", "run=r"}) {
		t.Fatalf("events call %q", calls[0])
	}
}

func TestWatchEndsOnlyWhenHCSaysSo(t *testing.T) {
	for _, snapshot := range []string{snapshotEmpty, snapshotFinished} {
		hc, a := newFake(t)
		hc.set("events.out", snapshot+"\n")
		events, _ := a.Watch(t.Context(), "r", "t42")
		if got := kinds(collect(t, events)); !slices.Equal(got, []adapter.EventKind{adapter.Exited}) {
			t.Fatalf("snapshot %s: %v", snapshot, got)
		}
	}

	// hc failing or its stream ending is not an exit: watch follows again.
	hc, a := newFake(t)
	hc.set("events.1.err", "")
	hc.set("events.1.out", "")
	hc.set("events.2.out", snapshotLive+"\n")
	hc.set("events.3.out", snapshotLive+"\n"+statusLine("working", "")+"\n")
	hc.set("events.4.out", snapshotEmpty+"\n")
	events, _ := a.Watch(t.Context(), "r", "t42")
	if got := kinds(collect(t, events)); !slices.Equal(got, []adapter.EventKind{adapter.Working, adapter.Exited}) {
		t.Fatalf("events %v", got)
	}
	if n := len(hc.commands()); n != 4 {
		t.Fatalf("hc events calls %d", n)
	}

	// A cancelled watch closes without inventing an exit.
	hc, a = newFake(t)
	hc.set("events.1.out", snapshotWorking+"\n")
	hc.set("events.2.out", snapshotLive+"\n")
	ctx, cancel := context.WithCancel(t.Context())
	events, _ = a.Watch(ctx, "r", "t42")
	if event := <-events; event.Kind != adapter.Working {
		t.Fatalf("first event %+v", event)
	}
	cancel()
	if got := collect(t, events); len(got) != 0 {
		t.Fatalf("events after cancel %+v", got)
	}
}

func TestFirstMessageNotSent(t *testing.T) {
	tests := []struct {
		name   string
		screen string
		resent bool
	}{
		{"resent once the agent is idle", "Welcome\n> \n", true},
		{"not resent when the screen shows it", "> MY-7 Say hi\nWorking…\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hc, a := newFake(t)
			hc.set("run.out", `{"address":"t42","first_message":{"sent":false,"reason":"not_ready"}}`)
			hc.set("read.out", tt.screen)
			hc.set("events.1.out", strings.Join([]string{snapshotLive, statusLine("blocked", "trust"), statusLine("idle", ""), statusLine("idle", "x"), finishedLine}, "\n")+"\n")
			if _, err := a.Start(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			events, _ := a.Watch(t.Context(), job.Run, "t42")
			collect(t, events)
			var sends [][]string
			for _, call := range hc.calls() {
				if call[0] == "send" {
					sends = append(sends, call)
				}
			}
			want := [][]string{}
			if tt.resent {
				want = [][]string{{"send", "--json", "--if", "idle", "--", "t42", "MY-7 Say hi\n\nAnswer in one line."}}
			}
			if !slices.EqualFunc(sends, want, slices.Equal) {
				t.Fatalf("sends %q", sends)
			}
		})
	}
}

func TestAdopt(t *testing.T) {
	t.Run("live terminal is relabeled", func(t *testing.T) {
		hc, a := newFake(t)
		hc.set("get.out", `{"address":"t42","state":"live","status":{"state":"idle"}}`)
		if err := a.Adopt(t.Context(), "t42", "0193a000-0000-7000-8000-000000000002"); err != nil {
			t.Fatal(err)
		}
		calls := hc.calls()
		want := []string{"label", "--json", "--", "t42", "run=0193a000-0000-7000-8000-000000000002"}
		if len(calls) != 2 || !slices.Equal(calls[1], want) {
			t.Fatalf("calls %q", calls)
		}
	})
	t.Run("finished terminal is refused", func(t *testing.T) {
		hc, a := newFake(t)
		hc.set("get.out", `{"address":"t42","state":"finished"}`)
		if err := a.Adopt(t.Context(), "t42", job.Run); err == nil || !slices.Equal(hc.commands(), []string{"get"}) {
			t.Fatalf("adopt finished: %v %q", err, hc.commands())
		}
	})
}

func TestRemoveFinishedTerminalsOfAnIssue(t *testing.T) {
	f, a := newFake(t)
	f.set("ls.out", `{"terminals":[{"address":"t1","state":"finished"},{"address":"t2","state":"live"},{"address":"t3","state":"finished"}]}`)
	if err := a.Remove(context.Background(), "LIB-22", ""); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"ls", "--all", "--json", "--label", "app=my-ticket", "--label", "issue=LIB-22"},
		{"rm", "--json", "--", "t1"},
		{"rm", "--json", "--", "t3"},
	}
	if got := f.calls(); !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("calls %q", got)
	}
	// A terminal someone removed meanwhile is fine; other failures are not.
	f.set("rm.err", `{"error":{"kind":"not_found","message":"no terminal"}}`)
	f.set("rm.code", "1")
	if err := a.Remove(context.Background(), "LIB-22", ""); err != nil {
		t.Fatal(err)
	}
	f.set("rm.err", `{"error":{"kind":"busy","message":"core busy"}}`)
	if err := a.Remove(context.Background(), "LIB-22", ""); err == nil || !strings.Contains(err.Error(), "core busy") {
		t.Fatalf("error %v", err)
	}
}

func TestRemoveFinishedTerminalsOfARun(t *testing.T) {
	f, a := newFake(t)
	f.set("ls.out", `{"terminals":[{"address":"t1","state":"finished"}]}`)
	if err := a.Remove(context.Background(), "LIB-22", "run-1"); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"ls", "--all", "--json", "--label", "app=my-ticket", "--label", "issue=LIB-22", "--label", "run=run-1"},
		{"rm", "--json", "--", "t1"},
	}
	if got := f.calls(); !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("calls %q", got)
	}
	// A run's terminal that is still live was not closed: say so, so the
	// removal is asked for again.
	f.set("ls.out", `{"terminals":[{"address":"t2","state":"live"}]}`)
	if err := a.Remove(context.Background(), "LIB-22", "run-2"); err == nil || !strings.Contains(err.Error(), "still live") {
		t.Fatalf("error %v", err)
	}
}

// A resend hc refuses for a moment (the agent got busy) is tried at the next
// idle; one that keeps failing ends the run instead of leaving it idle.
func TestFirstMessageResendIsRetried(t *testing.T) {
	refused := `{"error":{"kind":"status_mismatch","message":"terminal is not idle"}}`
	t.Run("second try", func(t *testing.T) {
		hc, a := newFake(t)
		hc.set("run.out", `{"address":"t42","first_message":{"sent":false,"reason":"not_ready"}}`)
		hc.set("read.out", "Welcome\n> \n")
		hc.set("send.err", refused)
		hc.set("send.code", "10")
		hc.set("events.1.out", strings.Join([]string{snapshotLive, statusLine("idle", ""), statusLine("working", ""), statusLine("idle", ""), finishedLine}, "\n")+"\n")
		if _, err := a.Start(t.Context(), job); err != nil {
			t.Fatal(err)
		}
		events, _ := a.Watch(t.Context(), job.Run, "t42")
		got := collect(t, events)
		if sends := count(hc.commands(), "send"); sends != 2 {
			t.Fatalf("sends %d, events %+v", sends, got)
		}
	})
	t.Run("gives up", func(t *testing.T) {
		hc, a := newFake(t)
		hc.set("run.out", `{"address":"t42","first_message":{"sent":false,"reason":"not_ready"}}`)
		hc.set("read.out", "Welcome\n> \n")
		hc.set("send.err", refused)
		hc.set("send.code", "10")
		lines := []string{snapshotLive}
		for range 5 {
			lines = append(lines, statusLine("idle", ""), statusLine("working", ""))
		}
		hc.set("events.1.out", strings.Join(append(lines, finishedLine), "\n")+"\n")
		if _, err := a.Start(t.Context(), job); err != nil {
			t.Fatal(err)
		}
		events, _ := a.Watch(t.Context(), job.Run, "t42")
		got := collect(t, events)
		if sends := count(hc.commands(), "send"); sends != 3 {
			t.Fatalf("sends %d", sends)
		}
		if !slices.ContainsFunc(got, func(e adapter.Event) bool {
			return e.Kind == adapter.Failed && strings.HasPrefix(e.Detail, "첫 메시지를 전달하지 못함")
		}) {
			t.Fatalf("events %+v", got)
		}
	})
}

func count(list []string, value string) int {
	n := 0
	for _, v := range list {
		if v == value {
			n++
		}
	}
	return n
}
