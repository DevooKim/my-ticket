// Package runner is the `mt runner` body: it connects to the server over
// /api/runner/ws, prepares worktrees and drives an execution tool adapter.
package runner

import "regexp"

// Version is reported to the server on connect.
const Version = "0.1.0"

// Message types on /api/runner/ws (SPEC §8.4).
const (
	// Runner → server.
	TypeHello  = "hello"
	TypePing   = "ping"
	TypeState  = "state"
	TypeExited = "exited"
	// Server → runner.
	TypePong    = "pong"
	TypeStart   = "start"
	TypeDeliver = "deliver"
	TypeCancel  = "cancel"
	TypeFinish  = "finish"
	// Either way: a problem that does not change a run's state.
	TypeError = "error"
)

// Message is one WebSocket frame in either direction. Only the fields that
// belong to its type are set.
type Message struct {
	T        string     `json:"t"`
	Name     string     `json:"name,omitempty"`
	Tool     string     `json:"tool,omitempty"`
	ADEs     []string   `json:"ades,omitempty"`
	Version  string     `json:"version,omitempty"`
	Runs     []LocalRun `json:"runs,omitempty"`
	Run      string     `json:"run,omitempty"`
	Job      *Job       `json:"job,omitempty"`
	Token    string     `json:"token,omitempty"`
	Body     string     `json:"body,omitempty"`
	State    string     `json:"state,omitempty"`
	Terminal string     `json:"terminal,omitempty"`
	Error    string     `json:"error,omitempty"`
}

// LocalRun is a run the runner still holds, sent in hello to reconcile.
type LocalRun struct {
	Run      string `json:"run"`
	Terminal string `json:"terminal,omitempty"`
}

// Job describes a run the server hands to the runner.
type Job struct {
	Run         string `json:"run"`
	Issue       string `json:"issue"`
	Title       string `json:"title"`
	Description string `json:"description"`
	ADE         string `json:"ade"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Attempt     int64  `json:"attempt"`
	Branch      string `json:"branch"`
	BaseBranch  string `json:"base_branch"`
	Repo        string `json:"repo"`
}

var (
	runID    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	issueKey = regexp.MustCompile(`^[A-Z]{2,5}-[1-9][0-9]*$`)
)

// Server values become file and directory names, so they are checked first.
func validJob(job *Job) bool {
	return job != nil && runID.MatchString(job.Run) && issueKey.MatchString(job.Issue)
}
