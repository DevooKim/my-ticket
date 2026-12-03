package hub

import (
	"context"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"my-ticket/server/internal/mutate"
	"my-ticket/server/internal/runner"
)

// detectWait is how long "detect again" waits for the runner's new list;
// agy asks the network, so it can take a few seconds.
const detectWait = 45 * time.Second

// detectWaiters wakes the requests waiting for a runner's next model report.
type detectWaiters struct {
	mu sync.Mutex
	by map[string][]chan struct{}
}

func (d *detectWaiters) add(runnerID string) chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.by == nil {
		d.by = map[string][]chan struct{}{}
	}
	done := make(chan struct{})
	d.by[runnerID] = append(d.by[runnerID], done)
	return done
}

func (d *detectWaiters) remove(runnerID string, done chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := d.by[runnerID]
	for i, c := range list {
		if c == done {
			d.by[runnerID] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(d.by[runnerID]) == 0 {
		delete(d.by, runnerID)
	}
}

func (d *detectWaiters) wake(runnerID string) {
	d.mu.Lock()
	list := d.by[runnerID]
	delete(d.by, runnerID)
	d.mu.Unlock()
	for _, done := range list {
		close(done)
	}
}

// models stores a runner's list of models per ADE and wakes whoever asked for it.
func (h *Hub) models(ctx context.Context, s *session, msg runner.Message) error {
	defer h.detects.wake(s.runner)
	err := h.service.RunnerModels(ctx, s.runner, msg.Models)
	if mutate.IsRejected(err) {
		// A bad list is the runner's problem, not a reason to drop its connection.
		h.Log.WarnContext(ctx, "runner models rejected", "runner", s.runner, "error", err)
		return nil
	}
	return err
}

type detectModelsInput struct {
	ID string `path:"id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"`
}

func (h *Hub) registerModels(api huma.API) {
	huma.Post(api, "/api/runners/{id}/detect-models", func(ctx context.Context, input *detectModelsInput) (*struct{}, error) {
		if err := h.requireOwner(ctx, input.ID); err != nil {
			return nil, err
		}
		h.mu.Lock()
		s := h.sessions[input.ID]
		h.mu.Unlock()
		if s == nil {
			return nil, huma.Error409Conflict("runner is not connected")
		}
		done := h.detects.add(input.ID)
		defer h.detects.remove(input.ID, done)
		if err := s.send(runner.Message{T: runner.TypeDetect}); err != nil {
			return nil, h.fault(ctx, err)
		}
		select {
		case <-done:
			return nil, nil
		case <-time.After(detectWait):
			return nil, huma.Error504GatewayTimeout("runner did not answer")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}, func(op *huma.Operation) {
		op.OperationID = "detect-runner-models"
		op.DefaultStatus = 204
		op.Errors = []int{403, 404, 409, 504}
	})
}
