package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/version"
)

// testBuild is made up, so no test depends on the repository's VERSION file.
var testBuild = version.Parse("7.8.9+abc1234")

func TestHealth(t *testing.T) {
	router := chi.NewRouter()
	router.Use(asFirstAccount)
	api := Register(router, testBuild)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", rec.Code)
	}
	var body struct {
		Status  string `json:"status"`
		Version string `json:"version"`
		Commit  string `json:"commit"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Status != "ok" {
		t.Errorf("health body status = %q, want ok", body.Status)
	}
	if body.Version != "7.8.9" || body.Commit != "abc1234" {
		t.Errorf("health version = %q+%q, want 7.8.9+abc1234", body.Version, body.Commit)
	}
	if api.OpenAPI().Info.Version != "7.8.9+abc1234" {
		t.Errorf("OpenAPI version = %q, want the build version", api.OpenAPI().Info.Version)
	}
	if api.OpenAPI().Paths["/api/health"].Get.OperationID != "get-health" {
		t.Error("health operation missing from OpenAPI")
	}
}
