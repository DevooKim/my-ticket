package sync

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// MaxScreen is the most a run's terminal snapshot may hold (SPEC §8.4).
const MaxScreen = 8 << 10

type screen struct {
	version uint64
	body    string
}

// SetScreen keeps the newest terminal snapshot of a run in memory only (SPEC §7.2)
// and wakes the sockets so their watchers get it. An empty body clears it.
func (s *Store) SetScreen(run, body string) error {
	if len(body) > MaxScreen || !utf8.ValidString(body) {
		return fmt.Errorf("screen of run %s is too large or not text", run)
	}
	s.mu.Lock()
	if body == "" {
		delete(s.screens, run)
	} else {
		s.screenSeq++
		s.screens[run] = screen{version: s.screenSeq, body: body}
	}
	close(s.wake)
	s.wake = make(chan struct{})
	s.mu.Unlock()
	return nil
}

// Screen is the latest snapshot of a run, "" when none.
func (s *Store) Screen(run string) string { return s.screenOf(run).body }

func (s *Store) screenOf(run string) screen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.screens[run]
}

type screenMessage struct {
	T    string `json:"t"`
	Run  string `json:"run"`
	Body string `json:"body"`
}

// writeWatchedScreens sends each watched run's snapshot once per change; sent
// holds the version last written. A cleared screen is sent as an empty body.
func writeWatchedScreens(ctx context.Context, s *Store, conn *websocket.Conn, watching map[string]int64, sent map[string]uint64) error {
	for run := range watching {
		current := s.screenOf(run)
		if current.version == sent[run] {
			continue
		}
		if err := writeMessage(ctx, conn, screenMessage{T: "screen", Run: run, Body: current.body}); err != nil {
			return err
		}
		sent[run] = current.version
	}
	return nil
}
