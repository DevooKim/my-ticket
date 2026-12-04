package herdr

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-ticket/server/internal/ade"
)

// Two runners on one machine (workspaces default and work) share the Herdr
// core: each labels its terminals and touches only its own.
func TestStartLabelsTheRunnerAndAppliesEnv(t *testing.T) {
	const wrap = `PATH="$0${PATH:+:$PATH}"; export PATH; exec "$@"`
	for _, tc := range []struct {
		name, workspace, tools string
		want                   []string
	}{
		{"default runner", "", "/opt/mt", append([]string{"--name", "mt-my-7"},
			"--cwd", "/work/my-7", "--label", "app=my-ticket", "--label", "issue=MY-7", "--label", "run="+job.Run, "--label", "runner=r1", "--",
			"/bin/sh", "-c", wrap, "/opt/mt", "env", "-u", "GH_CONFIG_DIR", "CLAUDE_CONFIG_DIR=/home/u/.claude-work",
			"claude", "--permission-mode", "auto", "--model", "opus", "--effort", "high", job.Message)},
		{"work runner without mt folder", "work", "", append([]string{"--name", "mt-work-my-7"},
			"--cwd", "/work/my-7", "--label", "app=my-ticket", "--label", "issue=MY-7", "--label", "run="+job.Run, "--label", "runner=r1", "--",
			"env", "-u", "GH_CONFIG_DIR", "CLAUDE_CONFIG_DIR=/home/u/.claude-work",
			"claude", "--permission-mode", "auto", "--model", "opus", "--effort", "high", job.Message)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hc, a := newFake(t)
			a.Tools, a.Runner, a.Workspace = tc.tools, "r1", tc.workspace
			a.Env = ade.Env{"CLAUDE_CONFIG_DIR": "/home/u/.claude-work", "GH_CONFIG_DIR": ""}
			hc.set("run.out", `{"address":"t42","state":"live"}`)
			if _, err := a.Start(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			want := append([]string{"run", "--json", "--bg", "--no-parent"}, tc.want...)
			if calls := hc.calls(); len(calls) != 1 || !slices.Equal(calls[0], want) {
				t.Fatalf("calls %q\nwant %q", calls, want)
			}
		})
	}
	// A command.<ade> that sets PATH through env still gets the mt folder
	// there, with [env] applied around it.
	hc, a := newFake(t)
	a.Tools, a.Env = "/opt/mt", ade.Env{"CODEX_HOME": "/home/u/.codex-work"}
	hc.set("run.out", `{"address":"t42","state":"live"}`)
	j := job
	j.ADE, j.Model, j.Effort, j.Message = "pi", "", "", "MY-7 Say hi"
	if _, err := a.Start(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	call := hc.calls()[0]
	argv := call[slices.Index(call, "--")+1:]
	if want := []string{"/bin/sh", "-c", wrap, "/opt/mt", "env", "CODEX_HOME=/home/u/.codex-work", "env", "PATH=/opt/mt:/opt/node/bin", "/opt/node/bin/pi", "MY-7 Say hi"}; !slices.Equal(argv, want) {
		t.Fatalf("argv %q\nwant %q", argv, want)
	}
	if strings.Contains(strings.Join(call[:slices.Index(call, "--")], " "), "codex-work") {
		t.Fatalf("[env] value in the terminal name or labels: %q", call)
	}
}

func TestNameFitsHC(t *testing.T) {
	for _, tc := range []struct{ workspace, issue, want string }{
		{"", "LIB-22", "mt-lib-22"},
		{"work", "LIB-22", "mt-work-lib-22"},
		{"a-very-long-workspace-name", "ABCDE-99999", "mt-a-very-long-work-abcde-99999"},
	} {
		got := Name(tc.workspace, tc.issue)
		if got != tc.want || len(got) > 32 {
			t.Errorf("Name(%q, %q) = %q, want %q", tc.workspace, tc.issue, got, tc.want)
		}
	}
}

func TestRemoveLeavesOtherRunnersTerminals(t *testing.T) {
	issue := `{"terminals":[{"address":"t1","state":"finished"},{"address":"t2","state":"finished"},{"address":"t3","state":"finished"},{"address":"t4","state":"live"}]}`
	t.Run("default runner also takes terminals from before runner labels", func(t *testing.T) {
		f, a := newFake(t)
		a.Runner = "r1"
		f.set("ls.1.out", issue)
		f.set("ls.2.out", `{"terminals":[{"address":"t1","state":"finished"}]}`)
		f.set("get.1.out", `{"address":"t2","state":"finished","labels":{"app":"my-ticket","runner":"r2"}}`)
		f.set("get.2.out", `{"address":"t3","state":"finished","labels":{"app":"my-ticket"}}`)
		f.set("get.3.out", `{"address":"t4","state":"live","labels":{"app":"my-ticket"}}`)
		if err := a.Remove(context.Background(), "LIB-22", ""); err != nil {
			t.Fatal(err)
		}
		base := []string{"ls", "--all", "--json", "--label", "app=my-ticket", "--label", "issue=LIB-22"}
		want := [][]string{
			base, append(slices.Clone(base), "--label", "runner=r1"),
			{"get", "--json", "--", "t2"}, {"get", "--json", "--", "t3"}, {"get", "--json", "--", "t4"},
			{"rm", "--json", "--", "t1"}, {"rm", "--json", "--", "t3"},
		}
		if got := f.calls(); !slices.EqualFunc(got, want, slices.Equal) {
			t.Fatalf("calls %q", got)
		}
	})
	t.Run("a terminal hc cannot answer for is left, the rest removed", func(t *testing.T) {
		f, a := newFake(t)
		a.Runner = "r1"
		f.set("ls.1.out", issue)
		f.set("ls.2.out", `{"terminals":[{"address":"t1","state":"finished"}]}`)
		f.set("get.err", `{"error":{"kind":"unreachable","message":"machine myserver is not connected"}}`)
		f.set("get.code", "1")
		if err := a.Remove(context.Background(), "LIB-22", ""); err != nil {
			t.Fatal(err)
		}
		if got := f.commands(); !slices.Equal(got, []string{"ls", "ls", "get", "get", "get", "rm"}) || f.calls()[5][3] != "t1" {
			t.Fatalf("calls %q", f.calls())
		}
	})
	t.Run("workspace runner takes only its own", func(t *testing.T) {
		f, a := newFake(t)
		a.Runner, a.Workspace = "r2", "work"
		f.set("ls.1.out", issue)
		f.set("ls.2.out", `{"terminals":[{"address":"t2","state":"finished"}]}`)
		if err := a.Remove(context.Background(), "LIB-22", ""); err != nil {
			t.Fatal(err)
		}
		if got := f.commands(); !slices.Equal(got, []string{"ls", "ls", "rm"}) || f.calls()[2][3] != "t2" {
			t.Fatalf("calls %q", f.calls())
		}
	})
}

func TestAdoptLabelsTheRunner(t *testing.T) {
	hc, a := newFake(t)
	a.Runner = "r1"
	hc.set("get.out", `{"address":"t42","state":"live","status":{"state":"idle"}}`)
	if err := a.Adopt(t.Context(), "t42", job.Run); err != nil {
		t.Fatal(err)
	}
	if got := hc.calls()[1]; !slices.Equal(got, []string{"label", "--json", "--", "t42", "run=" + job.Run, "runner=r1"}) {
		t.Fatalf("label call %q", got)
	}
}

// hc tags a text with the calling terminal's address, and an agent reads a
// tagged text as another agent's report. The core is still found by the rest.
func TestCallsDropOnlyTheSenderIdentity(t *testing.T) {
	script := filepath.Join(t.TempDir(), "hc")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nenv\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HC_TERMINAL_ID", "t3")
	t.Setenv("HC_TERMINAL_SOCKET", "/run/terminal.sock")
	t.Setenv("HC_SESSION", "mine")
	a := New(nil, nil)
	a.HC = script
	out, err := a.call(t.Context(), "send")
	if err != nil {
		t.Fatal(err)
	}
	env := string(out)
	if strings.Contains(env, "HC_TERMINAL_ID") {
		t.Fatalf("sender identity passed on:\n%s", env)
	}
	for _, want := range []string{"HC_TERMINAL_SOCKET=/run/terminal.sock", "HC_SESSION=mine"} {
		if !strings.Contains(env, want) {
			t.Fatalf("lost %s:\n%s", want, env)
		}
	}
}

func TestEvictClosesLiveTerminalsOfTheRun(t *testing.T) {
	ls := []string{"ls", "--json", "--label", "app=my-ticket", "--label", "issue=MY-7", "--label", "run=r1"}
	t.Run("a live terminal is cancelled and removed", func(t *testing.T) {
		f, a := newFake(t)
		// A live terminal's status is a word in hc ls, unlike in hc get.
		f.set("ls.1.out", `{"terminals":[{"address":"t9","state":"live","status":"working","turn":3}]}`)
		f.set("ls.2.out", `{"terminals":[{"address":"t9","state":"finished"}]}`)
		f.set("get.out", `{"address":"t9","state":"live","status":{"state":"working"}}`)
		if err := a.Evict(t.Context(), "MY-7", "r1"); err != nil {
			t.Fatal(err)
		}
		want := [][]string{
			ls,
			{"get", "--json", "--", "t9"}, {"interrupt", "--json", "--timeout", "3", "--", "t9"}, {"kill", "--json", "--", "t9"},
			{"ls", "--all", "--json", "--label", "app=my-ticket", "--label", "issue=MY-7", "--label", "run=r1"},
			{"rm", "--json", "--", "t9"},
		}
		if got := f.calls(); !slices.EqualFunc(got, want, slices.Equal) {
			t.Fatalf("calls %q", got)
		}
	})
	t.Run("nothing live leaves the machine alone", func(t *testing.T) {
		f, a := newFake(t)
		f.set("ls.out", `{"terminals":[]}`)
		if err := a.Evict(t.Context(), "MY-7", "r1"); err != nil || !slices.EqualFunc(f.calls(), [][]string{ls}, slices.Equal) {
			t.Fatalf("evict: %v %q", err, f.calls())
		}
	})
	t.Run("only this runner's terminal", func(t *testing.T) {
		f, a := newFake(t)
		a.Runner, a.Workspace = "r2", "work"
		f.set("ls.1.out", `{"terminals":[{"address":"t8","state":"live"},{"address":"t9","state":"live"}]}`)
		f.set("ls.2.out", `{"terminals":[{"address":"t9","state":"live"}]}`)
		f.set("ls.3.out", `{"terminals":[]}`)
		f.set("ls.4.out", `{"terminals":[]}`)
		f.set("get.out", `{"address":"t9","state":"live","status":{"state":"working"}}`)
		if err := a.Evict(t.Context(), "MY-7", "r1"); err != nil {
			t.Fatal(err)
		}
		for _, call := range f.calls() {
			if call[0] == "kill" && call[len(call)-1] != "t9" {
				t.Fatalf("killed another runner's terminal: %q", call)
			}
		}
	})
	t.Run("a terminal that will not end is an error", func(t *testing.T) {
		f, a := newFake(t)
		f.set("ls.out", `{"terminals":[{"address":"t9","state":"live"}]}`)
		f.set("get.out", `{"address":"t9","state":"live"}`)
		f.set("kill.err", `{"error":{"kind":"busy","message":"core busy"}}`)
		f.set("kill.code", "1")
		if err := a.Evict(t.Context(), "MY-7", "r1"); err == nil || !strings.Contains(err.Error(), "core busy") {
			t.Fatalf("error %v", err)
		}
	})
}
