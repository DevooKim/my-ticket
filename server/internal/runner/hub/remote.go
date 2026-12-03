package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"my-ticket/server/internal/access"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/runner"
)

// remoteWait is how long a runner has to answer a settings query.
const remoteWait = 5 * time.Second

// Origin asks a connected runner which GitHub repository the origin of the
// repository at path points at. It returns "" when the runner has none, and
// an error when the runner is not connected or does not answer. Nothing is
// stored: the settings screen only suggests the value (SPEC §8.8).
func (h *Hub) Origin(ctx context.Context, runnerID, path string) (string, error) {
	msg, err := h.askRunner(ctx, runnerID, runner.Message{T: runner.TypeRemote, Body: path})
	return msg.Body, err
}

func (h *Hub) askRunner(ctx context.Context, runnerID string, msg runner.Message) (runner.Message, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return runner.Message{}, h.fault(ctx, fmt.Errorf("generate runner query ID: %w", err))
	}
	msg.ID = id.String()
	reply := make(chan runner.Message, 1)
	h.mu.Lock()
	s := h.sessions[runnerID]
	if s != nil {
		h.remotes[msg.ID] = remoteQuery{session: s, kind: msg.T, reply: reply}
	}
	h.mu.Unlock()
	if s == nil {
		return runner.Message{}, huma.Error503ServiceUnavailable("runner is not connected")
	}
	defer func() {
		h.mu.Lock()
		delete(h.remotes, msg.ID)
		h.mu.Unlock()
	}()
	if err := s.send(msg); err != nil {
		return runner.Message{}, huma.Error503ServiceUnavailable("runner is not connected")
	}
	select {
	case answer := <-reply:
		return answer, nil
	case <-s.ctx.Done():
		return runner.Message{}, huma.Error503ServiceUnavailable("runner is not connected")
	case <-time.After(remoteWait):
		return runner.Message{}, huma.Error504GatewayTimeout("runner did not answer")
	case <-ctx.Done():
		return runner.Message{}, ctx.Err()
	}
}

type remoteQuery struct {
	session *session
	kind    string
	reply   chan runner.Message
}

// answerRemote hands a runner's answer to the request waiting for it.
func (h *Hub) answerRemote(s *session, msg runner.Message) {
	h.mu.Lock()
	query, ok := h.remotes[msg.ID]
	h.mu.Unlock()
	if !ok || query.session != s || query.kind != msg.T {
		return
	}
	select {
	case query.reply <- msg:
	default:
	}
}

type projectOriginInput struct {
	ID string `path:"id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"`
}

type projectOrigin struct {
	Body struct {
		// Repo is `owner/name`, or empty when no connected runner has a
		// GitHub origin for the project.
		Repo string `json:"repo"`
	}
}

func (h *Hub) registerOrigin(api huma.API) {
	huma.Get(api, "/api/projects/{id}/github-origin", func(ctx context.Context, input *projectOriginInput) (*projectOrigin, error) {
		if err := h.requireHuman(ctx); err != nil {
			return nil, err
		}
		// The project's owner asks only their own runners (SPEC §13.3).
		account := auth.AccountID(ctx)
		role, err := access.ProjectRole(ctx, h.conn, account, input.ID)
		if err != nil {
			return nil, h.fault(ctx, err)
		}
		if !role.Owns() {
			return nil, huma.Error404NotFound("project not found")
		}
		rows, err := h.conn.QueryContext(ctx, `SELECT runner_id, path FROM project_repos WHERE project_id = ? AND deleted_at IS NULL
			AND runner_id IN (`+access.OwnRunners+`) ORDER BY runner_id`, input.ID, account)
		if err != nil {
			return nil, h.fault(ctx, err)
		}
		type repo struct{ runner, path string }
		var repos []repo
		for rows.Next() {
			var r repo
			if err := rows.Scan(&r.runner, &r.path); err != nil {
				rows.Close()
				return nil, h.fault(ctx, err)
			}
			repos = append(repos, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, h.fault(ctx, err)
		}
		out := &projectOrigin{}
		for _, r := range repos {
			name, err := h.Origin(ctx, r.runner, r.path)
			if err != nil {
				continue
			}
			if name != "" {
				out.Body.Repo = name
				break
			}
		}
		return out, nil
	}, func(op *huma.Operation) {
		op.OperationID = "get-project-github-origin"
		op.Errors = []int{403, 404}
	})
}
