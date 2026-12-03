package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

const (
	loginWindow = time.Minute
	// loginFailures is per login; globalFailures is for the whole server,
	// which also covers links, since they name no login (SPEC §13.1).
	loginFailures  = 5
	globalFailures = 20
	// maxPassword is bcrypt's limit; longer input would be cut silently.
	maxPassword = 72
	minPassword = 8
)

// limiter counts failed password and link checks. Behind the reverse proxy
// every client has the proxy's address, so addresses do not tell them apart.
type limiter struct {
	mu     sync.Mutex
	global []time.Time
	logins map[string][]time.Time
}

func newLimiter() *limiter { return &limiter{logins: map[string][]time.Time{}} }

func recent(times []time.Time, now time.Time) []time.Time {
	kept := times[:0]
	for _, t := range times {
		if now.Sub(t) < loginWindow {
			kept = append(kept, t)
		}
	}
	return kept
}

// reserve takes a failure slot before the slow check, so parallel guesses
// cannot all slip through. The returned release gives the slot back when the
// check passes, so daily use never runs out of attempts. A nil login counts
// only against the whole server.
func (l *limiter) reserve(now time.Time, login *string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.global = recent(l.global, now)
	for key, times := range l.logins {
		if times = recent(times, now); len(times) == 0 {
			delete(l.logins, key)
		} else {
			l.logins[key] = times
		}
	}
	if login != nil && len(l.logins[*login]) >= loginFailures || len(l.global) >= globalFailures {
		return nil, false
	}
	l.global = append(l.global, now)
	if login != nil {
		l.logins[*login] = append(l.logins[*login], now)
	}
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.global = without(l.global, now)
		if login != nil {
			l.logins[*login] = without(l.logins[*login], now)
		}
	}, true
}

func without(times []time.Time, at time.Time) []time.Time {
	for i, t := range times {
		if t.Equal(at) {
			return append(times[:i], times[i+1:]...)
		}
	}
	return times
}

type account struct {
	ID       string  `json:"id"`
	Login    *string `json:"login"`
	Name     string  `json:"name"`
	Admin    bool    `json:"admin"`
	hash     sql.NullString
	disabled bool
}

const accountColumns = `a.id, a.login, a.name, acc.admin, acc.password_hash, acc.disabled_at IS NOT NULL FROM accounts acc JOIN actors a ON a.id = acc.actor_id`

func scanAccount(row *sql.Row) (account, error) {
	var acc account
	var login sql.NullString
	err := row.Scan(&acc.ID, &login, &acc.Name, &acc.Admin, &acc.hash, &acc.disabled)
	if login.Valid {
		acc.Login = &login.String
	}
	return acc, err
}

// accountByLogin finds an account by its login; the empty login is the first
// account before it chose one (SPEC §6.4 step 12).
func (a *Auth) accountByLogin(ctx context.Context, login string) (account, error) {
	if login == "" {
		return scanAccount(a.db.QueryRowContext(ctx, `SELECT `+accountColumns+` WHERE a.login IS NULL AND a.deleted_at IS NULL ORDER BY acc.admin DESC LIMIT 1`))
	}
	return scanAccount(a.db.QueryRowContext(ctx, `SELECT `+accountColumns+` WHERE a.login = ? AND a.deleted_at IS NULL`, login))
}

func (a *Auth) accountByID(ctx context.Context, id string) (account, error) {
	return scanAccount(a.db.QueryRowContext(ctx, `SELECT `+accountColumns+` WHERE a.id = ? AND a.deleted_at IS NULL`, id))
}

// checkPassword compares even when there is no hash, so a missing or
// disabled account answers as slowly as a wrong password.
func (a *Auth) checkPassword(acc account, found bool, password string) bool {
	a.dummyOnce.Do(func() {
		// Any valid hash of the default cost; an error leaves nil, which fails the comparison anyway.
		a.dummy, _ = bcrypt.GenerateFromPassword(a.key, bcrypt.DefaultCost)
	})
	hash := a.dummy
	if found && acc.hash.Valid {
		hash = []byte(acc.hash.String)
	}
	ok := bcrypt.CompareHashAndPassword(hash, []byte(password)) == nil
	return ok && found && acc.hash.Valid && !acc.disabled
}

// signIn checks a login and password under the shared limit. It answers the
// account, or the HTTP status to refuse with.
func (a *Auth) signIn(ctx context.Context, login, password string) (account, int) {
	release, ok := a.limits.reserve(a.now(), &login)
	if !ok {
		return account{}, http.StatusTooManyRequests
	}
	acc, err := a.accountByLogin(ctx, login)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		release()
		slog.ErrorContext(ctx, "find account", "error", err)
		return account{}, http.StatusInternalServerError
	}
	if !a.checkPassword(acc, err == nil, password) {
		return account{}, http.StatusUnauthorized
	}
	release()
	return acc, http.StatusOK
}

// startSession stores a new session of the account and sets its cookie.
func (a *Auth) startSession(ctx context.Context, w http.ResponseWriter, accountID string) error {
	value, err := secret()
	if err != nil {
		return fmt.Errorf("generate session: %w", err)
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate session ID: %w", err)
	}
	now := a.now()
	if _, err := a.db.ExecContext(ctx, "INSERT INTO sessions(id, hash, expires_at, account_id) VALUES (?, ?, ?, ?)",
		id.String(), a.hash(value), now.Add(SessionLifetime).UTC().Format(sessionTimeFormat), accountID); err != nil {
		return fmt.Errorf("store session: %w", err)
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName(accountID), Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, Expires: now.Add(cookieLifetime)})
	return nil
}

func clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

// Login is POST /api/login {login, password} (SPEC §13.1). A missing
// account, a wrong password and a disabled account are the same 401.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var body struct {
		Login    string `json:"login"`
		Password string `json:"password"`
	}
	if decode(w, r, &body) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	acc, status := a.signIn(r.Context(), body.Login, body.Password)
	switch status {
	case http.StatusOK:
	case http.StatusTooManyRequests:
		http.Error(w, "too many attempts", status)
		return
	case http.StatusUnauthorized:
		http.Error(w, "unauthorized", status)
		return
	default:
		http.Error(w, "internal error", status)
		return
	}
	if err := a.startSession(r.Context(), w, acc.ID); err != nil {
		slog.ErrorContext(r.Context(), "login", "error", err)
		http.Error(w, "internal error", 500)
		return
	}
	jsonResponse(w, http.StatusOK, acc)
}

type foundSession struct {
	hash             []byte
	account, expires string
	cookie           string
}

func (a *Auth) hasSessionCookie(r *http.Request) bool {
	for _, c := range r.Cookies() {
		if c.Name == LegacyCookie || strings.HasPrefix(c.Name, cookiePrefix) {
			return true
		}
	}
	return false
}

// pickSession finds the session a browser request acts with (SPEC §13.1).
// A named account uses its own cookie, or the 0.1.0 cookie when that belongs
// to it. Without a name, the cookies must all be of one account. A cookie
// named for one account never opens another's session.
func (a *Auth) pickSession(r *http.Request, named string, now time.Time) (foundSession, bool) {
	var picked foundSession
	accounts := map[string]bool{}
	for _, c := range r.Cookies() {
		want := ""
		if c.Name != LegacyCookie {
			var ok bool
			if want, ok = strings.CutPrefix(c.Name, cookiePrefix); !ok {
				continue
			}
		}
		if named != "" && want != "" && want != named {
			continue
		}
		s := foundSession{hash: a.hash(c.Value), cookie: c.Name}
		if a.db.QueryRowContext(r.Context(), sessionQuery, s.hash, now.UTC().Format(sessionTimeFormat)).Scan(&s.account, &s.expires) != nil {
			continue
		}
		if want != "" && s.account != want || named != "" && s.account != named {
			continue
		}
		if !accounts[s.account] || c.Name != LegacyCookie {
			picked = s
		}
		accounts[s.account] = true
	}
	return picked, len(accounts) == 1
}

// Logout ends the session of the account the request names, or of the only
// account it has a cookie for, and clears its cookies (SPEC §13.1).
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	named := requestedAccount(r)
	// Expired sessions still name their account, so their cookies are cleared too.
	found, ok := a.pickSession(r, named, time.Time{})
	if ok {
		named = found.account
	} else if named == "" {
		// A cookie whose session is gone still names its account.
		var names []string
		for _, c := range r.Cookies() {
			if id, ok := strings.CutPrefix(c.Name, cookiePrefix); ok {
				names = append(names, id)
			}
		}
		if len(names) == 1 {
			named = names[0]
		}
	}
	var hashes [][]byte
	for _, c := range r.Cookies() {
		if c.Name != LegacyCookie && c.Name != CookieName(named) || named == "" && c.Name != LegacyCookie {
			continue
		}
		hash := a.hash(c.Value)
		var owner string
		if err := a.db.QueryRowContext(r.Context(), `SELECT coalesce(account_id, '') FROM sessions WHERE hash = ?`, hash).Scan(&owner); err != nil && !errors.Is(err, sql.ErrNoRows) {
			slog.ErrorContext(r.Context(), "find session", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if c.Name == LegacyCookie && named != "" && owner != named {
			continue
		}
		hashes = append(hashes, hash)
		clearCookie(w, c.Name)
	}
	if len(hashes) == 0 && named != "" {
		clearCookie(w, CookieName(named))
	}
	if err := a.endSessions(r.Context(), hashes); err != nil {
		slog.ErrorContext(r.Context(), "revoke session", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// endSessions deletes sessions and closes their streams.
func (a *Auth) endSessions(ctx context.Context, hashes [][]byte) error {
	for _, hash := range hashes {
		if _, err := a.db.ExecContext(ctx, "DELETE FROM sessions WHERE hash=?", hash); err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
	}
	a.endStreams(hashes)
	return nil
}

// endAccountSessions ends every session of an account except keep.
func (a *Auth) endAccountSessions(ctx context.Context, accountID string, keep []byte) error {
	rows, err := a.db.QueryContext(ctx, `SELECT hash FROM sessions WHERE account_id = ?`, accountID)
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	var hashes [][]byte
	for rows.Next() {
		var hash []byte
		if err := rows.Scan(&hash); err != nil {
			rows.Close()
			return fmt.Errorf("read session: %w", err)
		}
		if keep == nil || string(hash) != string(keep) {
			hashes = append(hashes, hash)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	return a.endSessions(ctx, hashes)
}

// ValidPassword checks the length rules of SPEC §6.2 and answers the reason.
func ValidPassword(password string) error {
	if len([]rune(password)) < minPassword {
		return errors.New("password too short")
	}
	if len(password) > maxPassword {
		return errors.New("password too long")
	}
	return nil
}

// adoptPassword moves MT_PASSWORD_HASH into the first account once, and
// refuses to start when no account could log in (SPEC §6.4 step 11).
func (a *Auth) adoptPassword(ctx context.Context, envHash string) error {
	if envHash != "" {
		if _, err := bcrypt.Cost([]byte(envHash)); err != nil {
			return errors.New("invalid MT_PASSWORD_HASH")
		}
		result, err := a.db.ExecContext(ctx, `UPDATE accounts SET password_hash = ? WHERE admin AND password_hash IS NULL`, envHash)
		if err != nil {
			return fmt.Errorf("adopt MT_PASSWORD_HASH: %w", err)
		}
		if n, _ := result.RowsAffected(); n > 0 {
			slog.InfoContext(ctx, "moved MT_PASSWORD_HASH into the first account; it is not read again")
		} else {
			slog.WarnContext(ctx, "MT_PASSWORD_HASH is no longer read; remove it")
		}
	}
	var usable bool
	if err := a.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM accounts WHERE password_hash IS NOT NULL)`).Scan(&usable); err != nil {
		return fmt.Errorf("check account passwords: %w", err)
	}
	if !usable {
		return errors.New("no account has a password: set MT_PASSWORD_HASH or run scripts/manage.sh password")
	}
	return nil
}

// ErrNoAccount means the login names no account, or a disabled one.
var ErrNoAccount = errors.New("account not found")

// SetPassword replaces an account's password and ends all its sessions.
// It is the server command for an admin who forgot theirs (SPEC §14).
func SetPassword(ctx context.Context, db *sql.DB, login, password string) error {
	if err := ValidPassword(password); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin password change: %w", err)
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRowContext(ctx, `SELECT a.id FROM accounts acc JOIN actors a ON a.id = acc.actor_id
		WHERE a.login = ? AND a.deleted_at IS NULL AND acc.disabled_at IS NULL`, login).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoAccount
	}
	if err != nil {
		return fmt.Errorf("find account: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET password_hash = ? WHERE actor_id = ?`, string(hash), id); err != nil {
		return fmt.Errorf("store password: %w", err)
	}
	// Another process holds the streams; their watch notices within seconds.
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE account_id = ?`, id); err != nil {
		return fmt.Errorf("end sessions: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit password change: %w", err)
	}
	return nil
}
