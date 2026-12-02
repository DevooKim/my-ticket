package sync

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type changeMessage struct {
	Type       string          `json:"t"`
	Seq        int64           `json:"seq"`
	Entity     string          `json:"entity"`
	ID         string          `json:"id"`
	Op         string          `json:"op"`
	Row        json.RawMessage `json:"row"`
	MutationID *string         `json:"mid"`
}

func (s *Store) ServeWS(w http.ResponseWriter, r *http.Request) {
	var since int64
	if raw := r.URL.Query().Get("since"); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value < 0 {
			http.Error(w, "since must be a nonnegative integer", http.StatusBadRequest)
			return
		}
		since = value
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context())
	for {
		// Subscribe before querying so a commit during catch-up cannot be missed.
		wake := s.Subscribe()
		page, err := s.Changes(ctx, since, PageSize)
		if err != nil {
			if ctx.Err() == nil {
				slog.ErrorContext(ctx, "read WebSocket changes", "error", err)
				_ = conn.Close(websocket.StatusInternalError, "could not read changes")
			}
			return
		}
		for _, change := range page.Changes {
			writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := wsjson.Write(writeCtx, conn, changeMessage{
				Type: "change", Seq: change.Seq, Entity: change.Entity, ID: change.ID,
				Op: change.Op, Row: change.Row, MutationID: change.MutationID,
			})
			cancel()
			if err != nil {
				return
			}
		}
		since = page.Seq
		if len(page.Changes) == PageSize {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
	}
}
