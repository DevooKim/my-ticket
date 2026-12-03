package api

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/version"
)

// Register mounts the health endpoint and returns the API the other groups add to; build is what
// the server reports as its version.
func Register(router chi.Router, build version.Info) huma.API {
	config := huma.DefaultConfig("my-ticket", build.String())
	config.OpenAPIPath = "/api/openapi"
	config.DocsPath = "/api/docs"
	config.SchemasPath = "/api/schemas"

	api := humachi.New(router, config)
	huma.Get(api, "/api/health", func(_ context.Context, _ *struct{}) (*healthResponse, error) {
		response := &healthResponse{}
		response.Body.Status = "ok"
		response.Body.Version = build.Version
		response.Body.Commit = build.Commit
		return response, nil
	}, func(op *huma.Operation) {
		op.OperationID = "get-health"
	})
	return api
}

type healthResponse struct {
	Body struct {
		Status string `json:"status" enum:"ok"`
		// Version and Commit are what the web and runners compare with their own (SPEC §19).
		Version string `json:"version"`
		Commit  string `json:"commit,omitempty"`
	}
}
