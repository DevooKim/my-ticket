package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A token deleted or revoked (a run ended, a bot was removed) must also end
// the sync stream it opened, not only refuse new requests.
func TestRevokedTokenEndsItsStream(t *testing.T) {
	for _, revoke := range []string{
		`UPDATE api_tokens SET deleted_at = '2026-01-01T00:00:00Z' WHERE actor_id = ?`,
		`UPDATE actors SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`,
	} {
		f := newFixture(t)
		f.auth.streamCheck = 20 * time.Millisecond
		const bot = "01938240-6c00-7000-8000-000000000002"
		if _, err := f.conn.Exec(`INSERT INTO api_tokens (id, hash, actor_id) VALUES (?, ?, ?)`, uuid.NewString(), f.auth.Hash("bot-token"), bot); err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		mux := http.NewServeMux()
		mux.HandleFunc("/api/sync/ws", func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
				close(ended)
			case <-time.After(5 * time.Second):
			}
		})
		handler := f.auth.Middleware(mux)
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/sync/ws", nil)
		r.Header.Set("Authorization", "Bearer bot-token")
		r.Header.Set("Upgrade", "websocket")
		done := make(chan struct{})
		go func() { handler.ServeHTTP(httptest.NewRecorder(), r); close(done) }()

		select {
		case <-ended:
			t.Fatal("stream ended while the token was valid")
		case <-time.After(100 * time.Millisecond):
		}
		if _, err := f.conn.Exec(revoke, bot); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ended:
		case <-time.After(2 * time.Second):
			t.Fatalf("stream outlived its token: %s", revoke)
		}
		<-done
	}
}
