package sync

import (
	"context"
	"database/sql"
	"fmt"

	"my-ticket/server/internal/access"
)

type RunEvent struct {
	ID    string `json:"id"`
	RunID string `json:"run_id"`
	N     int64  `json:"n"`
	Type  string `json:"type"`
	Body  string `json:"body"`
}

type RunEventPage struct {
	Events []RunEvent `json:"events"`
}

// RunEvents reads a run's history for the owner of its bot only (SPEC §7.6):
// it holds paths and output from that person's machine. Any other run is
// sql.ErrNoRows, like a missing one.
func (s *Store) RunEvents(ctx context.Context, account, id string, after int64) (RunEventPage, error) {
	owner, err := access.RunOwner(ctx, s.conn, id)
	if err != nil {
		return RunEventPage{}, err
	}
	if owner == "" || owner != account {
		return RunEventPage{}, fmt.Errorf("look up run: %w", sql.ErrNoRows)
	}
	events, err := s.runEventPage(ctx, id, after)
	return RunEventPage{Events: events}, err
}

func (s *Store) runEventPage(ctx context.Context, id string, after int64) ([]RunEvent, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT re.id, re.run_id, re.n, re.type, re.body
		FROM run_events re JOIN runs r ON r.id = re.run_id
		WHERE re.run_id = ? AND re.n > ? AND r.deleted_at IS NULL ORDER BY re.n LIMIT ?`, id, after, PageSize)
	if err != nil {
		return nil, fmt.Errorf("read run events: %w", err)
	}
	defer rows.Close()
	events := []RunEvent{}
	for rows.Next() {
		var event RunEvent
		if err := rows.Scan(&event.ID, &event.RunID, &event.N, &event.Type, &event.Body); err != nil {
			return nil, fmt.Errorf("scan run event: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate run events: %w", err)
	}
	return events, nil
}
