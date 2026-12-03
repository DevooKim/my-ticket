package mutate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"my-ticket/server/internal/access"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	mtsync "my-ticket/server/internal/sync"
)

// SeedActorID is the person the first migration made: the first account.
const SeedActorID = "01938240-6c00-7000-8000-000000000001"

type Request struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type Result struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Seq   int64  `json:"seq,omitempty"`
	Error string `json:"error,omitempty"`
}

type Service struct {
	store    *mtsync.Store
	presence Presence
	lookups  *lookups
}

func New(store *mtsync.Store) *Service {
	return &Service{store: store, lookups: newLookups()}
}

// Presence names the runners connected now. Only the runner hub knows it.
// Connected must not write to the store: it is asked inside a write.
type Presence interface {
	Connected() []string
}

// WithPresence returns a service whose run queue starts runs only for bots
// whose runner is connected (SPEC §8.2). Without it every runner counts as
// connected.
func (s *Service) WithPresence(p Presence) *Service {
	return &Service{store: s.store, presence: p, lookups: s.lookups}
}

func (s *Service) mutation(ctx context.Context, tx *sql.Tx) mutation {
	return mutation{ctx: ctx, tx: tx, q: db.New(tx), presence: s.presence, lookups: s.lookups, now: time.Now().UTC().Format(db.TimestampLayout)}
}

type rejected string

func (r rejected) Error() string { return string(r) }

func isID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id && parsed.Version() == 7 && parsed.Variant() == uuid.RFC4122
}

func (s *Service) Apply(ctx context.Context, req Request) (Result, error) {
	result := Result{ID: req.ID}
	if !isID(req.ID) {
		result.Error = "id must be a canonical UUIDv7"
		return result, nil
	}
	// Every request acts for an account (SPEC §13); the auth middleware sets it.
	if auth.ActorID(ctx) == "" || auth.AccountID(ctx) == "" {
		result.Error = "unauthorized"
		return result, nil
	}
	err := s.store.Write(ctx, func(tx *sql.Tx) (bool, error) {
		q := db.New(tx)
		prior, err := q.GetMutation(ctx, req.ID)
		if err == nil {
			if err := json.Unmarshal([]byte(prior.Result), &result); err != nil {
				return false, fmt.Errorf("decode saved mutation: %w", err)
			}
			return false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("read saved mutation: %w", err)
		}

		// Keep a permanent rejection without committing any writes made before it.
		if _, err := tx.ExecContext(ctx, "SAVEPOINT mutation_apply"); err != nil {
			return false, fmt.Errorf("open mutation savepoint: %w", err)
		}
		m := s.mutation(ctx, tx)
		m.id, m.actor, m.account = req.ID, auth.ActorID(ctx), auth.AccountID(ctx)
		err = m.apply(req.Name, req.Args)
		message, permanent := rejection(err)
		if err != nil {
			if !permanent {
				return false, fmt.Errorf("apply mutation: %w", err)
			}
			if _, err := tx.ExecContext(ctx, "ROLLBACK TO mutation_apply"); err != nil {
				return false, fmt.Errorf("roll back rejected mutation: %w", err)
			}
			result.Error = message
		} else {
			result.OK, result.Seq = true, m.seq
		}
		if _, err := tx.ExecContext(ctx, "RELEASE mutation_apply"); err != nil {
			return false, fmt.Errorf("release mutation savepoint: %w", err)
		}
		data, err := json.Marshal(result)
		if err != nil {
			return false, fmt.Errorf("encode mutation result: %w", err)
		}
		if err := q.CreateMutation(ctx, db.CreateMutationParams{ID: req.ID, Result: string(data)}); err != nil {
			return false, fmt.Errorf("save mutation result: %w", err)
		}
		return result.OK && (m.seq != 0 || m.eventWritten), nil
	})
	return result, err
}

func rejection(err error) (string, bool) {
	if r, ok := errors.AsType[rejected](err); ok {
		return r.Error(), true
	}
	if e, ok := errors.AsType[*sqlite.Error](err); ok {
		switch e.Code() {
		case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_UNIQUE:
			return "id or unique field is already in use", true
		case sqlite3.SQLITE_CONSTRAINT_CHECK, sqlite3.SQLITE_CONSTRAINT_NOTNULL, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return "invalid field value or reference", true
		}
	}
	return "", false
}

type mutation struct {
	ctx            context.Context
	tx             *sql.Tx
	q              *db.Queries
	id, actor, now string
	// account is the person the request acts for: the actor itself, or the
	// owner of the bot or run token. actor may change during a request (a
	// run's state change acts as its bot); account does not.
	account      string
	seq          int64
	eventWritten bool
	presence     Presence
	lookups      *lookups
	// skipSlots lets a run whose agent is already working leave waiting
	// without a free run slot.
	skipSlots bool
	// reworking cancels a run only for its next attempt to take over, so
	// its sub-issues stay as they are.
	reworking bool
	// keepChildren skips holdChildren when swapping a parent issue's bot
	// to another bot, so todo sub-issues stay in todo for the new bot.
	keepChildren bool
}

func (m *mutation) record(entity, id, op string) error {
	seq, err := mtsync.Record(m.ctx, m.tx, entity, id, op, m.id, m.actor)
	if err != nil {
		return err
	}
	m.seq = seq
	return nil
}

// handler applies one named request. Each one checks that every row it
// reads or writes is in the account's scope (SPEC §13.3) and answers "not
// found" for anything outside it.
type handler func(m *mutation, args object) error

func entityHandler(kind, action string) handler {
	return func(m *mutation, args object) error { return m.entity(kind, action, args) }
}

func handlers() map[string]handler {
	h := map[string]handler{
		"issue.approve":         func(m *mutation, args object) error { return m.review("approve", args) },
		"issue.rework":          func(m *mutation, args object) error { return m.review("rework", args) },
		"setting.set":           func(m *mutation, args object) error { return m.setting(args) },
		"run_setting.set":       func(m *mutation, args object) error { return m.setRunSettings(args) },
		"account.update":        func(m *mutation, args object) error { return m.renameAccount(args) },
		"project.member.add":    func(m *mutation, args object) error { return m.member("add", args) },
		"project.member.remove": func(m *mutation, args object) error { return m.member("remove", args) },
		"project.leave":         func(m *mutation, args object) error { return m.leave(args) },
		"project.transfer":      func(m *mutation, args object) error { return m.transfer(args) },
	}
	for _, name := range []string{
		"issue.create", "issue.update", "issue.delete",
		"comment.create", "comment.update", "comment.delete",
		"label.create", "label.update", "label.delete", "label.attach", "label.detach",
		"project.create", "project.update", "project.delete", "project.archive", "project.unarchive",
		"project.repo.set", "project.repo.remove", "project.repo.trust",
	} {
		kind, action, _ := strings.Cut(name, ".")
		h[name] = entityHandler(kind, action)
	}
	for _, action := range []string{"create", "update", "delete"} {
		h["bot."+action] = func(m *mutation, args object) error { return m.bot(action, args) }
	}
	for _, action := range []string{"read", "resolve"} {
		h["notice."+action] = func(m *mutation, args object) error { return m.notice(action, args) }
	}
	for _, action := range []string{"cancel", "retry", "answer"} {
		h["run."+action] = func(m *mutation, args object) error { return m.run(action, args) }
	}
	for _, action := range []string{"create", "delete"} {
		h["relation."+action] = func(m *mutation, args object) error { return m.relation(action, args) }
	}
	return h
}

// Names lists every request name the server takes, sorted.
func Names() []string { return sortedKeys(handlers()) }

func (m *mutation) apply(name string, data json.RawMessage) error {
	var args object
	if err := json.Unmarshal(data, &args); err != nil || args == nil {
		return rejected("args must be an object")
	}
	handle, ok := handlers()[name]
	if !ok {
		return rejected("unknown mutation name")
	}
	entity, action, _ := strings.Cut(name, ".")
	if err := m.humanOnly(entity, action, args); err != nil {
		return err
	}
	return handle(m, args)
}

// humanOnly keeps what bots must not decide with the person: project
// settings (the runner runs their commands in its shell), settings such as
// max_running and push switches, and who reviews an issue (the reviewer
// decides what reaches the base branch). Bot-made sub-issues get the bot as
// reviewer on the server, so bots never send reviewer_id, and detaching a
// sub-issue would leave a top-level issue the bot reviews.
func (m *mutation) humanOnly(entity, action string, args object) error {
	if m.person() {
		return nil
	}
	switch {
	case entity == "project" || entity == "setting" || entity == "run_setting":
		return rejected("only the human can change " + entity + "s")
	case entity == "issue" && action == "create":
		if _, ok := args["reviewer_id"]; ok {
			return rejected("only the human can set the reviewer")
		}
	case entity == "issue" && action == "update":
		var patch object
		if json.Unmarshal(args["patch"], &patch) != nil {
			return nil
		}
		for _, field := range []string{"reviewer_id", "parent_id"} {
			if _, ok := patch[field]; ok {
				return rejected("only the human can set " + field)
			}
		}
	}
	return nil
}

// person reports whether the request comes from the account's person rather
// than one of its bots or a run token.
func (m *mutation) person() bool { return access.IsPerson(m.actor, m.account) }
