package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
	"my-ticket/server/internal/db"
)

type fixture struct {
	auth     *Auth
	conn     *sql.DB
	handler  http.Handler
	password string
	clock    time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	hash, err := bcrypt.GenerateFromPassword([]byte("correct"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(t.Context(), conn, string(hash), strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{auth: a, conn: conn, password: "correct", clock: time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)}
	a.now = func() time.Time { return f.clock }
	mux := http.NewServeMux()
	mux.HandleFunc("/api/login", a.Login)
	mux.HandleFunc("/api/private", func(http.ResponseWriter, *http.Request) {})
	f.handler = a.Middleware(mux)
	return f
}

func (f *fixture) login(password string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"password": password})
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, httptest.NewRequest("POST", "/api/login", strings.NewReader(string(body))))
	return w
}

func (f *fixture) get(cookie *http.Cookie) int {
	r := httptest.NewRequest("GET", "/api/private", nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w.Code
}

func (f *fixture) expiry(t *testing.T) time.Time {
	t.Helper()
	var raw string
	if err := f.conn.QueryRow(`SELECT expires_at FROM sessions`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	until, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t.Fatal(err)
	}
	return until
}

func TestSessionOutlivesADayAndSlidesWithUse(t *testing.T) {
	f := newFixture(t)
	w := f.login(f.password)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	cookie := w.Result().Cookies()[0]
	if cookie.Expires.Before(f.clock.Add(SessionLifetime)) {
		t.Fatalf("cookie expires %s before its session", cookie.Expires)
	}
	if got := f.expiry(t); !got.Equal(f.clock.Add(SessionLifetime)) {
		t.Fatalf("expiry %s", got)
	}

	f.clock = f.clock.Add(25 * time.Hour)
	if code := f.get(cookie); code != 200 {
		t.Fatalf("session after 25h: %d", code)
	}
	if got := f.expiry(t); !got.Equal(f.clock.Add(SessionLifetime)) {
		t.Fatalf("use did not extend the session: %s", got)
	}

	// Use within the refresh interval leaves the stored expiry alone.
	extended := f.expiry(t)
	f.clock = f.clock.Add(time.Hour)
	if f.get(cookie) != 200 || !f.expiry(t).Equal(extended) {
		t.Fatalf("expiry rewritten within a day: %s", f.expiry(t))
	}

	// One use per 20 days keeps a session alive well past 30 days after login.
	for range 4 {
		f.clock = f.clock.Add(20 * 24 * time.Hour)
		if code := f.get(cookie); code != 200 {
			t.Fatalf("active session lost at %s: %d", f.clock, code)
		}
	}
}

func TestIdleSessionExpiresAfterThirtyDays(t *testing.T) {
	f := newFixture(t)
	cookie := f.login(f.password).Result().Cookies()[0]
	f.clock = f.clock.Add(SessionLifetime - time.Hour)
	if code := f.get(cookie); code != 200 {
		t.Fatalf("session just inside its lifetime: %d", code)
	}
	f.clock = f.clock.Add(SessionLifetime + time.Minute)
	if code := f.get(cookie); code != 401 {
		t.Fatalf("idle session: %d", code)
	}
}

func TestLoginLimitCountsOnlyFailures(t *testing.T) {
	f := newFixture(t)
	for i := range loginFailures * 3 {
		if code := f.login(f.password).Code; code != 200 {
			t.Fatalf("correct login %d: %d", i, code)
		}
	}
	for i := range loginFailures {
		if code := f.login("wrong").Code; code != 401 {
			t.Fatalf("wrong login %d: %d", i, code)
		}
	}
	if code := f.login("wrong").Code; code != 429 {
		t.Fatalf("wrong login over the limit: %d", code)
	}
	// A correct password does not bypass the limit while it is active.
	if code := f.login(f.password).Code; code != 429 {
		t.Fatalf("correct login over the limit: %d", code)
	}
	f.clock = f.clock.Add(loginWindow + time.Second)
	if code := f.login(f.password).Code; code != 200 {
		t.Fatalf("login after the window: %d", code)
	}
}
