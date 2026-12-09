package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

func TestSyncAuthentication(t *testing.T) {
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	password := rand.Text()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(t.Context(), conn, string(hash), rand.Text()+rand.Text())
	if err != nil {
		t.Fatal(err)
	}
	router, _, _ := newRouter(conn, nil, a, t.TempDir(), testBuild)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/sync/bootstrap"},
		{http.MethodGet, "/api/sync/changes?since=0"},
		{http.MethodGet, "/api/sync/ws?since=0"},
		{http.MethodPost, "/api/mutations"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer not-a-token")
			if strings.Contains(tc.path, "/ws?") {
				req.Header.Set("Upgrade", "websocket")
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("unauthenticated %s: %d", tc.path, rec.Code)
			}
		})
	}
	call := func(method, path string, body any, cookie *http.Cookie, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: got %d, want %d", method, path, rec.Code, status)
		}
		return rec
	}
	cookies := call(http.MethodPost, "/api/login", map[string]string{"password": password}, nil, "", http.StatusOK).Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing login cookie")
	}
	call(http.MethodGet, "/api/sync/bootstrap", nil, cookies[0], "", http.StatusOK)
	bot := "01938240-6c00-7000-8000-000000000002"
	issued := call(http.MethodPost, "/api/tokens", map[string]string{"actor_id": bot}, cookies[0], "", http.StatusCreated)
	var token struct{ Token string }
	if err := json.Unmarshal(issued.Body.Bytes(), &token); err != nil || token.Token == "" {
		t.Fatal("missing bot token")
	}
	newID := func() string {
		t.Helper()
		id, err := uuid.NewV7()
		if err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	projectID, issueID := newID(), newID()
	// Projects are the person's (their commands run on the runner); the bot files the issue.
	call(http.MethodPost, "/api/mutations", map[string]any{"mutations": []map[string]any{
		{"id": newID(), "name": "project.create", "args": map[string]string{"id": projectID, "name": "Fake", "key": "TEST", "color": "blue"}},
	}}, cookies[0], "", http.StatusOK)
	res := call(http.MethodPost, "/api/mutations", map[string]any{"mutations": []map[string]any{
		{"id": newID(), "name": "issue.create", "args": map[string]string{"id": issueID, "title": "Fake", "project_id": projectID}},
	}}, nil, token.Token, http.StatusOK)
	var results struct{ Results []mutate.Result }
	if err := json.Unmarshal(res.Body.Bytes(), &results); err != nil || len(results.Results) != 1 || !results.Results[0].OK {
		t.Fatalf("authorized mutations failed: %+v, %v", results, err)
	}
	row, err := db.New(conn).GetIssue(t.Context(), issueID)
	if err != nil || row.CreatedBy != bot || row.ReviewerID != mutate.SeedActorID {
		t.Fatalf("mutation did not use bot actor: %+v, %v", row, err)
	}
	// The first changes are the seeded orchestrator (migration 00010), the seed bots' owner (00020) and the
	// settings rows by id (00021). project.create writes the project and its owner row.
	changes := call(http.MethodGet, "/api/sync/changes?since=7", nil, nil, token.Token, http.StatusOK)
	var page mtsync.Page
	if err := json.Unmarshal(changes.Body.Bytes(), &page); err != nil || len(page.Changes) != 4 || page.Changes[3].ActorID == nil || *page.Changes[3].ActorID != bot {
		t.Fatalf("authenticated change log: %+v, %v", page, err)
	}

	srv := httptest.NewServer(router)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	headers := make(http.Header)
	headers.Add("Cookie", cookies[0].Name+"="+cookies[0].Value)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/sync/ws?since=7", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	var message struct{ Seq int64 }
	if err := wsjson.Read(ctx, ws, &message); err != nil || message.Seq != page.Changes[0].Seq {
		t.Fatalf("authorized WebSocket catch-up: %+v, %v", message, err)
	}
}
