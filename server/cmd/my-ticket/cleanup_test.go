package main

import (
	"net/http"
	"testing"
	"time"
)

// removed waits until a terminal is closed and removed from the tool.
func (f *runnerFixture) removed(address string) {
	f.t.Helper()
	eventually(f.t, func() bool { t := f.terminal(address); return !t.Alive && t.Removed },
		func() string { return "terminal " + address + " not removed" })
}

// kept checks that a closed terminal stays readable a while after its run failed.
func (f *runnerFixture) kept(address string) {
	f.t.Helper()
	eventually(f.t, func() bool { return !f.terminal(address).Alive }, func() string { return "terminal " + address + " still alive" })
	time.Sleep(200 * time.Millisecond)
	if f.terminal(address).Removed {
		f.t.Fatalf("terminal %s of a failed run removed", address)
	}
}

// failRun starts an issue for the seed bot and makes its agent give up.
func (f *runnerFixture) failRun() (issue, run, address string) {
	f.t.Helper()
	issue = f.assign(seedBot)
	r := f.waitState(issue, "running")
	f.call(http.MethodPost, "/api/agent/fail", f.runToken(r.ID), map[string]string{"body": "빌드 깨짐"}, nil, http.StatusNoContent)
	f.waitState(issue, "failed")
	return issue, r.ID, r.Terminal.String
}

func TestCanceledRunTerminalIsRemoved(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue := f.assign(seedBot)
	run := f.waitState(issue, "running")
	f.mutate("run.cancel", map[string]any{"id": run.ID})
	f.waitState(issue, "canceled")
	f.removed(run.Terminal.String)
}

func TestFailedRunTerminalStaysUntilRetried(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	issue, run, address := f.failRun()
	f.kept(address)

	f.mutate("run.retry", map[string]any{"id": run})
	next := f.waitState(issue, "running")
	f.removed(address)
	if term := f.terminal(next.Terminal.String); !term.Alive || term.Removed {
		t.Fatalf("the new attempt's terminal: %+v", term)
	}
}

func TestFailedRunTerminalIsRemovedWhenTheIssueCloses(t *testing.T) {
	for _, status := range []string{"done", "canceled"} {
		t.Run(status, func(t *testing.T) {
			f := newRunnerFixture(t, "review")
			f.setRepo(gitRepo(t))
			stop := f.startRunner([]string{"claude"}, make(chan finishCall, 1))
			issue, _, address := f.failRun()
			f.kept(address)
			f.mutate("issue.update", map[string]any{"id": issue, "patch": map[string]any{"status": status}})
			f.removed(address)

			// An issue closed while the runner is away is cleaned up once it is back.
			other, _, otherAddress := f.failRun()
			f.kept(otherAddress)
			stop()
			f.mutate("issue.update", map[string]any{"id": other, "patch": map[string]any{"status": status}})
			f.startRunner([]string{"claude"}, make(chan finishCall, 1))
			f.removed(otherAddress)
		})
	}
}
