package hub

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/coder/websocket"
	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"my-ticket/server/internal/access"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/mutate"
)

type createRunnerInput struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
	}
}

type createdRunner struct {
	Status int
	Body   struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Token string `json:"token"`
	}
}

type runnerIDInput struct {
	ID string `path:"id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"`
}

type runnerSelf struct {
	Body struct {
		ID         string  `json:"id"`
		Name       string  `json:"name"`
		Tool       string  `json:"tool"`
		ADEs       string  `json:"ades"`
		Version    string  `json:"version"`
		LastSeenAt *string `json:"last_seen_at"`
		Connected  bool    `json:"connected"`
	}
}

// Register mounts the runner socket and the runner token endpoints.
func Register(router chi.Router, api huma.API, h *Hub) {
	router.Get("/api/runner/ws", h.ServeWS)
	h.registerOrigin(api)
	h.registerDirectories(api)
	h.registerTerminalInput(api)
	h.registerModels(api)
	huma.Post(api, "/api/runners", func(ctx context.Context, input *createRunnerInput) (*createdRunner, error) {
		if err := h.requireHuman(ctx); err != nil {
			return nil, err
		}
		token, err := auth.NewSecret()
		if err != nil {
			return nil, h.fault(ctx, err)
		}
		id, err := uuid.NewV7()
		if err != nil {
			return nil, h.fault(ctx, err)
		}
		name := strings.TrimSpace(input.Body.Name)
		if name == "" {
			return nil, huma.Error400BadRequest("name is required")
		}
		if err := h.service.CreateRunner(ctx, id.String(), name, auth.AccountID(ctx), h.hash(token)); err != nil {
			return nil, h.fault(ctx, err)
		}
		out := &createdRunner{Status: 201}
		out.Body.ID, out.Body.Name, out.Body.Token = id.String(), name, token
		return out, nil
	}, func(op *huma.Operation) {
		op.OperationID = "create-runner"
		op.DefaultStatus = 201
		op.Errors = []int{400, 403}
	})
	huma.Delete(api, "/api/runners/{id}", func(ctx context.Context, input *runnerIDInput) (*struct{}, error) {
		if err := h.requireOwner(ctx, input.ID); err != nil {
			return nil, err
		}
		err := h.service.DeleteRunner(ctx, input.ID)
		if mutate.IsRejected(err) {
			return nil, huma.Error404NotFound("runner not found")
		}
		if err != nil {
			return nil, h.fault(ctx, err)
		}
		h.mu.Lock()
		if s := h.sessions[input.ID]; s != nil {
			_ = s.ws.Close(websocket.StatusPolicyViolation, "runner deleted")
		}
		h.mu.Unlock()
		return nil, nil
	}, func(op *huma.Operation) {
		op.OperationID = "delete-runner"
		op.DefaultStatus = 204
		op.Errors = []int{403, 404}
	})
	huma.Get(api, "/api/runner", func(ctx context.Context, _ *struct{}) (*runnerSelf, error) {
		id := auth.RunnerID(ctx)
		if id == "" {
			return nil, huma.Error401Unauthorized("runner token required")
		}
		out := &runnerSelf{}
		var seen sql.NullString
		err := h.conn.QueryRowContext(ctx, `SELECT id, name, tool, ades, version, last_seen_at FROM runners WHERE id = ? AND deleted_at IS NULL`, id).
			Scan(&out.Body.ID, &out.Body.Name, &out.Body.Tool, &out.Body.ADEs, &out.Body.Version, &seen)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, huma.Error401Unauthorized("runner token required")
		}
		if err != nil {
			return nil, h.fault(ctx, err)
		}
		if seen.Valid {
			out.Body.LastSeenAt = &seen.String
		}
		h.mu.Lock()
		out.Body.Connected = h.sessions[id] != nil
		h.mu.Unlock()
		return out, nil
	}, func(op *huma.Operation) {
		op.OperationID = "get-runner-self"
		op.Errors = []int{401}
	})
}

// requireHuman lets only a person, with a session or the person's own token,
// manage runners (SPEC §13.2). Bots and run tokens never do.
func (h *Hub) requireHuman(ctx context.Context) error {
	actor := auth.ActorID(ctx)
	var kind string
	err := h.conn.QueryRowContext(ctx, `SELECT kind FROM actors WHERE id = ? AND deleted_at IS NULL`, actor).Scan(&kind)
	if err != nil || kind != "human" || auth.RunID(ctx) != "" || !access.IsPerson(actor, auth.AccountID(ctx)) {
		return huma.Error403Forbidden("only the human can manage runners")
	}
	return nil
}

// requireOwner is requireHuman for one runner of the account's. Another
// account's runner is "not found", like one that does not exist.
func (h *Hub) requireOwner(ctx context.Context, runner string) error {
	if err := h.requireHuman(ctx); err != nil {
		return err
	}
	mine, err := access.OwnsRunner(ctx, h.conn, auth.AccountID(ctx), runner)
	if err != nil {
		return h.fault(ctx, err)
	}
	if !mine {
		return huma.Error404NotFound("runner not found")
	}
	return nil
}

func (h *Hub) fault(ctx context.Context, err error) error {
	h.Log.ErrorContext(ctx, "runner API", "error", err)
	return huma.Error500InternalServerError("runner request failed")
}
