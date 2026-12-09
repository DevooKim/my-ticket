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
	"github.com/google/uuid"

	"my-ticket/server/internal/access"
)

// PingInterval and the web's silence limit (45s) keep a quiet connection inside a one-minute detection window.
const (
	PingInterval = 20 * time.Second
	// pongTimeout bounds how long a protocol ping may wait for its pong before the peer is treated as gone.
	pongTimeout = 10 * time.Second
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

// ServeWS serves /api/sync/ws for an account: the changes it sees (SPEC
// §7.6), or resync when its view has changed (§7.7). A watch of a run whose
// bot is not the account's sends nothing, as for a run that does not exist.
func (s *Store) ServeWS(w http.ResponseWriter, r *http.Request, account string) {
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
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	commands := make(chan watchCommand)
	conn.SetReadLimit(4096)
	go readWatches(ctx, cancel, conn, commands)
	watching := make(map[string]int64)
	screensSent := make(map[string]uint64)
	// Browsers cannot see protocol pings, so the app-level message below is what the web client's silence check hears.
	// The protocol ping is for the server side: it detects a peer that vanished without closing.
	ticker := time.NewTicker(s.pingEvery)
	defer ticker.Stop()
	for {
		select {
		case command := <-commands:
			if !s.updateWatch(ctx, conn, account, watching, screensSent, command) {
				return
			}
		case <-ctx.Done():
			return
		default:
		}
		// Subscribe before querying so a commit during catch-up cannot be missed.
		wake := s.Subscribe()
		page, err := s.Changes(ctx, account, since, PageSize)
		if err != nil {
			if ctx.Err() == nil {
				slog.ErrorContext(ctx, "read WebSocket changes", "error", err)
				_ = conn.Close(websocket.StatusInternalError, "could not read changes")
			}
			return
		}
		if page.Resync {
			// The device starts over with a bootstrap and connects again (SPEC §7.7).
			if writeMessage(ctx, conn, bareMessage{Type: "resync"}) == nil {
				_ = conn.Close(websocket.StatusNormalClosure, "resync")
			}
			return
		}
		for _, change := range page.Changes {
			err := writeMessage(ctx, conn, changeMessage{
				Type: "change", Seq: change.Seq, Entity: change.Entity, ID: change.ID,
				Op: change.Op, Row: change.Row, MutationID: change.MutationID,
			})
			if err != nil {
				return
			}
		}
		since = page.Seq
		more, err := s.writeWatchedEvents(ctx, conn, watching)
		if err != nil {
			return
		}
		if writeWatchedScreens(ctx, s, conn, watching, screensSent) != nil {
			return
		}
		if more || page.more {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
			// The cursor moves the device past changes it does not see (SPEC §7.2):
			// every change it sees up to since has been written before this.
			if err := writeMessage(ctx, conn, pingMessage{Type: "ping", Seq: since}); err != nil {
				return
			}
			// Waiting here would stall the reader, which has to run for the pong to arrive.
			go func() {
				pingCtx, stop := context.WithTimeout(ctx, pongTimeout)
				defer stop()
				if conn.Ping(pingCtx) != nil && ctx.Err() == nil {
					cancel()
				}
			}()
		case command := <-commands:
			if !s.updateWatch(ctx, conn, account, watching, screensSent, command) {
				return
			}
		}
	}
}

// bareMessage is a message with no body: resync.
type bareMessage struct {
	Type string `json:"t"`
}

type pingMessage struct {
	Type string `json:"t"`
	Seq  int64  `json:"seq"`
}

type watchCommand struct {
	Type  string `json:"t"`
	Run   string `json:"run"`
	After *int64 `json:"after"`
}

func readWatches(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, commands chan<- watchCommand) {
	defer cancel()
	for {
		var command watchCommand
		if err := wsjson.Read(ctx, conn, &command); err != nil {
			return
		}
		id, err := uuid.Parse(command.Run)
		if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 || id.String() != command.Run ||
			(command.Type != "watch" && command.Type != "unwatch") || (command.After != nil && *command.After < 0) {
			_ = conn.Close(websocket.StatusPolicyViolation, "invalid run watch")
			return
		}
		select {
		case commands <- command:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Store) updateWatch(ctx context.Context, conn *websocket.Conn, account string, watching map[string]int64, screensSent map[string]uint64, command watchCommand) bool {
	if command.Type == "unwatch" {
		delete(watching, command.Run)
		delete(screensSent, command.Run)
		return true
	}
	if _, exists := watching[command.Run]; exists {
		return true
	}
	if len(watching) == 32 {
		_ = conn.Close(websocket.StatusPolicyViolation, "too many run watches")
		return false
	}
	owner, err := access.RunOwner(ctx, s.conn, command.Run)
	if err != nil {
		if ctx.Err() == nil {
			slog.ErrorContext(ctx, "read WebSocket run owner", "error", err)
			_ = conn.Close(websocket.StatusInternalError, "could not watch run")
		}
		return false
	}
	if owner != account {
		return true
	}
	var after int64
	if command.After != nil {
		after = *command.After
	} else if err := s.conn.QueryRowContext(ctx, `SELECT COALESCE(MAX(n), 0) FROM run_events WHERE run_id = ?`, command.Run).Scan(&after); err != nil {
		if ctx.Err() == nil {
			slog.ErrorContext(ctx, "read WebSocket run cursor", "error", err)
			_ = conn.Close(websocket.StatusInternalError, "could not watch run")
		}
		return false
	}
	watching[command.Run] = after
	return true
}

func (s *Store) writeWatchedEvents(ctx context.Context, conn *websocket.Conn, watching map[string]int64) (bool, error) {
	more := false
	for run, after := range watching {
		events, err := s.runEventPage(ctx, run, after)
		if err != nil {
			if ctx.Err() == nil {
				slog.ErrorContext(ctx, "read WebSocket run events", "error", err)
				_ = conn.Close(websocket.StatusInternalError, "could not read run events")
			}
			return false, err
		}
		for _, event := range events {
			if err := writeMessage(ctx, conn, runEventMessage{
				T: "run_event", Run: run, ID: event.ID, N: event.N, Type: event.Type, Body: event.Body,
			}); err != nil {
				return false, err
			}
			watching[run] = event.N
		}
		more = more || len(events) == PageSize
	}
	return more, nil
}

type runEventMessage struct {
	T   string `json:"t"`
	Run string `json:"run"`
	// ID is a UUIDv7, so clients can show when the line was written.
	ID   string `json:"id"`
	N    int64  `json:"n"`
	Type string `json:"type"`
	Body string `json:"body"`
}

func writeMessage(ctx context.Context, conn *websocket.Conn, message any) error {
	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return wsjson.Write(writeCtx, conn, message)
}
