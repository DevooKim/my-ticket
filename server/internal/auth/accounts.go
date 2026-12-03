package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	mtsync "my-ticket/server/internal/sync"
)

const (
	inviteLifetime = 7 * 24 * time.Hour
	resetLifetime  = 24 * time.Hour
	maxName        = 40
	// orchestratorInstructions is the seed text of the orchestrator bot
	// (migrations 00010 and 00015), given to every new account's own copy.
	orchestratorInstructions = "이 이슈를 하위 이슈로 나눠 다른 봇에게 맡기고, 결과를 확인해 합친다.\n" +
		"1. 이슈를 읽고 하위 이슈를 만든다: `mt issue create --project <키> --parent <이 이슈> --assign <봇> --status todo --title \"…\" --desc \"…\"`.\n" +
		"   맡길 봇은 `mt bot list`에서 고른다. `--model`은 모델을 비워 둔 봇에게만, `--effort`는 effort를 비워 둔 봇에게만 일의 크기에 맞춰 정한다.\n" +
		"   하위 이슈의 설명이 작업 지시서다. 순서가 필요하면 `--blocked-by`를 건다.\n" +
		"2. 하위 이슈를 다 만들었으면 턴을 끝낸다. 하위 이슈의 소식(확인 필요, 실패, 질문, 모두 완료)이 이 터미널에 들어온다.\n" +
		"3. 확인 필요가 오면 하위 브랜치를 보고 `mt approve KEY` 또는 `mt rework KEY \"의견\"`을 한다. 승인하면 하위 브랜치가 이 이슈의 브랜치에 머지된다.\n" +
		"4. 질문에는 `mt answer KEY \"답\"`으로 답한다. 답할 수 없으면 `mt ask`로 사람에게 묻는다.\n" +
		"5. 하위 이슈가 모두 완료되면 전체를 점검하고 `mt done --summary`를 부른다.\n" +
		"코드를 직접 고치지 않는다. 고칠 것이 있으면 하위 이슈를 만들거나 돌려보낸다. 하위 이슈의 하위 이슈는 만들지 않는다."
)

var loginPattern = regexp.MustCompile(`^[a-z0-9-]{2,31}$`)

// ValidLogin checks the login rule of SPEC §6.2.
func ValidLogin(login string) bool { return loginPattern.MatchString(login) }

// CleanName trims a person's display name and answers false when it breaks
// SPEC §6.2 (1 to 40 characters, no control characters).
func CleanName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	n := len([]rune(name))
	return name, n >= 1 && n <= maxName && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Accounts serves the account routes of SPEC §13.1 that need the change log:
// choosing a login and joining write synced actors and bots.
type Accounts struct {
	a     *Auth
	store *mtsync.Store
}

func (a *Auth) Accounts(store *mtsync.Store) *Accounts { return &Accounts{a: a, store: store} }

type me struct {
	account
	Inbox int `json:"inbox"`
}

func (x *Accounts) me(ctx context.Context, id string) (me, error) {
	acc, err := x.a.accountByID(ctx, id)
	if err != nil {
		return me{}, fmt.Errorf("read account: %w", err)
	}
	out := me{account: acc}
	if err := x.a.db.QueryRowContext(ctx, `SELECT count(*) FROM notices n
		LEFT JOIN issues i ON i.id = n.issue_id AND i.deleted_at IS NULL
		LEFT JOIN projects p ON p.id = COALESCE(i.project_id, n.project_id) AND p.deleted_at IS NULL
		WHERE n.account_id = ? AND n.resolved_at IS NULL AND n.deleted_at IS NULL
		AND p.id IS NOT NULL AND (n.type = 'added' OR i.id IS NOT NULL)`, id).Scan(&out.Inbox); err != nil {
		return me{}, fmt.Errorf("count inbox: %w", err)
	}
	return out, nil
}

// person answers the account of a request made by the person themself, with a
// session or their own token, not by a bot or a run.
func person(r *http.Request) (string, bool) {
	account := AccountID(r.Context())
	return account, account != "" && ActorID(r.Context()) == account && RunID(r.Context()) == ""
}

func fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	slog.ErrorContext(r.Context(), what, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// Me is GET /api/me, POST /api/me/login and POST /api/me/password.
func (x *Accounts) Me(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/me" && r.Method == http.MethodGet:
		account := AccountID(r.Context())
		if account == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		out, err := x.me(r.Context(), account)
		if err != nil {
			fail(w, r, "read me", err)
			return
		}
		jsonResponse(w, http.StatusOK, out)
	case r.URL.Path == "/api/me/login" && r.Method == http.MethodPost:
		x.chooseLogin(w, r)
	case r.URL.Path == "/api/me/password" && r.Method == http.MethodPost:
		x.changePassword(w, r)
	case r.URL.Path == "/api/me" || r.URL.Path == "/api/me/login" || r.URL.Path == "/api/me/password":
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	default:
		http.NotFound(w, r)
	}
}

func uniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// chooseLogin sets the login of an account that has none, once (SPEC §6.4 step 12).
func (x *Accounts) chooseLogin(w http.ResponseWriter, r *http.Request) {
	account, ok := person(r)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var body struct {
		Login string `json:"login"`
		Name  string `json:"name"`
	}
	if decode(w, r, &body) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	name, ok := CleanName(body.Name)
	if !ValidLogin(body.Login) {
		http.Error(w, "invalid login", http.StatusBadRequest)
		return
	}
	if !ok {
		http.Error(w, "invalid name", http.StatusBadRequest)
		return
	}
	var set bool
	err := x.store.Write(r.Context(), func(tx *sql.Tx) (bool, error) {
		result, err := tx.ExecContext(r.Context(), `UPDATE actors SET login = ?, name = ? WHERE id = ? AND login IS NULL`, body.Login, name, account)
		if err != nil {
			return false, err
		}
		if n, _ := result.RowsAffected(); n == 0 {
			return false, nil
		}
		set = true
		if _, err := mtsync.Record(r.Context(), tx, "actors", account, "put", "", account); err != nil {
			return false, err
		}
		return true, nil
	})
	if uniqueViolation(err) {
		http.Error(w, "login is already in use", http.StatusConflict)
		return
	}
	if err != nil {
		fail(w, r, "choose login", err)
		return
	}
	if !set {
		http.Error(w, "login is already set", http.StatusConflict)
		return
	}
	out, err := x.me(r.Context(), account)
	if err != nil {
		fail(w, r, "read me", err)
		return
	}
	jsonResponse(w, http.StatusOK, out)
}

// changePassword checks the current password under the login limit and ends
// the account's other sessions; the one making the change stays.
func (x *Accounts) changePassword(w http.ResponseWriter, r *http.Request) {
	account, ok := person(r)
	if !ok {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var body struct {
		Current  string `json:"current"`
		Password string `json:"password"`
	}
	if decode(w, r, &body) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := ValidPassword(body.Password); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	acc, err := x.a.accountByID(r.Context(), account)
	if err != nil {
		fail(w, r, "read account", err)
		return
	}
	login := ""
	if acc.Login != nil {
		login = *acc.Login
	}
	release, ok := x.a.limits.reserve(x.a.now(), &login)
	if !ok {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	if !x.a.checkPassword(acc, true, body.Current) {
		http.Error(w, "wrong password", http.StatusForbidden)
		return
	}
	release()
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		fail(w, r, "hash password", err)
		return
	}
	if _, err := x.a.db.ExecContext(r.Context(), `UPDATE accounts SET password_hash = ? WHERE actor_id = ?`, string(hash), account); err != nil {
		fail(w, r, "store password", err)
		return
	}
	var keep []byte
	if HasSession(r.Context()) {
		if found, ok := x.a.pickSession(r, account, x.a.now()); ok {
			keep = found.hash
		}
	}
	if err := x.a.endAccountSessions(r.Context(), account, keep); err != nil {
		fail(w, r, "end sessions", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type accountSummary struct {
	ID        string  `json:"id"`
	Login     *string `json:"login"`
	Name      string  `json:"name"`
	Admin     bool    `json:"admin"`
	Disabled  bool    `json:"disabled"`
	CreatedAt string  `json:"created_at"`
}

type inviteSummary struct {
	ID        string `json:"id"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
}

type accountList struct {
	Accounts []accountSummary `json:"accounts"`
	Invites  []inviteSummary  `json:"invites"`
}

// Admin serves /api/accounts and its sub-routes, for the admin only (SPEC §13.1).
func (x *Accounts) Admin(w http.ResponseWriter, r *http.Request) {
	admin, ok := person(r)
	if ok {
		acc, err := x.a.accountByID(r.Context(), admin)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			fail(w, r, "read account", err)
			return
		}
		ok = err == nil && acc.Admin
	}
	if !ok {
		http.Error(w, "only the admin can manage accounts", http.StatusForbidden)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/accounts"), "/")
	switch {
	case len(parts) == 1 && parts[0] == "" && r.Method == http.MethodGet:
		x.list(w, r)
	case len(parts) == 2 && parts[1] == "invites" && r.Method == http.MethodPost:
		x.createLink(w, r, admin, "invite", "")
	case len(parts) == 3 && parts[1] == "invites" && r.Method == http.MethodDelete:
		x.cancelInvite(w, r, parts[2])
	case len(parts) == 3 && parts[2] == "reset-link" && r.Method == http.MethodPost:
		x.createLink(w, r, admin, "reset", parts[1])
	case len(parts) == 3 && (parts[2] == "disable" || parts[2] == "enable") && r.Method == http.MethodPost:
		x.setDisabled(w, r, admin, parts[1], parts[2] == "disable")
	default:
		http.NotFound(w, r)
	}
}

func (x *Accounts) list(w http.ResponseWriter, r *http.Request) {
	out := accountList{Accounts: []accountSummary{}, Invites: []inviteSummary{}}
	rows, err := x.a.db.QueryContext(r.Context(), `SELECT a.id, a.login, a.name, acc.admin, acc.disabled_at IS NOT NULL, acc.created_at
		FROM accounts acc JOIN actors a ON a.id = acc.actor_id WHERE a.deleted_at IS NULL ORDER BY acc.admin DESC, acc.created_at, a.id`)
	if err != nil {
		fail(w, r, "list accounts", err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var s accountSummary
		var login sql.NullString
		if err := rows.Scan(&s.ID, &login, &s.Name, &s.Admin, &s.Disabled, &s.CreatedAt); err != nil {
			fail(w, r, "read account", err)
			return
		}
		if login.Valid {
			s.Login = &login.String
		}
		out.Accounts = append(out.Accounts, s)
	}
	if err := rows.Err(); err != nil {
		fail(w, r, "list accounts", err)
		return
	}
	invites, err := x.a.db.QueryContext(r.Context(), `SELECT id, created_at, expires_at FROM account_links
		WHERE kind = 'invite' AND used_at IS NULL AND deleted_at IS NULL AND expires_at > ? ORDER BY created_at, id`, x.a.stamp(x.a.now()))
	if err != nil {
		fail(w, r, "list invites", err)
		return
	}
	defer invites.Close()
	for invites.Next() {
		var s inviteSummary
		if err := invites.Scan(&s.ID, &s.CreatedAt, &s.ExpiresAt); err != nil {
			fail(w, r, "read invite", err)
			return
		}
		out.Invites = append(out.Invites, s)
	}
	if err := invites.Err(); err != nil {
		fail(w, r, "list invites", err)
		return
	}
	jsonResponse(w, http.StatusOK, out)
}

func (a *Auth) stamp(t time.Time) string { return t.UTC().Format(sessionTimeFormat) }

// createLink makes an invite, or a reset link for one account. The secret is
// in the answer once; the server keeps only its hash (SPEC §13.1).
func (x *Accounts) createLink(w http.ResponseWriter, r *http.Request, admin, kind, account string) {
	value, err := secret()
	if err != nil {
		fail(w, r, "generate link", err)
		return
	}
	id, err := uuid.NewV7()
	if err != nil {
		fail(w, r, "generate link ID", err)
		return
	}
	now := x.a.now()
	lifetime, path := inviteLifetime, "/join#"
	if kind == "reset" {
		lifetime, path = resetLifetime, "/reset#"
	}
	expires := x.a.stamp(now.Add(lifetime))
	var target any
	if account != "" {
		target = account
	}
	tx, err := x.a.db.BeginTx(r.Context(), nil)
	if err != nil {
		fail(w, r, "begin link", err)
		return
	}
	defer tx.Rollback()
	if kind == "reset" {
		var found bool
		if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM accounts acc JOIN actors a ON a.id = acc.actor_id WHERE acc.actor_id = ? AND a.deleted_at IS NULL)`, account).Scan(&found); err != nil {
			fail(w, r, "find account", err)
			return
		}
		if !found {
			http.Error(w, "account not found", http.StatusNotFound)
			return
		}
		// Only the newest reset link of an account works.
		if _, err := tx.ExecContext(r.Context(), `UPDATE account_links SET deleted_at = ? WHERE kind = 'reset' AND account_id = ? AND used_at IS NULL AND deleted_at IS NULL`, x.a.stamp(now), account); err != nil {
			fail(w, r, "cancel reset links", err)
			return
		}
	}
	if _, err := tx.ExecContext(r.Context(), `INSERT INTO account_links (id, kind, hash, account_id, created_by, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id.String(), kind, x.a.hash(value), target, admin, x.a.stamp(now), expires); err != nil {
		fail(w, r, "store link", err)
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, r, "commit link", err)
		return
	}
	out := map[string]string{"url": path + value, "expires_at": expires}
	if kind == "invite" {
		out["id"] = id.String()
	}
	jsonResponse(w, http.StatusCreated, out)
}

func (x *Accounts) cancelInvite(w http.ResponseWriter, r *http.Request, id string) {
	result, err := x.a.db.ExecContext(r.Context(), `UPDATE account_links SET deleted_at = ? WHERE id = ? AND kind = 'invite' AND used_at IS NULL AND deleted_at IS NULL`, x.a.stamp(x.a.now()), id)
	if err != nil {
		fail(w, r, "cancel invite", err)
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		http.Error(w, "invite not found", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setDisabled blocks or unblocks an account. Its sessions' streams close now;
// token and runner streams close at their next check (SPEC §13.1).
func (x *Accounts) setDisabled(w http.ResponseWriter, r *http.Request, admin, account string, disable bool) {
	if account == admin {
		http.Error(w, "the admin cannot disable their own account", http.StatusBadRequest)
		return
	}
	var value any
	if disable {
		value = x.a.stamp(x.a.now())
	}
	result, err := x.a.db.ExecContext(r.Context(), `UPDATE accounts SET disabled_at = CASE WHEN ? IS NULL THEN NULL ELSE coalesce(disabled_at, ?) END
		WHERE actor_id = ? AND actor_id IN (SELECT id FROM actors WHERE deleted_at IS NULL)`, value, value, account)
	if err != nil {
		fail(w, r, "disable account", err)
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		http.Error(w, "account not found", http.StatusNotFound)
		return
	}
	if disable {
		rows, err := x.a.db.QueryContext(r.Context(), `SELECT hash FROM sessions WHERE account_id = ?`, account)
		if err != nil {
			fail(w, r, "list sessions", err)
			return
		}
		var hashes [][]byte
		for rows.Next() {
			var hash []byte
			if err := rows.Scan(&hash); err != nil {
				rows.Close()
				fail(w, r, "read session", err)
				return
			}
			hashes = append(hashes, hash)
		}
		rows.Close()
		x.a.endStreams(hashes)
	}
	w.WriteHeader(http.StatusNoContent)
}

// errBadLink answers every link that cannot be used the same way, so the
// answer does not tell a used, expired or cancelled link from a made-up one.
var errBadLink = errors.New("link is invalid or expired")

type link struct {
	id, account, inviter, login string
}

// openLink finds a usable link of the kind. A reset link of a disabled or
// removed account is not usable.
func (a *Auth) openLink(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, kind, token string) (link, error) {
	var l link
	var account, login sql.NullString
	err := q.QueryRowContext(ctx, `SELECT l.id, l.account_id, c.name, t.login FROM account_links l
		JOIN actors c ON c.id = l.created_by
		LEFT JOIN actors t ON t.id = l.account_id
		LEFT JOIN accounts acc ON acc.actor_id = l.account_id
		WHERE l.hash = ? AND l.kind = ? AND l.used_at IS NULL AND l.deleted_at IS NULL AND l.expires_at > ?
		AND (l.kind = 'invite' OR (t.deleted_at IS NULL AND acc.disabled_at IS NULL AND t.id IS NOT NULL))`,
		a.hash(token), kind, a.stamp(a.now())).Scan(&l.id, &account, &l.inviter, &login)
	if errors.Is(err, sql.ErrNoRows) {
		return link{}, errBadLink
	}
	if err != nil {
		return link{}, fmt.Errorf("find link: %w", err)
	}
	l.account, l.login = account.String, login.String
	return l, nil
}

// checkLink reserves a slot of the server-wide limit and opens the link. It
// answers whether the caller should go on; when not, it has answered.
func (x *Accounts) checkLink(w http.ResponseWriter, r *http.Request, kind, token string) (link, func(), bool) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return link{}, nil, false
	}
	release, ok := x.a.limits.reserve(x.a.now(), nil)
	if !ok {
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return link{}, nil, false
	}
	l, err := x.a.openLink(r.Context(), x.a.db, kind, token)
	if errors.Is(err, errBadLink) {
		http.Error(w, errBadLink.Error(), http.StatusNotFound)
		return link{}, nil, false
	}
	if err != nil {
		release()
		fail(w, r, "open link", err)
		return link{}, nil, false
	}
	return l, release, true
}

// Join serves POST /api/join/check and POST /api/join (SPEC §13.1).
func (x *Accounts) Join(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Token    string `json:"token"`
		Login    string `json:"login"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if decode(w, r, &body) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	l, release, ok := x.checkLink(w, r, "invite", body.Token)
	if !ok {
		return
	}
	release()
	if r.URL.Path == "/api/join/check" {
		jsonResponse(w, http.StatusOK, map[string]string{"inviter": l.inviter})
		return
	}
	name, nameOK := CleanName(body.Name)
	switch {
	case !ValidLogin(body.Login):
		http.Error(w, "invalid login", http.StatusBadRequest)
		return
	case !nameOK:
		http.Error(w, "invalid name", http.StatusBadRequest)
		return
	}
	if err := ValidPassword(body.Password); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		fail(w, r, "hash password", err)
		return
	}
	account, err := uuid.NewV7()
	if err != nil {
		fail(w, r, "generate account ID", err)
		return
	}
	var used bool
	err = x.store.Write(r.Context(), func(tx *sql.Tx) (bool, error) {
		// The link may have been used since it was checked.
		if _, err := x.a.openLink(r.Context(), tx, "invite", body.Token); err != nil {
			used = errors.Is(err, errBadLink)
			return false, err
		}
		return true, x.createAccount(r.Context(), tx, account.String(), body.Login, name, string(hash), l.id)
	})
	switch {
	case used:
		http.Error(w, errBadLink.Error(), http.StatusNotFound)
		return
	case uniqueViolation(err):
		http.Error(w, "login is already in use", http.StatusConflict)
		return
	case err != nil:
		fail(w, r, "join", err)
		return
	}
	if err := x.a.startSession(r.Context(), w, account.String()); err != nil {
		fail(w, r, "start session", err)
		return
	}
	out, err := x.me(r.Context(), account.String())
	if err != nil {
		fail(w, r, "read me", err)
		return
	}
	jsonResponse(w, http.StatusCreated, out)
}

// createAccount writes the person, the account, its two seed bots and its
// max_running, and marks the invite used, in one transaction (SPEC §6.3). The bots wait
// without a runner until the account registers its first one.
func (x *Accounts) createAccount(ctx context.Context, tx *sql.Tx, id, login, name, hash, invite string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO actors (id, kind, name, login) VALUES (?, 'human', ?, ?)`, id, name, login); err != nil {
		return fmt.Errorf("create person: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO accounts (actor_id, password_hash, admin, created_at) VALUES (?, ?, 0, ?)`, id, hash, x.a.stamp(x.a.now())); err != nil {
		return fmt.Errorf("create account: %w", err)
	}
	if _, err := mtsync.Record(ctx, tx, "actors", id, "put", "", id); err != nil {
		return err
	}
	for _, bot := range []struct{ name, role, instructions string }{
		{"claude-opus", "worker", ""},
		{"orchestrator", "orchestrator", orchestratorInstructions},
	} {
		botID, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("generate bot ID: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO actors (id, kind, name, owner_id) VALUES (?, 'bot', ?, ?)`, botID.String(), bot.name, id); err != nil {
			return fmt.Errorf("create bot: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO bots (actor_id, ade, model, role, scope, instructions) VALUES (?, 'claude', 'opus', ?, 'commit', ?)`,
			botID.String(), bot.role, bot.instructions); err != nil {
			return fmt.Errorf("create bot: %w", err)
		}
		for _, entity := range []string{"actors", "bots"} {
			if _, err := mtsync.Record(ctx, tx, entity, botID.String(), "put", "", id); err != nil {
				return err
			}
		}
	}
	setting, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate setting ID: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (id, account_id, key, value) VALUES (?, ?, 'max_running', '2')`, setting.String(), id); err != nil {
		return fmt.Errorf("create settings: %w", err)
	}
	if _, err := mtsync.Record(ctx, tx, "settings", setting.String(), "put", "", id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE account_links SET used_at = ?, account_id = ? WHERE id = ?`, x.a.stamp(x.a.now()), id, invite); err != nil {
		return fmt.Errorf("use invite: %w", err)
	}
	return nil
}

// Reset serves POST /api/reset/check and POST /api/reset (SPEC §13.1). A new
// password ends every session of the account.
func (x *Accounts) Reset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if decode(w, r, &body) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	l, release, ok := x.checkLink(w, r, "reset", body.Token)
	if !ok {
		return
	}
	release()
	if r.URL.Path == "/api/reset/check" {
		jsonResponse(w, http.StatusOK, map[string]string{"login": l.login})
		return
	}
	if err := ValidPassword(body.Password); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		fail(w, r, "hash password", err)
		return
	}
	tx, err := x.a.db.BeginTx(r.Context(), nil)
	if err != nil {
		fail(w, r, "begin reset", err)
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(r.Context(), `UPDATE account_links SET used_at = ? WHERE id = ? AND used_at IS NULL AND deleted_at IS NULL`, x.a.stamp(x.a.now()), l.id)
	if err != nil {
		fail(w, r, "use reset link", err)
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		http.Error(w, errBadLink.Error(), http.StatusNotFound)
		return
	}
	if _, err := tx.ExecContext(r.Context(), `UPDATE accounts SET password_hash = ? WHERE actor_id = ?`, string(hash), l.account); err != nil {
		fail(w, r, "store password", err)
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, r, "commit reset", err)
		return
	}
	if err := x.a.endAccountSessions(r.Context(), l.account, nil); err != nil {
		fail(w, r, "end sessions", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
