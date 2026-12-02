package hub

import (
	"context"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"my-ticket/server/internal/runner"
)

// remoteWait is how long a runner has to read a repository's origin.
const remoteWait = 5 * time.Second

// Origin asks a connected runner which GitHub repository the origin of the
// repository at path points at. It returns "" when the runner has none, and
// an error when the runner is not connected or does not answer. Nothing is
// stored: the settings screen only suggests the value (SPEC §8.8).
func (h *Hub) Origin(ctx context.Context, runnerID, path string) (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	reply := make(chan string, 1)
	h.mu.Lock()
	s := h.sessions[runnerID]
	if s != nil {
		h.remotes[id.String()] = remoteQuery{runner: runnerID, reply: reply}
	}
	h.mu.Unlock()
	if s == nil {
		return "", errors.New("runner is not connected")
	}
	defer func() {
		h.mu.Lock()
		delete(h.remotes, id.String())
		h.mu.Unlock()
	}()
	if err := s.send(runner.Message{T: runner.TypeRemote, ID: id.String(), Body: path}); err != nil {
		return "", err
	}
	select {
	case repo := <-reply:
		return repo, nil
	case <-time.After(remoteWait):
		return "", errors.New("runner did not answer")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

type remoteQuery struct {
	runner string
	reply  chan string
}

// answerRemote hands a runner's answer to the request waiting for it.
func (h *Hub) answerRemote(s *session, msg runner.Message) {
	h.mu.Lock()
	query, ok := h.remotes[msg.ID]
	h.mu.Unlock()
	if !ok || query.runner != s.runner {
		return
	}
	select {
	case query.reply <- msg.Body:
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
		rows, err := h.conn.QueryContext(ctx, `SELECT runner_id, path FROM project_repos WHERE project_id = ? AND deleted_at IS NULL ORDER BY runner_id`, input.ID)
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
		op.Errors = []int{403}
	})
}
