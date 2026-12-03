package hub

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"my-ticket/server/internal/adapter"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/runner"
)

const terminalInputWait = 10 * time.Second

type terminalInputRequest struct {
	ID   string `path:"id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"`
	Body adapter.TerminalInput
}

type terminalInputQuery struct {
	id, notice, prior, audit string
	session                  *session
	done                     chan error
	answered                 bool
}

func (h *Hub) registerTerminalInput(api huma.API) {
	huma.Post(api, "/api/notices/{id}/terminal-input", h.terminalInput, func(op *huma.Operation) {
		op.OperationID = "send-terminal-input"
		op.DefaultStatus = 204
		op.Errors = []int{400, 401, 403, 409, 503}
		op.MaxBodyBytes = 4096
	})
}

func (h *Hub) terminalInput(ctx context.Context, input *terminalInputRequest) (*struct{}, error) {
	if !auth.HasSession(ctx) {
		return nil, huma.Error403Forbidden("human session required")
	}
	if !input.Body.Valid() {
		return nil, huma.Error400BadRequest("invalid terminal input")
	}
	var run, terminal, runnerID, prior, person string
	err := h.conn.QueryRowContext(ctx, `SELECT r.id, r.terminal, r.runner_id, COALESCE(n.body, ''), a.name
		FROM notices n JOIN runs r ON r.id = n.run_id JOIN actors a ON a.id = ?
		WHERE n.id = ? AND n.account_id = ? AND n.type = 'question' AND n.in_terminal AND n.resolved_at IS NULL AND n.deleted_at IS NULL
		AND r.state = 'waiting' AND r.deleted_at IS NULL AND r.runner_id IS NOT NULL AND COALESCE(r.terminal, '') <> ''`,
		auth.ActorID(ctx), input.ID, auth.AccountID(ctx)).Scan(&run, &terminal, &runnerID, &prior, &person)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error409Conflict("run is not waiting on a terminal dialog")
	}
	if err != nil {
		return nil, h.fault(ctx, err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, h.fault(ctx, err)
	}
	key := input.Body.Key
	if key == "text" {
		key = fmt.Sprintf("%q", input.Body.Text)
	}
	query := &terminalInputQuery{id: id.String(), notice: input.ID, prior: prior,
		audit: person + " · 터미널 입력: " + key, done: make(chan error, 1)}
	if err := h.reserveTerminalInput(query, runnerID, run); err != nil {
		return nil, err
	}
	defer func() {
		h.mu.Lock()
		delete(h.terminalInputs, run)
		h.mu.Unlock()
	}()
	// Do not queue or retry keys: by the time they arrive the dialog may be gone.
	// Once dispatched, keep awaiting the result even if the browser disconnects.
	deadline := time.Now().Add(terminalInputWait)
	if err := query.session.send(runner.Message{T: runner.TypeTerminalInput, ID: query.id, Run: run,
		Terminal: terminal, Deadline: deadline.UnixMilli(), Input: &input.Body}); err != nil {
		return nil, huma.Error503ServiceUnavailable("runner is not connected")
	}
	select {
	case err := <-query.done:
		return nil, err
	case <-query.session.ctx.Done():
		return nil, huma.Error503ServiceUnavailable("runner is not connected")
	case <-time.After(time.Until(deadline)):
		return nil, huma.Error503ServiceUnavailable("runner did not answer")
	}
}

func (h *Hub) reserveTerminalInput(query *terminalInputQuery, runnerID, run string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.terminalInputs[run] != nil {
		return huma.Error409Conflict("terminal input already in progress")
	}
	s := h.sessions[runnerID]
	if s != nil {
		s.mu.Lock()
		live := s.ready && s.live[run]
		s.mu.Unlock()
		if live {
			query.session = s
			h.terminalInputs[run] = query
			return nil
		}
	}
	return huma.Error503ServiceUnavailable("runner is not connected")
}

func (h *Hub) answerTerminalInput(ctx context.Context, s *session, msg runner.Message) {
	h.mu.Lock()
	query := h.terminalInputs[msg.Run]
	if query == nil || query.id != msg.ID || query.session != s || query.answered {
		h.mu.Unlock()
		return
	}
	query.answered = true
	h.mu.Unlock()
	if msg.Error != "" {
		query.done <- huma.Error409Conflict("terminal refused input")
		return
	}
	if err := h.service.RecordTerminalInput(ctx, msg.Run, query.notice, query.prior, msg.Body, query.audit); err != nil {
		query.done <- h.fault(ctx, err)
		return
	}
	query.done <- nil
}
