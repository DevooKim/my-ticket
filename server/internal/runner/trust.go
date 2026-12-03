package runner

import (
	"path/filepath"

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
