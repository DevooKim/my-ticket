// Package adapter defines how a runner drives an execution tool (SPEC §8.5).
// Each tool gets its own subpackage with the same shape.
package adapter

import (
	"context"
	"strings"
)

// Job is one agent session to start in a prepared worktree.
type Job struct {
	Run         string
	Issue       string
	Title       string
	Description string
	ADE         string
	Model       string
	Effort      string
	Attempt     int64
	Worktree    string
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
	// Cancel stops the agent and closes its terminal.
	Cancel(ctx context.Context, terminal string) error
	// Watch reports state changes of run's terminal until ctx ends or the
	// terminal exits. A terminal that is already gone yields Exited at once;
	// Exited is never sent while the tool cannot confirm the terminal is gone.
	Watch(ctx context.Context, run, terminal string) (<-chan Event, error)
}

// FirstMessage is the prompt an agent starts with. It begins with the issue
// key so an ADE never parses it as a flag.
func FirstMessage(job Job) string {
	msg := job.Issue + " " + strings.TrimSpace(job.Title)
	if desc := strings.TrimSpace(job.Description); desc != "" {
		msg += "\n\n" + desc
	}
	return msg
}
