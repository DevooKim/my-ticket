package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"my-ticket/server/internal/db"
)

func TestAuthentication(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(context.Background(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	password, err := secret()
	if err != nil {
		t.Fatal(err)
	}
	key, err := secret()
	if err != nil {
		t.Fatal(err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(t.Context(), conn, string(hash), key)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/login", a.Login)
	mux.HandleFunc("/api/logout", a.Logout)
	connected := make(chan struct{})
	mux.HandleFunc("/api/stream", func(_ http.ResponseWriter, r *http.Request) {
		close(connected)
		<-r.Context().Done()
	})
	mux.HandleFunc("/api/tokens", a.Tokens)
	mux.HandleFunc("/api/tokens/", a.Tokens)
	mux.HandleFunc("/api/private", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, ActorID(r.Context())) })
	h := a.Middleware(mux)
	request := func(method, path, body string, cookie *http.Cookie, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// No credential is the owner (personal mode); a bad token is still refused.
	if w := request("GET", "/api/private", "", nil, ""); w.Code != 200 || w.Body.String() != "01938240-6c00-7000-8000-000000000001" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("GET", "/api/private", "", nil, "bad-token"); w.Code != 401 {
		t.Fatal(w.Code)
	}
	foreign := httptest.NewRequest("POST", "/api/private", nil)
	foreign.Header.Set("Origin", "https://other.example")
	if w := httptest.NewRecorder(); func() int { h.ServeHTTP(w, foreign); return w.Code }() != 403 {
		t.Fatal("a write from another origin acted for the owner")
	}
	payload, _ := json.Marshal(map[string]string{"password": password})
	w := request("POST", "/api/login", string(payload), nil, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()[0]
	actor := "01938240-6c00-7000-8000-000000000002"
	w = request("POST", "/api/tokens", `{"actor_id":"`+actor+`"}`, cookie, "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var token map[string]string
	if err = json.Unmarshal(w.Body.Bytes(), &token); err != nil {
		t.Fatal(err)
	}
	w = request("GET", "/api/private", "", nil, token["token"])
	if w.Code != 200 || w.Body.String() != actor {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request("POST", "/api/tokens", `{"actor_id":"`+actor+`"}`, nil, token["token"]); w.Code != 403 {
		t.Fatal(w.Code)
	}
	upgrade := httptest.NewRequest("GET", "/api/private", nil)
	upgrade.AddCookie(cookie)
	upgrade.Header.Set("Upgrade", "websocket")
	upgrade.Header.Set("Origin", "https://other.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, upgrade)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	w = request("GET", "/api/tokens", "", cookie, "")
	if bytes.Contains(w.Body.Bytes(), []byte(token["token"])) {
		t.Fatal("token disclosed in list")
	}
	w = request("DELETE", "/api/tokens/"+token["id"], "", cookie, "")
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w = request("GET", "/api/private", "", nil, token["token"]); w.Code != 401 {
		t.Fatal(w.Code)
	}
	other := request("POST", "/api/login", string(payload), nil, "").Result().Cookies()[0]
	for _, tc := range []struct {
		name, method, origin string
		status               int
	}{
		{"method", "GET", "", 405},
		{"origin", "POST", "https://other.example", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/api/logout", nil)
			r.AddCookie(cookie)
			r.Header.Set("Origin", tc.origin)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || request("GET", "/api/private", "", cookie, "").Code != 200 {
				t.Fatalf("logout returned %d or revoked a valid session", w.Code)
			}
		})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	stream := httptest.NewRequestWithContext(ctx, "GET", "/api/stream", nil)
	stream.AddCookie(cookie)
	stream.Header.Set("Upgrade", "websocket")
	closed := make(chan struct{})
	go func() {
		h.ServeHTTP(httptest.NewRecorder(), stream)
		close(closed)
	}()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal("session stream did not connect")
	}
	for _, session := range []*http.Cookie{cookie, cookie} {
		w = request("POST", "/api/logout", "", session, "")
		cookies := w.Result().Cookies()
		if w.Code != 204 || len(cookies) != 1 || cookies[0].Name != cookie.Name || cookies[0].Path != cookie.Path || cookies[0].MaxAge >= 0 {
			t.Fatalf("logout did not clear the cookie: %d", w.Code)
		}
	}
	if w = request("POST", "/api/logout", "", nil, ""); w.Code != 204 || len(w.Result().Cookies()) != 0 {
		t.Fatalf("logout without a session: %d", w.Code)
	}
	select {
	case <-closed:
		if ctx.Err() != nil {
			t.Fatal("session stream timed out before revocation")
		}
	case <-ctx.Done():
		t.Fatal("session stream survived logout")
	}
	var live int
	if err := conn.QueryRow(`SELECT count(*) FROM sessions WHERE deleted_at IS NULL`).Scan(&live); err != nil || live != 1 || request("GET", "/api/private", "", other, "").Code != 200 {
		t.Fatalf("logout did not revoke only the current session: %d %v", live, err)
	}
	if _, err = conn.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{password, token["token"], cookie.Value} {
		if bytes.Contains(data, []byte(v)) {
			t.Fatal("plaintext secret in database")
		}
	}
	for i := 0; i < loginFailures; i++ {
		if w = request("POST", "/api/login", `{"password":"invalid"}`, nil, ""); w.Code != 401 {
			t.Fatal(w.Code)
		}
	}
	if w = request("POST", "/api/login", string(payload), nil, ""); w.Code != 429 {
		t.Fatal(w.Code)
	}
}
