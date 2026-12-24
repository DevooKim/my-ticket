package runner

import (
	"path/filepath"
	"slices"

	"my-ticket/server/internal/ade"
	"my-ticket/server/internal/trust"
)

// trust registers a repository as trusted in this machine's ADEs and
// answers with each ADE's outcome (SPEC §8.4).
func (s *session) trust(msg Message) {
	r := s.r
	if msg.ID == "" || !filepath.IsAbs(msg.Body) {
		r.Log.Warn("ignore invalid trust request")
		return
	}
	r.trusting.Lock()
	results := trust.Register(s.ctx, r.Trust, r.ADEs, msg.Body)
	r.trusting.Unlock()
	if results == nil {
		results = []trust.Result{}
	}
	r.Log.Info("trust registered", "path", msg.Body, "results", results)
	s.report(Message{T: TypeTrusted, ID: msg.ID, Trust: results})
}

// checkBranch tells the server whether a repository has the project's
// default branch, so the settings say so before a run fails on it.
func (s *session) checkBranch(msg Message) {
	if msg.ID == "" || msg.Name == "" || !filepath.IsAbs(msg.Body) {
		s.r.Log.Warn("ignore invalid branch check")
		return
	}
	state := "missing"
	if HasBranch(s.ctx, msg.Body, msg.Name) {
		state = "found"
	}
	s.report(Message{T: TypeBranch, ID: msg.ID, Body: msg.Body, Name: msg.Name, State: state})
}

// trustRun trusts the run's repository in the ADE about to start. Naming the
// repository for bots was the decision; this covers an ADE installed after
// it, or settings that lost the entry. The folder returned is for agy, which
// takes its trust on the command line and saves nothing.
func (s *session) trustRun(job Job, worktree string) string {
	r := s.r
	if job.ADE == "agy" {
		if !ade.TakesSettings(s.ctx, r.Commands[job.ADE], r.Env) {
			return ""
		}
		return worktree
	}
	r.trusting.Lock()
	defer r.trusting.Unlock()
	results := trust.Register(s.ctx, r.Trust, []string{job.ADE}, job.Repo)
	if slices.ContainsFunc(results, func(t trust.Result) bool { return t.Result != trust.Trusted }) {
		r.Log.Info("trust checked before the run", "run", job.Run, "results", results)
	}
	return ""
}
