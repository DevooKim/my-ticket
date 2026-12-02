package sync

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"my-ticket/server/internal/db"
)

const PageSize = 500

type Store struct {
	conn *sql.DB
	mu   sync.Mutex
	wake chan struct{}
	// pingEvery is how often an idle WebSocket hears from the server (SPEC §7.2).
	pingEvery time.Duration
}

func New(conn *sql.DB) *Store {
	return &Store{conn: conn, wake: make(chan struct{}), pingEvery: PingInterval}
}

// SetPingInterval changes the idle WebSocket ping. Call it before serving.
func (s *Store) SetPingInterval(d time.Duration) { s.pingEvery = d }

func (s *Store) Write(ctx context.Context, apply func(*sql.Tx) (bool, error)) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin sync write: %w", err)
	}
	defer tx.Rollback()
	// Reserve the SQLite writer before reading so concurrent patches cannot read a stale snapshot.
	if _, err := tx.ExecContext(ctx, "UPDATE mutations SET result = result WHERE 0"); err != nil {
		return fmt.Errorf("reserve sync writer: %w", err)
	}
	changed, err := apply(tx)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit sync write: %w", err)
	}
	if changed {
		s.mu.Lock()
		close(s.wake)
		s.wake = make(chan struct{})
		s.mu.Unlock()
	}
	return nil
}

type Snapshot struct {
	Seq  int64                        `json:"seq"`
	Rows map[string][]json.RawMessage `json:"rows"`
}

func (s *Store) Bootstrap(ctx context.Context) (Snapshot, error) {
	tx, err := s.conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, fmt.Errorf("begin bootstrap snapshot: %w", err)
	}
	defer tx.Rollback()
	seq, err := db.New(tx).LatestSeq(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("read bootstrap sequence: %w", err)
	}
	snapshot := Snapshot{Seq: seq, Rows: make(map[string][]json.RawMessage)}
	for _, table := range tables() {
		rows, err := readRows(ctx, tx, table, nil)
		if err != nil {
			return Snapshot{}, err
		}
		snapshot.Rows[table] = rows
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, fmt.Errorf("finish bootstrap snapshot: %w", err)
	}
	return snapshot, nil
}

type Change struct {
	Seq        int64           `json:"seq"`
	Entity     string          `json:"entity"`
	ID         string          `json:"id"`
	Op         string          `json:"op" enum:"put,delete"`
	Row        json.RawMessage `json:"row"`
	MutationID *string         `json:"mid"`
	ActorID    *string         `json:"actor_id"`
	At         string          `json:"at"`
}

type Page struct {
	Changes []Change `json:"changes"`
	Seq     int64    `json:"seq"`
}

func (s *Store) Changes(ctx context.Context, since int64, limit int) (Page, error) {
	rows, err := db.New(s.conn).ListChanges(ctx, db.ListChangesParams{Since: since, PageSize: int64(limit)})
	if err != nil {
		return Page{}, fmt.Errorf("read changes after %d: %w", since, err)
	}
	page := Page{Changes: make([]Change, 0, len(rows)), Seq: since}
	for _, row := range rows {
		change := Change{
			Seq: row.Seq, Entity: row.Entity, ID: row.EntityID, Op: row.Op,
			Row: json.RawMessage(row.Row), At: row.At,
		}
		if row.MutationID.Valid {
			change.MutationID = &row.MutationID.String
		}
		if row.ActorID.Valid {
			change.ActorID = &row.ActorID.String
		}
		page.Changes = append(page.Changes, change)
		page.Seq = row.Seq
	}
	return page, nil
}

func (s *Store) Subscribe() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wake
}
