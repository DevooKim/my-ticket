package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/db"
	"my-ticket/server/internal/push"
)

func pushRouter(t *testing.T, cfg push.Config) (*chi.Mux, *push.Service) {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	router := chi.NewRouter()
	router.Use(asFirstAccount)
	service := push.New(conn, cfg, nil)
	RegisterPush(Register(router, testBuild), service)
	return router, service
}

func pushCall(t *testing.T, router http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestPushSubscriptionEndpoints(t *testing.T) {
	cfg := push.Config{Public: "public-key", Private: "private-key"}
	router, _ := pushRouter(t, cfg)
	endpoint := "https://push.example.invalid/secret-endpoint-token"
	sub := map[string]string{"endpoint": endpoint, "p256dh": "p256dh-secret", "auth": "auth-secret"}

	var key struct {
		Enabled   bool   `json:"enabled"`
		PublicKey string `json:"public_key"`
	}
	rec := pushCall(t, router, http.MethodGet, "/api/push", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &key); err != nil || !key.Enabled || key.PublicKey != "public-key" {
		t.Fatalf("GET /api/push: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "private-key") {
		t.Fatal("the private key leaked into a response")
	}

	status := func() (bool, string) {
		rec := pushCall(t, router, http.MethodPost, "/api/push/status", map[string]string{"endpoint": endpoint})
		var out struct {
			Subscribed bool `json:"subscribed"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
		}
		return out.Subscribed, rec.Body.String()
	}
	if on, _ := status(); on {
		t.Fatal("subscribed before subscribing")
	}
	if rec := pushCall(t, router, http.MethodPost, "/api/push/subscribe", sub); rec.Code != http.StatusNoContent {
		t.Fatalf("subscribe: %d %s", rec.Code, rec.Body.String())
	}
	on, body := status()
	if !on {
		t.Fatal("not subscribed after subscribing")
	}
	for _, secret := range []string{endpoint, "p256dh-secret", "auth-secret"} {
		if strings.Contains(body, secret) {
			t.Fatalf("status response carries %q", secret)
		}
	}
	if rec := pushCall(t, router, http.MethodPost, "/api/push/subscribe", map[string]string{"endpoint": "nope", "p256dh": "a", "auth": "b"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid subscription: %d %s", rec.Code, rec.Body.String())
	}
	if rec := pushCall(t, router, http.MethodPost, "/api/push/unsubscribe", map[string]string{"endpoint": endpoint}); rec.Code != http.StatusNoContent {
		t.Fatalf("unsubscribe: %d %s", rec.Code, rec.Body.String())
	}
	if on, _ := status(); on {
		t.Fatal("still subscribed after unsubscribing")
	}
}

func TestPushOffWithoutKeys(t *testing.T) {
	router, _ := pushRouter(t, push.Config{})
	var key struct {
		Enabled   bool   `json:"enabled"`
		PublicKey string `json:"public_key"`
	}
	rec := pushCall(t, router, http.MethodGet, "/api/push", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &key); err != nil || key.Enabled || key.PublicKey != "" {
		t.Fatalf("GET /api/push: %d %s", rec.Code, rec.Body.String())
	}
	sub := map[string]string{"endpoint": "https://push.example.invalid/x", "p256dh": "a", "auth": "b"}
	if rec := pushCall(t, router, http.MethodPost, "/api/push/subscribe", sub); rec.Code != http.StatusConflict {
		t.Fatalf("subscribe without keys: %d %s", rec.Code, rec.Body.String())
	}
}
