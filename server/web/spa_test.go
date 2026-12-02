package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPA(t *testing.T) {
	spa := handler(fstest.MapFS{
		"index.html":           {Data: []byte("<main>inbox</main>")},
		"assets/app.js":        {Data: []byte("/* app */")},
		"sw.js":                {Data: []byte("/* sw */")},
		"manifest.webmanifest": {Data: []byte("{}")},
	})
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{http.MethodGet, "/", 200, "<main>inbox</main>"},
		{http.MethodGet, "/inbox", 200, "<main>inbox</main>"},
		{http.MethodHead, "/inbox", 200, ""},
		{http.MethodGet, "/assets/app.js", 200, "/* app */"},
		{http.MethodGet, "/assets/missing.js", 404, "404 page not found\n"},
		{http.MethodGet, "/api", 404, "404 page not found\n"},
		{http.MethodGet, "/api/missing", 404, "404 page not found\n"},
		{http.MethodPost, "/inbox", 405, "Method Not Allowed\n"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			spa.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
			if rec.Code != tc.status || rec.Body.String() != tc.body {
				t.Errorf("got %d %q, want %d %q", rec.Code, rec.Body.String(), tc.status, tc.body)
			}
		})
	}
}

func TestSPAHeaders(t *testing.T) {
	spa := handler(fstest.MapFS{
		"index.html":           {Data: []byte("<main>inbox</main>")},
		"assets/app-abc123.js": {Data: []byte("/* app */")},
		"sw.js":                {Data: []byte("/* sw */")},
		"manifest.webmanifest": {Data: []byte("{}")},
	})
	for _, tc := range []struct{ path, cache, contentType string }{
		{"/", "no-cache", "text/html"},
		{"/issues", "no-cache", "text/html"},
		{"/sw.js", "no-cache", "text/javascript"},
		{"/manifest.webmanifest", "no-cache", "application/manifest+json"},
		{"/assets/app-abc123.js", "public, max-age=31536000, immutable", "text/javascript"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			spa.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if got := rec.Header().Get("Cache-Control"); got != tc.cache {
				t.Errorf("Cache-Control = %q, want %q", got, tc.cache)
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, tc.contentType) {
				t.Errorf("Content-Type = %q, want prefix %q", got, tc.contentType)
			}
		})
	}
	rec := httptest.NewRecorder()
	spa.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
	if got := rec.Header().Get("Cache-Control"); strings.Contains(got, "immutable") {
		t.Errorf("a missing asset must not be cached for good, got %q", got)
	}
}
