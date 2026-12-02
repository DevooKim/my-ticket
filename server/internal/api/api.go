package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
)

func Register(router chi.Router) huma.API {
	config := huma.DefaultConfig("my-ticket", "0.1.0")
	config.OpenAPIPath = "/api/openapi"
	config.DocsPath = "/api/docs"
	config.SchemasPath = "/api/schemas"

	api := humachi.New(router, config)
	huma.Get(api, "/api/health", func(_ context.Context, _ *struct{}) (*healthResponse, error) {
		response := &healthResponse{}
		response.Body.Status = "ok"
		return response, nil
	}, func(op *huma.Operation) {
		op.OperationID = "get-health"
	})
	return api
}

type healthResponse struct {
	Body struct {
		Status string `json:"status" enum:"ok"`
	}
}
