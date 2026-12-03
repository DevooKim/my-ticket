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
