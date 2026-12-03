package herdr

import (
	"context"
	"slices"
	"strings"
	"testing"

	"my-ticket/server/internal/ade"
)

// Two runners on one machine (profiles default and work) share the Herdr
// core: each labels its terminals and touches only its own.
func TestStartLabelsTheRunnerAndAppliesEnv(t *testing.T) {
	const wrap = `PATH="$0${PATH:+:$PATH}"; export PATH; exec "$@"`
	for _, tc := range []struct {
		name, profile, tools string
		want                 []string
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
			a.Tools, a.Runner, a.Profile = tc.tools, "r1", tc.profile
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
	for _, tc := range []struct{ profile, issue, want string }{
		{"", "LIB-22", "mt-lib-22"},
		{"work", "LIB-22", "mt-work-lib-22"},
		{"a-very-long-profile-name", "ABCDE-99999", "mt-a-very-long-prof-abcde-99999"},
	} {
		got := Name(tc.profile, tc.issue)
		if got != tc.want || len(got) > 32 {
			t.Errorf("Name(%q, %q) = %q, want %q", tc.profile, tc.issue, got, tc.want)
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
	t.Run("profile runner takes only its own", func(t *testing.T) {
		f, a := newFake(t)
		a.Runner, a.Profile = "r2", "work"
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
