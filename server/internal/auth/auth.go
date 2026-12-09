package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type contextKey struct{}
type accountKey struct{}
type runnerKey struct{}
type runKey struct{}
type sessionKey struct{}

// HasSession reports whether the actor authenticated with a human login cookie.
func HasSession(ctx context.Context) bool { ok, _ := ctx.Value(sessionKey{}).(bool); return ok }

// ActorID returns the authenticated actor, or an empty string when unauthenticated.
func ActorID(ctx context.Context) string { id, _ := ctx.Value(contextKey{}).(string); return id }

// AccountID returns the account a request acts for: the person itself, the
// owner of a bot or runner token, or empty when unauthenticated. An account's
// ID is its person's actor ID.
func AccountID(ctx context.Context) string { id, _ := ctx.Value(accountKey{}).(string); return id }

// RunID returns the run a run token belongs to; other credentials have none.
func RunID(ctx context.Context) string { id, _ := ctx.Value(runKey{}).(string); return id }

// RunnerID returns the runner authenticated on a /api/runner/ route.
func RunnerID(ctx context.Context) string { id, _ := ctx.Value(runnerKey{}).(string); return id }

// WithIdentity marks ctx as a request by actor for account, as the
// middleware does. Routers built without the middleware (tests) use it.
func WithIdentity(ctx context.Context, actor, account string) context.Context {
	return context.WithValue(context.WithValue(ctx, contextKey{}, actor), accountKey{}, account)
}

// RunnerPath reports routes that accept only runner tokens.
func RunnerPath(path string) bool {
	return strings.HasPrefix(path, "/api/runner/") || path == "/api/runner"
}

const (
	// SessionLifetime is how long a web session stays valid after its last use (SPEC §13).
	SessionLifetime = 30 * 24 * time.Hour
	// sessionRefreshAfter keeps the write to one per day instead of one per request.
	sessionRefreshAfter = 24 * time.Hour
	// cookieLifetime is longer than any session so the stored expiry, not the browser, ends a session.
	// A page that only opens the WebSocket never receives a fresh cookie it could rely on.
	cookieLifetime = 400 * 24 * time.Hour
	// sessionTimeFormat is fixed width so stored expiries compare correctly as text.
	sessionTimeFormat = "2006-01-02T15:04:05.000Z"

	// LegacyCookie is the 0.1.0 session cookie. It is still accepted for the
	// account its session belongs to (SPEC §13.1), and never issued again.
	LegacyCookie = "mt_session"
	cookiePrefix = "mt_session_"
	// AccountHeader names the account a browser request acts for.
	AccountHeader = "X-MT-Account"
)

// CookieName is the session cookie of one account.
func CookieName(account string) string { return cookiePrefix + account }

type Auth struct {
	db     *sql.DB
	key    []byte
	now    func() time.Time
	limits *limiter
	// dummy is compared against when a login names no account, so a missing
	// account takes as long as a wrong password. It is made on first use.
	dummyOnce sync.Once
	dummy     []byte
	streamMu  sync.Mutex
	streams   map[string]map[*http.Request]context.CancelFunc
	// streamCheck is how often a stream checks that its credential still
	// works; deleting a token, disabling an account or changing a password in
	// another process has no other way to reach the stream.
	streamCheck time.Duration
}

// SetStreamCheck changes how often open streams recheck their credential.
// Call it before serving.
func (a *Auth) SetStreamCheck(d time.Duration) { a.streamCheck = d }

// New checks the session key and moves MT_PASSWORD_HASH into the first
// account when it has no password yet (SPEC §6.4 step 11).
func New(ctx context.Context, db *sql.DB, passwordHash, sessionKey string) (*Auth, error) {
	if len(sessionKey) < 32 {
		return nil, errors.New("MT_SESSION_KEY must contain at least 32 bytes")
	}
	a := &Auth{
		db: db, key: []byte(sessionKey), now: time.Now, limits: newLimiter(),
		streams: make(map[string]map[*http.Request]context.CancelFunc), streamCheck: 10 * time.Second,
	}
	if err := a.adoptPassword(ctx, passwordHash); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *Auth) hash(value string) []byte {
	h := hmac.New(sha256.New, a.key)
	h.Write([]byte(value))
	return h.Sum(nil)
}

// Hash returns the stored form of a token.
func (a *Auth) Hash(value string) []byte { return a.hash(value) }

// NewSecret returns a random token value.
func NewSecret() (string, error) { return secret() }

func secret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host && (u.Scheme == "https" || u.Scheme == "http")
}

// publicPath lists the /api routes that check their own credentials.
func publicPath(path string) bool {
	switch path {
	case "/api/health", "/api/login", "/api/logout", "/api/join", "/api/join/check", "/api/reset", "/api/reset/check":
		return true
	}
	return false
}

func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api" || publicPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		stream := strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
		if RunnerPath(r.URL.Path) {
			// Runner tokens never act as an actor, and actor credentials never act as a runner.
			var id, owner string
			var hash []byte
			if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && token != "" {
				hash = a.hash(token)
				_ = a.db.QueryRowContext(r.Context(), runnerQuery, hash).Scan(&id, &owner)
			}
			if id == "" {
				http.Error(w, "unauthorized", 401)
				return
			}
			ctx := context.WithValue(context.WithValue(r.Context(), runnerKey{}, id), accountKey{}, owner)
			if stream {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
				go a.watch(ctx, cancel, runnerQuery, hash)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		var id, account string
		var run sql.NullString
		var session bool
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			hash := a.hash(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			var scope sql.NullString
			_ = a.db.QueryRowContext(r.Context(), scopedTokenQuery, hash).Scan(&id, &run, &scope, &account)
			if scope.String == ScopeMCP || scope.String == ScopeMCPRead {
				if !mcpCall(r.Context()) {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				if scope.String == ScopeMCPRead && r.Method != http.MethodGet {
					http.Error(w, "insufficient scope", http.StatusForbidden)
					return
				}
			}
			if id != "" && stream {
				ctx, cancel := context.WithCancel(r.Context())
				defer cancel()
				go a.watch(ctx, cancel, tokenQuery, hash)
				r = r.WithContext(ctx)
			}
		} else if a.hasSessionCookie(r) {
			if (r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions || stream) && !sameOrigin(r) {
				http.Error(w, "forbidden", 403)
				return
			}
			if stream {
				a.streamMu.Lock()
			}
			now := a.now()
			found, ok := a.pickSession(r, requestedAccount(r), now)
			if ok {
				id, account, session = found.account, found.account, true
				a.extendSession(r.Context(), found.hash, found.expires, now)
			}
			if stream {
				if ok {
					ctx, cancel := context.WithCancel(r.Context())
					key, request := string(found.hash), r
					if a.streams[key] == nil {
						a.streams[key] = make(map[*http.Request]context.CancelFunc)
					}
					a.streams[key][request] = cancel
					defer func() {
						cancel()
						a.streamMu.Lock()
						defer a.streamMu.Unlock()
						delete(a.streams[key], request)
						if len(a.streams[key]) == 0 {
							delete(a.streams, key)
						}
					}()
					go a.watch(ctx, cancel, liveSessionQuery, found.hash)
					r = r.WithContext(ctx)
				}
				a.streamMu.Unlock()
			}
		}
		if id == "" && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			// Personal mode: a request with no credential is the owner's (the admin account).
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions || stream {
				if !sameOrigin(r) {
					http.Error(w, "forbidden", 403)
					return
				}
			}
			if a.db.QueryRowContext(r.Context(), ownerQuery).Scan(&id) == nil {
				account, session = id, true
			}
		}
		if id == "" {
			http.Error(w, "unauthorized", 401)
			return
		}
		ctx := context.WithValue(context.WithValue(r.Context(), contextKey{}, id), accountKey{}, account)
		if session {
			ctx = context.WithValue(ctx, sessionKey{}, true)
		}
		if run.Valid {
			ctx = context.WithValue(ctx, runKey{}, run.String)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requestedAccount is the account a browser names for this request: the
// header, or the query for what cannot carry headers (WebSocket, <img>).
func requestedAccount(r *http.Request) string {
	if account := r.Header.Get(AccountHeader); account != "" {
		return account
	}
	return r.URL.Query().Get("account")
}

// A credential works only while its account is enabled: a person's own
// account, or the owner of a bot or runner (SPEC §13.1).
const (
	accountOf        = `CASE a.kind WHEN 'human' THEN a.id ELSE a.owner_id END`
	tokenQuery       = `SELECT t.actor_id FROM api_tokens t JOIN actors a ON a.id=t.actor_id JOIN accounts acc ON acc.actor_id=` + accountOf + ` WHERE t.hash=? AND t.deleted_at IS NULL AND a.deleted_at IS NULL AND acc.disabled_at IS NULL`
	scopedTokenQuery = `SELECT t.actor_id, t.run_id, t.scope, acc.actor_id FROM api_tokens t JOIN actors a ON a.id=t.actor_id JOIN accounts acc ON acc.actor_id=` + accountOf + ` WHERE t.hash=? AND t.deleted_at IS NULL AND a.deleted_at IS NULL AND acc.disabled_at IS NULL`
	runnerQuery      = `SELECT r.id, acc.actor_id FROM runners r JOIN accounts acc ON acc.actor_id=r.owner_id WHERE r.token_hash=? AND r.deleted_at IS NULL AND acc.disabled_at IS NULL`
	// ownerQuery is the account a request without a credential acts for.
	ownerQuery = `SELECT acc.actor_id FROM accounts acc JOIN actors a ON a.id=acc.actor_id WHERE acc.admin AND acc.disabled_at IS NULL AND a.deleted_at IS NULL`
	// liveSessionQuery ignores expiry: a stream ends on logout, password
	// change and disabling, not because a long-open page stopped refreshing.
	liveSessionQuery = `SELECT s.account_id FROM sessions s JOIN accounts acc ON acc.actor_id=s.account_id JOIN actors a ON a.id=acc.actor_id WHERE s.hash=? AND s.deleted_at IS NULL AND acc.disabled_at IS NULL AND a.deleted_at IS NULL`
	sessionQuery     = `SELECT s.account_id, s.expires_at FROM sessions s JOIN accounts acc ON acc.actor_id=s.account_id JOIN actors a ON a.id=acc.actor_id WHERE s.hash=? AND s.deleted_at IS NULL AND s.expires_at > ? AND acc.disabled_at IS NULL AND a.deleted_at IS NULL`
)

// watch ends a stream once its credential stops working: a token deleted,
// a run ended, an actor removed, a session ended or an account disabled.
// A database error is not a revocation.
func (a *Auth) watch(ctx context.Context, cancel context.CancelFunc, query string, hash []byte) {
	ticker := time.NewTicker(a.streamCheck)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var live bool
		err := a.db.QueryRowContext(ctx, `SELECT EXISTS (`+query+`)`, hash).Scan(&live)
		if err == nil && !live {
			cancel()
			return
		}
	}
}

// endStreams closes the open streams of the given sessions now.
func (a *Auth) endStreams(hashes [][]byte) {
	a.streamMu.Lock()
	defer a.streamMu.Unlock()
	for _, hash := range hashes {
		for _, cancel := range a.streams[string(hash)] {
			cancel()
		}
		delete(a.streams, string(hash))
	}
}

// extendSession slides the expiry forward while the session is in use. A failed refresh is only logged: the session is still valid and a busy database must not fail a read.
func (a *Auth) extendSession(ctx context.Context, hash []byte, expires string, now time.Time) {
	if until, err := time.Parse(time.RFC3339Nano, expires); err == nil && until.Sub(now) >= SessionLifetime-sessionRefreshAfter {
		return
	}
	if _, err := a.db.ExecContext(ctx, `UPDATE sessions SET expires_at=? WHERE hash=? AND deleted_at IS NULL`, now.Add(SessionLifetime).UTC().Format(sessionTimeFormat), hash); err != nil {
		slog.WarnContext(ctx, "extend session", "error", err)
	}
}

// ownActors selects the person of an account and its bots; it takes the account twice.
const ownActors = `SELECT id FROM actors WHERE id = ? OR owner_id = ?`

type TokenSummary struct {
	ID         string `json:"id"`
	ActorID    string `json:"actor_id"`
	Scope      string `json:"scope,omitempty" enum:"mcp,mcp:read"`
	ClientName string `json:"client_name,omitempty"`
}

// Tokens lists, makes and deletes API tokens of the requesting account only:
// its person and its bots (SPEC §13.2). Anything else is "not found".
func (a *Auth) Tokens(w http.ResponseWriter, r *http.Request) {
	account := AccountID(r.Context())
	var kind string
	if err := a.db.QueryRowContext(r.Context(), `SELECT kind FROM actors WHERE id=? AND deleted_at IS NULL`, ActorID(r.Context())).Scan(&kind); err != nil || kind != "human" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := a.db.QueryContext(r.Context(), `SELECT id, actor_id, coalesce(scope, ''), coalesce(client_name, '') FROM api_tokens
			WHERE deleted_at IS NULL AND run_id IS NULL AND actor_id IN (`+ownActors+`) ORDER BY id`, account, account)
		if err != nil {
			http.Error(w, "internal error", 500)
			return
		}
		defer rows.Close()
		tokens := []TokenSummary{}
		for rows.Next() {
			var token TokenSummary
			if rows.Scan(&token.ID, &token.ActorID, &token.Scope, &token.ClientName) != nil {
				http.Error(w, "internal error", 500)
				return
			}
			tokens = append(tokens, token)
		}
		if rows.Err() != nil {
			http.Error(w, "internal error", 500)
			return
		}
		jsonResponse(w, 200, tokens)
	case http.MethodPost:
		var body struct {
			ActorID string `json:"actor_id"`
		}
		if decode(w, r, &body) != nil || body.ActorID == "" {
			http.Error(w, "bad request", 400)
			return
		}
		value, err := secret()
		if err != nil {
			http.Error(w, "internal error", 500)
			return
		}
		id, err := uuid.NewV7()
		if err != nil {
			http.Error(w, "internal error", 500)
			return
		}
		result, err := a.db.ExecContext(r.Context(), `INSERT INTO api_tokens(id,hash,actor_id) SELECT ?,?,id FROM actors WHERE id=? AND deleted_at IS NULL AND id IN (`+ownActors+`)`, id.String(), a.hash(value), body.ActorID, account, account)
		if err != nil {
			http.Error(w, "internal error", 500)
			return
		}
		n, _ := result.RowsAffected()
		if n == 0 {
			http.Error(w, "actor not found", 404)
			return
		}
		jsonResponse(w, 201, map[string]string{"id": id.String(), "actor_id": body.ActorID, "token": value})
	case http.MethodDelete:
		id := strings.TrimPrefix(r.URL.Path, "/api/tokens/")
		if id == "" || id == r.URL.Path {
			http.Error(w, "bad request", 400)
			return
		}
		result, err := a.db.ExecContext(r.Context(), `UPDATE api_tokens SET deleted_at=? WHERE id=? AND deleted_at IS NULL AND run_id IS NULL AND actor_id IN (`+ownActors+`)`, time.Now().UTC().Format(time.RFC3339Nano), id, account, account)
		if err != nil {
			http.Error(w, "internal error", 500)
			return
		}
		n, _ := result.RowsAffected()
		if n == 0 {
			http.Error(w, "not found", 404)
			return
		}
		w.WriteHeader(204)
	default:
		http.Error(w, "method not allowed", 405)
	}
}
