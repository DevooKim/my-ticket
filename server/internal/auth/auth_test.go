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
	a, err := New(conn, string(hash), key)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/login", a.Login)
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
	if w := request("GET", "/api/private", "", nil, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	payload, _ := json.Marshal(map[string]string{"password": password})
	w := request("POST", "/api/login", string(payload), nil, "")
	if w.Code != 204 {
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
	for i := 0; i < 4; i++ {
		request("POST", "/api/login", `{"password":"invalid"}`, nil, "")
	}
	if w = request("POST", "/api/login", string(payload), nil, ""); w.Code != 429 {
		t.Fatal(w.Code)
	}
}
