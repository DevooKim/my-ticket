package hub

import (
	"context"
	"fmt"

	"my-ticket/server/internal/runner"
)

// screen relays a working run's terminal snapshot to its watchers. Only the
// runner that holds the run may send it, and only while the run is open.
func (h *Hub) screen(ctx context.Context, s *session, msg runner.Message) error {
	var open bool
	err := h.conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE id = ? AND runner_id = ? AND deleted_at IS NULL
		AND state IN ('starting', 'running', 'waiting', 'reviewing'))`, msg.Run, s.runner).Scan(&open)
	if err != nil {
		return fmt.Errorf("read run for screen: %w", err)
	}
	if !open {
		return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: "run not found"})
	}
	if err := h.store.SetScreen(msg.Run, msg.Body); err != nil {
		return s.send(runner.Message{T: runner.TypeError, Run: msg.Run, Error: err.Error()})
	}
	return nil
}
