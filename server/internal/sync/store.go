package sync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	// screens holds each run's latest terminal snapshot; it is never stored (SPEC §7.2).
	screens   map[string]screen
	screenSeq uint64
	// pingEvery is how often an idle WebSocket hears from the server (SPEC §7.2).
	pingEvery time.Duration
}

func New(conn *sql.DB) *Store {
	return &Store{conn: conn, wake: make(chan struct{}), screens: map[string]screen{}, pingEvery: PingInterval}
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

// ErrNoAccount refuses a sync read that names no account: it would see
// nothing, so it must not be mistaken for one that sees everything.
var ErrNoAccount = errors.New("sync read without an account")

// Bootstrap reads every row the account sees (SPEC §7.6), and the last seq
// of the log at that moment.
func (s *Store) Bootstrap(ctx context.Context, account string) (Snapshot, error) {
	if account == "" {
		return Snapshot{}, ErrNoAccount
	}
	tx, err := s.conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Snapshot{}, fmt.Errorf("begin bootstrap snapshot: %w", err)
	}
	defer tx.Rollback()
	seq, err := db.New(tx).LatestSeq(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("read bootstrap sequence: %w", err)
	}
	narrow, err := newReducer(ctx, tx, account)
	if err != nil {
		return Snapshot{}, err
	}
	scopes := rules()
	snapshot := Snapshot{Seq: seq, Rows: make(map[string][]json.RawMessage)}
	for _, table := range tables() {
		query, _, err := rowQuery(table)
		if err != nil {
			return Snapshot{}, err
		}
		rows, err := queryRows(ctx, tx, table, query+" WHERE "+scopes[table].sees, account)
		if err != nil {
			return Snapshot{}, err
		}
		encoded := make([]json.RawMessage, 0, len(rows))
		for _, row := range rows {
			narrow.reduce(table, row)
			data, err := json.Marshal(row)
			if err != nil {
				return Snapshot{}, fmt.Errorf("encode %s: %w", table, err)
			}
			encoded = append(encoded, data)
		}
		snapshot.Rows[table] = encoded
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
	// Seq is the last seq read, counting the changes the account does not
	// see, so its cursor moves past them (SPEC §7.2).
	Seq int64 `json:"seq"`
	// Resync tells the device to start over with a bootstrap (SPEC §7.7).
	Resync bool `json:"resync,omitempty"`
	// more says the page was cut at its limit.
	more bool
}

// Changes reads the changes after since that the account sees, judged by
// the project members of now (SPEC §7.6). A device behind the account's
// resync mark gets only Resync.
func (s *Store) Changes(ctx context.Context, account string, since int64, limit int) (Page, error) {
	if account == "" {
		return Page{}, ErrNoAccount
	}
	// One read snapshot: the latest seq must not pass a visible change that
	// commits after the filtered read.
	tx, err := s.conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Page{}, fmt.Errorf("begin change read: %w", err)
	}
	defer tx.Rollback()
	var mark int64
	if err := tx.QueryRowContext(ctx, `SELECT resync_seq FROM accounts WHERE actor_id = ?`, account).Scan(&mark); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Page{}, fmt.Errorf("read resync mark: %w", err)
	}
	if since < mark {
		return Page{Changes: []Change{}, Seq: since, Resync: true}, nil
	}
	latest, err := db.New(tx).LatestSeq(ctx)
	if err != nil {
		return Page{}, fmt.Errorf("read latest sequence: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.seq, c.entity, c.entity_id, c.op, c.row, c.mutation_id, c.actor_id, c.at
		FROM changes c WHERE c.seq > ?2 AND c.seq <= ?3 AND `+visibleChange()+` ORDER BY c.seq LIMIT ?4`, account, since, latest, limit)
	if err != nil {
		return Page{}, fmt.Errorf("read changes after %d: %w", since, err)
	}
	defer rows.Close()
	page := Page{Changes: []Change{}, Seq: max(since, latest)}
	for rows.Next() {
		var c Change
		var mid, actor sql.NullString
		var row string
		if err := rows.Scan(&c.Seq, &c.Entity, &c.ID, &c.Op, &row, &mid, &actor, &c.At); err != nil {
			return Page{}, fmt.Errorf("scan change: %w", err)
		}
		c.Row = json.RawMessage(row)
		if mid.Valid {
			c.MutationID = &mid.String
		}
		if actor.Valid {
			c.ActorID = &actor.String
		}
		page.Changes = append(page.Changes, c)
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("read changes after %d: %w", since, err)
	}
	if len(page.Changes) == limit {
		page.Seq, page.more = page.Changes[limit-1].Seq, true
	}
	if err := s.narrow(ctx, tx, account, page.Changes); err != nil {
		return Page{}, err
	}
	return page, nil
}

// narrow applies the send-time cuts to the rows of a page.
func (s *Store) narrow(ctx context.Context, q Querier, account string, changes []Change) error {
	var narrow *reducer
	for i, c := range changes {
		if c.Entity != "runs" {
			continue
		}
		if narrow == nil {
			r, err := newReducer(ctx, q, account)
			if err != nil {
				return err
			}
			narrow = &r
		}
		var row Row
		if err := json.Unmarshal(c.Row, &row); err != nil {
			return fmt.Errorf("decode run change %d: %w", c.Seq, err)
		}
		if !narrow.reduce(c.Entity, row) {
			continue
		}
		data, err := json.Marshal(row)
		if err != nil {
			return fmt.Errorf("encode run change %d: %w", c.Seq, err)
		}
		changes[i].Row = data
	}
	return nil
}

// Log reads every change after since, for every account. Only the server's
// own watchers read it; devices read Changes.
func (s *Store) Log(ctx context.Context, since int64, limit int) (Page, error) {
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
	page.more = len(rows) == limit
	return page, nil
}

func (s *Store) Subscribe() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wake
}
