package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestSPA(t *testing.T) {
	spa := handler(fstest.MapFS{
		"index.html":    {Data: []byte("<main>inbox</main>")},
		"assets/app.js": {Data: []byte("/* app */")},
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
