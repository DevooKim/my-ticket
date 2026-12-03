package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/go-chi/chi/v5"

	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

// The web client cannot see protocol pings, so an idle socket must carry an app-level message.
func TestWebSocketPingsWhenIdleAndStillDeliversChanges(t *testing.T) {
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	router := chi.NewRouter()
	router.Use(asFirstAccount)
	store := mtsync.New(conn)
	store.SetPingInterval(20 * time.Millisecond)
	RegisterSync(router, Register(router, testBuild), store, mutate.New(store))
	srv := httptest.NewServer(router)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var latest int64
	if err := conn.QueryRowContext(ctx, `SELECT max(seq) FROM changes`).Scan(&latest); err != nil {
		t.Fatal(err)
	}
	ws, _, err := websocket.Dial(ctx, fmt.Sprintf("ws%s/api/sync/ws?since=%d", strings.TrimPrefix(srv.URL, "http"), latest), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()

	type message struct {
		Type string `json:"t"`
		Seq  int64  `json:"seq"`
	}
	pings := 0
	for pings < 3 {
		var m message
		if err := wsjson.Read(ctx, ws, &m); err != nil {
			t.Fatalf("after %d pings: %v", pings, err)
		}
		if m.Type != "ping" {
			t.Fatalf("idle socket sent %+v", m)
		}
		pings++
	}

	// Pings must not get in the way of a watch command or a change.
	if err := wsjson.Write(ctx, ws, map[string]any{"t": "watch", "run": id(t)}); err != nil {
		t.Fatal(err)
	}
	r := send(t, router, request(t, "setting.set", map[string]any{"key": "max_running", "value": 3}))[0]
	expectOK(t, r)
	for {
		var m message
		if err := wsjson.Read(ctx, ws, &m); err != nil {
			t.Fatalf("waiting for change %d: %v", r.Seq, err)
		}
		if m.Type == "change" && m.Seq == r.Seq {
			return
		}
		if m.Type != "ping" && m.Type != "change" {
			t.Fatalf("unexpected message %+v", m)
		}
	}
}
