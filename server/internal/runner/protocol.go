// Package runner is the `mt runner` body: it connects to the server over
// /api/runner/ws, prepares worktrees and drives an execution tool adapter.
package runner

import (
	"regexp"

	"my-ticket/server/internal/brief"
)

// Version is reported to the server on connect.
const Version = "0.1.0"

// Message types on /api/runner/ws (SPEC §8.4).
const (
	// Runner → server.
	TypeHello  = "hello"
	TypePing   = "ping"
	TypeState  = "state"
	TypeExited = "exited"
	// TypeIdle says the agent has sat idle; the server reminds it once, then fails the run.
	TypeIdle = "idle"
	// TypeDelivered confirms that the answer Event reached the terminal.
	TypeDelivered = "delivered"
	// TypeApproved confirms that an approval reached a scope `deploy` bot,
	// with the terminal it is in now.
	TypeApproved = "approved"
	// TypeOutput carries what a finish step printed, for the run history.
	TypeOutput = "output"
	// Server → runner.
	TypePong    = "pong"
	TypeStart   = "start"
	TypeDeliver = "deliver"
	TypeCancel  = "cancel"
	TypeFinish  = "finish"
	// TypeApprove hands an approval to a scope `deploy` bot, which merges by
	// itself; it carries the job in case the terminal must start again.
	TypeApprove = "approve"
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
	// Event is the run event a deliver carries, echoed back in delivered.
	Event string `json:"event,omitempty"`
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
	// Brief is what the runner assembles the first message from.
	Brief brief.Brief `json:"brief"`
	// Resume is set for a rework that continues in the previous attempt's terminal.
	Resume *Resume `json:"resume,omitempty"`
}

// Resume names the previous attempt and the terminal its rework takes over.
type Resume struct {
	Run      string `json:"run"`
	Terminal string `json:"terminal"`
}

var (
	runID    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	issueKey = regexp.MustCompile(`^[A-Z]{2,5}-[1-9][0-9]*$`)
)

// Server values become file and directory names, so they are checked first.
func validJob(job *Job) bool {
	return job != nil && runID.MatchString(job.Run) && issueKey.MatchString(job.Issue) &&
		(job.Resume == nil || (runID.MatchString(job.Resume.Run) && job.Resume.Terminal != ""))
}
