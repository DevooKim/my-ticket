package api

import (
	"context"
	"log/slog"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

type changeQuery struct {
	Since int64 `query:"since" minimum:"0"`
	Limit int   `query:"limit" default:"500" minimum:"1" maximum:"500"`
}

type mutationBatch struct {
	Body struct {
		Mutations []mutate.Request `json:"mutations" minItems:"1" maxItems:"100"`
	}
}

type mutationResponse struct {
	Body struct {
		Results []mutate.Result `json:"results"`
	}
}

func RegisterSync(router chi.Router, api huma.API, store *mtsync.Store) {
	service := mutate.New(store)
	huma.Get(api, "/api/sync/bootstrap", func(ctx context.Context, _ *struct{}) (*struct{ Body mtsync.Snapshot }, error) {
		snapshot, err := store.Bootstrap(ctx)
		if err != nil {
			return nil, syncError(ctx, err)
		}
		return &struct{ Body mtsync.Snapshot }{Body: snapshot}, nil
	}, func(op *huma.Operation) { op.OperationID = "get-sync-bootstrap" })
	huma.Get(api, "/api/sync/changes", func(ctx context.Context, input *changeQuery) (*struct{ Body mtsync.Page }, error) {
		page, err := store.Changes(ctx, input.Since, input.Limit)
		if err != nil {
			return nil, syncError(ctx, err)
		}
		return &struct{ Body mtsync.Page }{Body: page}, nil
	}, func(op *huma.Operation) { op.OperationID = "get-sync-changes" })
	huma.Post(api, "/api/mutations", func(ctx context.Context, input *mutationBatch) (*mutationResponse, error) {
		response := &mutationResponse{}
		response.Body.Results = make([]mutate.Result, 0, len(input.Body.Mutations))
		for _, request := range input.Body.Mutations {
			result, err := service.Apply(ctx, request)
			if err != nil {
				return nil, syncError(ctx, err)
			}
			response.Body.Results = append(response.Body.Results, result)
		}
		return response, nil
	}, func(op *huma.Operation) { op.OperationID = "post-mutations" })
	router.Get("/api/sync/ws", store.ServeWS)
}

func syncError(ctx context.Context, err error) error {
	slog.ErrorContext(ctx, "sync API", "error", err)
	return huma.Error500InternalServerError("sync request failed")
}
