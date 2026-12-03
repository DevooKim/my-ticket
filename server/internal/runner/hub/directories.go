package hub

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/runner"
)

type directoriesInput struct {
	ID   string `path:"id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"`
	Path string `query:"path" maxLength:"4096" doc:"Absolute path on the runner; omit for its home folder."`
}

type directoriesOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         runner.DirectoryListing
}

func (h *Hub) registerDirectories(api huma.API) {
	huma.Get(api, "/api/runners/{id}/directories", func(ctx context.Context, input *directoriesInput) (*directoriesOutput, error) {
		if auth.ActorID(ctx) == "" || auth.RunID(ctx) != "" {
			return nil, huma.Error403Forbidden("human login required")
		}
		if err := h.requireOwner(ctx, input.ID); err != nil {
			return nil, err
		}
		msg, err := h.askRunner(ctx, input.ID, runner.Message{T: runner.TypeDirectories, Body: input.Path})
		if err != nil {
			return nil, err
		}
		if msg.Error == runner.DirectoryPermissionRequired {
			return nil, huma.NewError(http.StatusLocked, runner.DirectoryPermissionRequired)
		}
		if msg.Error != "" {
			return nil, huma.Error400BadRequest("folder unavailable")
		}
		if msg.Directories == nil {
			return nil, huma.Error502BadGateway("runner did not return folders")
		}
		return &directoriesOutput{CacheControl: "no-store", Body: *msg.Directories}, nil
	}, func(op *huma.Operation) {
		op.OperationID = "list-runner-directories"
		op.Errors = []int{400, 401, 403, 404, 423, 502, 503, 504}
	})
}
