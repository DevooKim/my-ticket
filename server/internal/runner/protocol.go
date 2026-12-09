// Package runner is the `mt runner` body: it connects to the server over
// /api/runner/ws, prepares worktrees and drives an execution tool adapter.
package runner

import (
	"regexp"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/ade"
	"my-ticket/server/internal/brief"
	"my-ticket/server/internal/trust"
)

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
	// TypeScreen carries the newest terminal snapshot of a working run in
	// Body. The server only relays it to watchers (SPEC §8.4); an empty Body
	// clears it. A server from before it answers "unknown message type".
	TypeScreen = "screen"
	// TypePR reports the pull request opened or found for a run (SPEC §8.8);
	// Body is the line for the run history.
	TypePR = "pr"
	// TypePRStatus reports where a followed pull request stands on GitHub:
	// its state and its checks (SPEC §8.8).
	TypePRStatus = "pr_status"
	// TypeModels reports the models each ADE can run on this machine
	// (Models). It follows hello and every TypeDetect.
	TypeModels = "models"
	// TypeRemoved confirms that the terminals of an ended run are gone.
	TypeRemoved = "removed"
	// TypeCleaned answers TypeCleanup: the worktree and branch are gone, or
	// stay for the reason in Body, which goes into the run history.
	TypeCleaned = "cleaned"
	// Server → runner.
	TypePong    = "pong"
	TypeStart   = "start"
	TypeDeliver = "deliver"
	TypeCancel  = "cancel"
	TypeFinish  = "finish"
	// TypeDetect asks the runner to look for models again and report them.
	TypeDetect = "detect"
	// TypeApprove hands an approval to a scope `deploy` bot, which merges by
	// itself; it carries the job in case the terminal must start again.
	TypeApprove = "approve"
	// TypeOpenPR asks the runner to push a run's branch and open its pull
	// request (or, for a scope `deploy` bot, to find it). Body is the run's
	// summary, which becomes the pull request text.
	TypeOpenPR = "open_pr"
	// TypeRemove asks the runner to remove the ended terminals of a canceled
	// or failed run (Run, of issue Issue) once nobody needs to read them; the
	// runner answers with TypeRemoved.
	TypeRemove = "remove"
	// TypeCleanup asks again for the worktree and branch cleanup that failed
	// after a succeeded run's merge (Job: repository and branch). A runner
	// from before it ignores it, so TypeRemove stays about terminals.
	TypeCleanup = "cleanup"
	// TypeCleanupClosed asks for the worktree of a canceled or failed run
	// once its issue is closed; the branch goes only if it is merged. It is
	// a type of its own because a runner from before 0.4.0 would take a
	// TypeCleanup for it and delete the unmerged branch.
	TypeCleanupClosed = "cleanup_closed"
	// TypeWatchPRs tells the runner which open pull requests to check, a
	// whole list each time. Empty means none, so the runner makes no gh calls.
	TypeWatchPRs = "watch_prs"
	// Either way: a problem that does not change a run's state.
	TypeError = "error"
	// TypeRemote asks which GitHub repository a path's origin points at
	// (Body is the path), and answers with it (Body is `owner/name`, or empty).
	TypeRemote = "remote"
	// TypeDirectories asks for folders at Body (empty means home).
	TypeDirectories = "directories"
	// TypeTerminalInput sends one human input and returns its result (Body or Error).
	TypeTerminalInput = "terminal_input"
	// TypeTrust asks the runner to register a repository as trusted in its
	// ADEs (Body is the path, ID the request); the runner answers with
	// TypeTrusted, the same ID and Trust.
	TypeTrust   = "trust"
	TypeTrusted = "trusted"
	// TypeBranch asks whether the repository at Body has the branch Name, the
	// project's default branch (ID is the repository row), and answers with
	// the same ID, Body and Name and State `found` or `missing` (SPEC §8.4).
	TypeBranch = "branch"
)

// EventApproval marks an error about an approval the terminal refused.
const EventApproval = "approval"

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
	Issue    string     `json:"issue,omitempty"`
	Job      *Job       `json:"job,omitempty"`
	Token    string     `json:"token,omitempty"`
	Body     string     `json:"body,omitempty"`
	State    string     `json:"state,omitempty"`
	Terminal string     `json:"terminal,omitempty"`
	Error    string     `json:"error,omitempty"`
	// Event is the run event a deliver carries, echoed back in delivered, or
	// in an error when the terminal refused it (EventApproval for an approval).
	Event string `json:"event,omitempty"`
	// ID pairs a runner query with its answer.
	ID          string            `json:"id,omitempty"`
	Directories *DirectoryListing `json:"directories,omitempty"`
	// Input and Deadline (Unix milliseconds) are set on a terminal input request.
	Input    *adapter.TerminalInput `json:"input,omitempty"`
	Deadline int64                  `json:"deadline,omitempty"`
	// PR is set on a pr report.
	PR *PullRequest `json:"pr,omitempty"`
	// PRs is the list of a watch_prs message.
	PRs []WatchedPR `json:"prs,omitempty"`
	// Models is the list of a models message, one entry per ADE.
	Models []ade.Catalog `json:"models,omitempty"`
	// Trust is each ADE's outcome in a trusted message.
	Trust []trust.Result `json:"trust,omitempty"`
}

// WatchedPR is an open pull request the runner checks on GitHub.
type WatchedPR struct {
	Run    string `json:"run"`
	Repo   string `json:"repo"`
	Number int64  `json:"number"`
}

// PullRequest is a pull request as it is reported to the server.
type PullRequest struct {
	Number int64  `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state"`
	// Checks is one of the github.Checks* words, or empty when not read.
	Checks string `json:"checks,omitempty"`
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
	Mode        string `json:"mode,omitempty"`
	Attempt     int64  `json:"attempt"`
	Branch      string `json:"branch"`
	BaseBranch  string `json:"base_branch"`
	Repo        string `json:"repo"`
	// Brief is what the runner assembles the first message from.
	Brief brief.Brief `json:"brief"`
	// PR is the pull request a finish step merges (SPEC §8.8).
	PR *PullRequest `json:"pr,omitempty"`
	// MergeMethod is the project's `merge` or `squash`.
	MergeMethod string `json:"merge_method,omitempty"`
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
