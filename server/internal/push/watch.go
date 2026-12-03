package push

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"my-ticket/server/internal/db"
	mtsync "my-ticket/server/internal/sync"
)

// watchPage bounds one read of the change log.
const watchPage = 200

// noticeRow is the part of a synced notices row the watcher reads.
type noticeRow struct {
	ID         string  `json:"id"`
	Type       string  `json:"type"`
	IssueID    *string `json:"issue_id"`
	RunID      *string `json:"run_id"`
	Body       string  `json:"body"`
	ReadAt     *string `json:"read_at"`
	ResolvedAt *string `json:"resolved_at"`
	DeletedAt  *string `json:"deleted_at"`
	AccountID  string  `json:"account_id"`
	ActorID    *string `json:"actor_id"`
	ProjectID  *string `json:"project_id"`
}

// Watcher sends a push for each notice that opens or changes after it was made.
// It reads the change log instead of hooking each writer: notices are written
// inside the SQLite write transaction by several code paths, and a network call
// there would hold the writer lock. History from before Watch is skipped, so a
// restart does not repeat old pushes.
type Watcher struct {
	service *Service
	store   *mtsync.Store
	seq     int64
	// seen holds the text last pushed per open notice, so a write that does not
	// change what the person sees (a repeated update) stays quiet.
	seen map[string]string
}

// Watch marks "now" as the start of the news. Call Run to deliver it.
func (s *Service) Watch(ctx context.Context, store *mtsync.Store) (*Watcher, error) {
	seq, err := db.New(s.conn).LatestSeq(ctx)
	if err != nil {
		return nil, fmt.Errorf("read latest change: %w", err)
	}
	return &Watcher{service: s, store: store, seq: seq, seen: make(map[string]string)}, nil
}

// Run delivers pushes until ctx ends. It does nothing when push is off.
func (w *Watcher) Run(ctx context.Context) {
	if !w.service.Enabled() {
		return
	}
	for {
		changed := w.store.Subscribe()
		if err := w.pass(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "push watcher", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

func (w *Watcher) pass(ctx context.Context) error {
	for {
		page, err := w.store.Log(ctx, w.seq, watchPage)
		if err != nil {
			return fmt.Errorf("read changes: %w", err)
		}
		for _, change := range page.Changes {
			if change.Entity != "notices" || change.Op != "put" {
				continue
			}
			var row noticeRow
			if err := json.Unmarshal(change.Row, &row); err != nil {
				slog.WarnContext(ctx, "push watcher: unreadable notice", "error", err)
				continue
			}
			if row.ReadAt != nil || row.ResolvedAt != nil || row.DeletedAt != nil {
				delete(w.seen, row.ID)
				continue
			}
			if text, ok := w.seen[row.ID]; ok && text == row.Body {
				continue
			}
			w.seen[row.ID] = row.Body
			notice := Notice{ID: row.ID, Kind: row.Type, Body: row.Body, Account: row.AccountID}
			if row.IssueID != nil {
				notice.IssueID = *row.IssueID
			}
			if row.RunID != nil {
				notice.RunID = *row.RunID
			}
			if row.ActorID != nil {
				notice.ActorID = *row.ActorID
			}
			if row.ProjectID != nil {
				notice.ProjectID = *row.ProjectID
			}
			// A failed send is logged by Notify; the next notice still goes out.
			if err := w.service.Notify(ctx, notice); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "push notify", "notice", row.ID, "error", err)
			}
		}
		w.seq = page.Seq
		if len(page.Changes) < watchPage {
			return nil
		}
	}
}
