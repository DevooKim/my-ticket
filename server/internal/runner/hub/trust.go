package hub

import (
	"context"

	"my-ticket/server/internal/mutate"
	"my-ticket/server/internal/runner"
)

// askTrust hands the runner the trust registrations it has not answered
// (SPEC §8.4), each once per connection. Registering again is harmless: a
// repository already trusted is left as it is.
func (h *Hub) askTrust(ctx context.Context, s *session) error {
	requests, err := mutate.PendingTrust(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	for _, r := range requests {
		s.mu.Lock()
		due := !s.trusting[r.Request]
		s.trusting[r.Request] = true
		s.mu.Unlock()
		if !due {
			continue
		}
		if err := s.send(runner.Message{T: runner.TypeTrust, ID: r.Request, Body: r.Path}); err != nil {
			h.Log.WarnContext(ctx, "ask runner to trust repository", "runner", s.runner, "error", err)
		}
	}
	return nil
}

// askBranches asks the runner whether its repositories have their project's
// default branch, for each repository whose last answer was about another
// branch or path (SPEC §8.4). An unanswered question is not sent again on the
// same connection: a runner from before the check ignores it, and the
// settings then show nothing.
func (h *Hub) askBranches(ctx context.Context, s *session) error {
	checks, err := mutate.PendingBranchChecks(ctx, h.conn, s.runner)
	if err != nil {
		return err
	}
	for _, c := range checks {
		key := c.Repo + "\x00" + c.Path + "\x00" + c.Branch
		s.mu.Lock()
		due := !s.branching[key]
		s.branching[key] = true
		s.mu.Unlock()
		if !due {
			continue
		}
		if err := s.send(runner.Message{T: runner.TypeBranch, ID: c.Repo, Body: c.Path, Name: c.Branch}); err != nil {
			h.Log.WarnContext(ctx, "ask runner for default branch", "runner", s.runner, "error", err)
		}
	}
	return nil
}
