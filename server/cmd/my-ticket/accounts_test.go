package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

const (
	adminPassword = "first-password"
	sessionKey    = "0123456789abcdef0123456789abcdef"
	claudeOpus    = "01938240-6c00-7000-8000-000000000002"
)

// safeBuffer collects log lines written from handler goroutines.
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type accountsFixture struct {
	t       *testing.T
	conn    *sql.DB
	auth    *auth.Auth
	server  *httptest.Server
	envHash string
	logs    *safeBuffer
	// seen keeps every response body, to check that no secret left the server.
	seen []string
}

// creds is what one request carries: cookies, a bearer token and the account it names.
type creds struct {
	cookies []*http.Cookie
	token   string
	account string
	query   bool
}

func passwordHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

func captureLogs(t *testing.T) *safeBuffer {
	t.Helper()
	logs := &safeBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

// newAccountsFixture serves a database that is already migrated, as a server
// started with MT_PASSWORD_HASH for the admin password.
func newAccountsFixture(t *testing.T, conn *sql.DB) *accountsFixture {
	t.Helper()
	f := &accountsFixture{t: t, conn: conn, envHash: passwordHash(t, adminPassword), logs: captureLogs(t)}
	f.start()
	return f
}

// start (re)starts the server on the same database, like a new process.
func (f *accountsFixture) start() {
	f.t.Helper()
	if f.server != nil {
		f.server.Close()
	}
	a, err := auth.New(f.t.Context(), f.conn, f.envHash, sessionKey)
	if err != nil {
		f.t.Fatal(err)
	}
	a.SetStreamCheck(50 * time.Millisecond)
	f.auth = a
	router, _, runners := newRouter(f.conn, mtsync.New(f.conn), a, f.t.TempDir(), testBuild)
	ctx, cancel := context.WithCancel(context.Background())
	go runners.Run(ctx)
	f.server = httptest.NewServer(router)
	f.t.Cleanup(func() { f.server.Close(); cancel() })
}

func (f *accountsFixture) call(c creds, method, path string, body any) (int, string, []*http.Cookie) {
	f.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	target := f.server.URL + path
	if c.account != "" && c.query {
		target += map[bool]string{true: "&", false: "?"}[strings.Contains(path, "?")] + "account=" + url.QueryEscape(c.account)
	}
	req, err := http.NewRequestWithContext(f.t.Context(), method, target, reader)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, cookie := range c.cookies {
		req.AddCookie(cookie)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.account != "" && !c.query {
		req.Header.Set(auth.AccountHeader, c.account)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	// Only the answers that make a link or token carry its secret, once.
	if !(method == http.MethodPost && (path == "/api/accounts/invites" || strings.HasSuffix(path, "/reset-link") || path == "/api/tokens" || path == "/api/runners")) {
		f.seen = append(f.seen, string(out))
	}
	return resp.StatusCode, string(out), resp.Cookies()
}

func (f *accountsFixture) expect(c creds, method, path string, body any, status int) string {
	f.t.Helper()
	got, out, _ := f.call(c, method, path, body)
	if got != status {
		f.t.Fatalf("%s %s: %d, want %d: %s", method, path, got, status, out)
	}
	return out
}

type meBody struct {
	ID    string  `json:"id"`
	Login *string `json:"login"`
	Name  string  `json:"name"`
	Admin bool    `json:"admin"`
	Inbox int     `json:"inbox"`
}

// login signs in and answers the session cookie and the account.
func (f *accountsFixture) login(login, password string) (*http.Cookie, meBody) {
	f.t.Helper()
	status, out, cookies := f.call(creds{}, http.MethodPost, "/api/login", map[string]string{"login": login, "password": password})
	if status != http.StatusOK || len(cookies) != 1 {
		f.t.Fatalf("login %q: %d %s", login, status, out)
	}
	var me meBody
	if err := json.Unmarshal([]byte(out), &me); err != nil {
		f.t.Fatal(err)
	}
	if cookies[0].Name != auth.CookieName(me.ID) || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		f.t.Fatalf("session cookie %+v", cookies[0])
	}
	return cookies[0], me
}

func secretOf(link string) string {
	_, secret, _ := strings.Cut(link, "#")
	return secret
}

// invite makes an invite as the admin and answers its secret and id.
func (f *accountsFixture) invite(admin *http.Cookie) (secret, id string) {
	f.t.Helper()
	var out struct{ ID, URL string }
	if err := json.Unmarshal([]byte(f.expect(creds{cookies: []*http.Cookie{admin}}, http.MethodPost, "/api/accounts/invites", nil, http.StatusCreated)), &out); err != nil {
		f.t.Fatal(err)
	}
	if !strings.HasPrefix(out.URL, "/join#") {
		f.t.Fatalf("invite url %q", out.URL)
	}
	return secretOf(out.URL), out.ID
}

// join makes an account through an invite and answers its session cookie and id.
func (f *accountsFixture) join(admin *http.Cookie, login, password string) (*http.Cookie, string) {
	f.t.Helper()
	secret, _ := f.invite(admin)
	status, out, cookies := f.call(creds{}, http.MethodPost, "/api/join", map[string]string{"token": secret, "login": login, "name": "민지", "password": password})
	if status != http.StatusCreated || len(cookies) != 1 {
		f.t.Fatalf("join: %d %s", status, out)
	}
	var me meBody
	if err := json.Unmarshal([]byte(out), &me); err != nil || me.Login == nil || *me.Login != login || me.Admin {
		f.t.Fatalf("joined account %s", out)
	}
	return cookies[0], me.ID
}

func (f *accountsFixture) token(c creds, actor string) string {
	f.t.Helper()
	var out struct{ Token string }
	if err := json.Unmarshal([]byte(f.expect(c, http.MethodPost, "/api/tokens", map[string]string{"actor_id": actor}, http.StatusCreated)), &out); err != nil {
		f.t.Fatal(err)
	}
	return out.Token
}

func (f *accountsFixture) runner(c creds) (id, token string) {
	f.t.Helper()
	var out struct{ ID, Token string }
	if err := json.Unmarshal([]byte(f.expect(c, http.MethodPost, "/api/runners", map[string]string{"name": "mac"}, http.StatusCreated)), &out); err != nil {
		f.t.Fatal(err)
	}
	return out.ID, out.Token
}

// bootstrap is what every account's bootstrap holds.
func (f *accountsFixture) bootstrap() string {
	f.t.Helper()
	accounts, err := f.conn.QueryContext(f.t.Context(), `SELECT actor_id FROM accounts ORDER BY actor_id`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer accounts.Close()
	var out strings.Builder
	for accounts.Next() {
		var account string
		if err := accounts.Scan(&account); err != nil {
			f.t.Fatal(err)
		}
		snapshot, err := mtsync.New(f.conn).Bootstrap(f.t.Context(), account)
		if err != nil {
			f.t.Fatal(err)
		}
		data, err := json.Marshal(snapshot)
		if err != nil {
			f.t.Fatal(err)
		}
		out.Write(data)
	}
	return out.String()
}

// noSecrets checks responses, the change log, a bootstrap and the logs for
// password hashes and link or password values.
func (f *accountsFixture) noSecrets(values ...string) {
	f.t.Helper()
	rows, err := f.conn.QueryContext(f.t.Context(), `SELECT password_hash FROM accounts WHERE password_hash IS NOT NULL`)
	if err != nil {
		f.t.Fatal(err)
	}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			f.t.Fatal(err)
		}
		values = append(values, hash)
	}
	rows.Close()
	var changes strings.Builder
	logged, err := f.conn.QueryContext(f.t.Context(), `SELECT row FROM changes`)
	if err != nil {
		f.t.Fatal(err)
	}
	for logged.Next() {
		var row string
		if err := logged.Scan(&row); err != nil {
			f.t.Fatal(err)
		}
		changes.WriteString(row)
	}
	logged.Close()
	places := map[string]string{"change log": changes.String(), "bootstrap": f.bootstrap(), "logs": f.logs.String(), "responses": strings.Join(f.seen, "\n")}
	for where, text := range places {
		for _, value := range append(values, "$2a$", "password_hash", f.envHash) {
			if value != "" && strings.Contains(text, value) {
				f.t.Fatalf("%s contains a secret %q", where, value)
			}
		}
	}
}

// streamEnds dials a stream and answers a channel closed when the server ends it.
func (f *accountsFixture) streamEnds(path string, c creds) <-chan struct{} {
	f.t.Helper()
	headers := http.Header{}
	for _, cookie := range c.cookies {
		headers.Add("Cookie", cookie.Name+"="+cookie.Value)
	}
	if c.token != "" {
		headers.Set("Authorization", "Bearer "+c.token)
	}
	target := "ws" + strings.TrimPrefix(f.server.URL, "http") + path
	if c.account != "" {
		target += "&account=" + c.account
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	ws, _, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		cancel()
		f.t.Fatalf("dial %s: %v", path, err)
	}
	ended := make(chan struct{})
	go func() {
		defer cancel()
		defer close(ended)
		defer ws.CloseNow()
		for {
			if _, _, err := ws.Read(ctx); err != nil {
				return
			}
		}
	}()
	return ended
}

func waitEnded(t *testing.T, name string, ended <-chan struct{}) {
	t.Helper()
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s stream stayed open", name)
	}
}

func freshDatabase(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "my-ticket.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func sessionHash(value string) []byte {
	h := hmac.New(sha256.New, []byte(sessionKey))
	h.Write([]byte(value))
	return h.Sum(nil)
}

// A 0.1.0 database (the v0.1.0 tag stops at migration 00017) with data, a browser session, API
// tokens and a runner keeps working on the new server; the first account logs
// in with the password alone, chooses a login, and uses it after a restart.
func TestUpgradeFromOneAccountDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "my-ticket.db")
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateTo(t.Context(), old, 17); err != nil {
		t.Fatal(err)
	}
	const (
		project = "01a00000-0000-7000-8000-000000000001"
		issue   = "01a00000-0000-7000-8000-000000000002"
		runner  = "01a00000-0000-7000-8000-000000000003"
	)
	oldCookie, personToken, botToken, runnerToken := rand.Text(), rand.Text(), rand.Text(), rand.Text()
	for _, step := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO projects (id, name, key, color) VALUES (?, '웹 앱', 'WEB', 'blue')`, []any{project}},
		{`INSERT INTO issues (id, project_id, number, title, reviewer_id, created_by) VALUES (?, ?, 1, '목록 이미지 늦게 뜸', ?, ?)`, []any{issue, project, mutate.SeedActorID, mutate.SeedActorID}},
		{`INSERT INTO sessions (id, hash, expires_at) VALUES ('01a00000-0000-7000-8000-000000000010', ?, '2999-01-01T00:00:00.000Z')`, []any{sessionHash(oldCookie)}},
		{`INSERT INTO api_tokens (id, hash, actor_id) VALUES ('01a00000-0000-7000-8000-000000000011', ?, ?)`, []any{sessionHash(personToken), mutate.SeedActorID}},
		{`INSERT INTO api_tokens (id, hash, actor_id) VALUES ('01a00000-0000-7000-8000-000000000012', ?, ?)`, []any{sessionHash(botToken), claudeOpus}},
		{`INSERT INTO runners (id, name, tool, ades, version, token_hash) VALUES (?, 'mac', 'herdr', '["claude"]', '0.1.0', ?)`, []any{runner, sessionHash(runnerToken)}},
		{`INSERT INTO labels (id, name, color) VALUES ('01a00000-0000-7000-8000-000000000020', '버그', 'red')`, nil},
		{`INSERT INTO issue_labels (id, issue_id, label_id) VALUES ('01a00000-0000-7000-8000-000000000021', ?, '01a00000-0000-7000-8000-000000000020')`, []any{issue}},
		{`INSERT INTO notices (id, type, issue_id, body, created_at) VALUES ('01a00000-0000-7000-8000-000000000022', 'review', ?, '확인', '2026-01-01T00:00:00.000Z')`, []any{issue}},
	} {
		if _, err := old.ExecContext(t.Context(), step.query, step.args...); err != nil {
			t.Fatal(err)
		}
	}
	// A device that synced on 0.1.0 holds the last seq of the old log.
	var oldSince int64
	if err := old.QueryRowContext(t.Context(), `SELECT max(seq) FROM changes`).Scan(&oldSince); err != nil || oldSince == 0 {
		t.Fatalf("old log: %d %v", oldSince, err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	f := newAccountsFixture(t, conn)
	if !strings.Contains(f.logs.String(), "moved MT_PASSWORD_HASH into the first account") {
		t.Fatalf("no log line for the adopted password: %s", f.logs.String())
	}

	stillWorks := func() {
		t.Helper()
		legacy := creds{cookies: []*http.Cookie{{Name: auth.LegacyCookie, Value: oldCookie}}}
		if out := f.expect(legacy, http.MethodGet, "/api/sync/bootstrap", nil, http.StatusOK); !strings.Contains(out, "목록 이미지 늦게 뜸") {
			t.Fatal("the old session does not see the old data")
		}
		f.expect(creds{token: personToken}, http.MethodGet, "/api/v1/issues/WEB-1", nil, http.StatusOK)
		f.expect(creds{token: botToken}, http.MethodGet, "/api/sync/changes?since=0", nil, http.StatusOK)
		f.expect(creds{token: runnerToken}, http.MethodGet, "/api/runner", nil, http.StatusOK)
	}
	stillWorks()

	// That device goes on from its cursor: every change of the upgrade reaches
	// it and none is skipped, since the old log is the first account's (SPEC
	// §6.4 step 10). The old browser's session reads the same.
	var upgraded, unscoped int64
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*), count(*) FILTER (WHERE project_id IS NULL AND account_id IS NULL)
		FROM changes WHERE seq > ?`, oldSince).Scan(&upgraded, &unscoped); err != nil || unscoped != 0 {
		t.Fatalf("changes after the upgrade: %d without a scope, %v", unscoped, err)
	}
	for _, c := range []creds{{token: personToken}, {cookies: []*http.Cookie{{Name: auth.LegacyCookie, Value: oldCookie}}}} {
		var page mtsync.Page
		if err := json.Unmarshal([]byte(f.expect(c, http.MethodGet, fmt.Sprintf("/api/sync/changes?since=%d", oldSince), nil, http.StatusOK)), &page); err != nil {
			t.Fatal(err)
		}
		entities := map[string]bool{}
		for i, change := range page.Changes {
			entities[change.Entity] = true
			if change.Seq != oldSince+1+int64(i) {
				t.Fatalf("the old device skipped to %d after %d changes", change.Seq, i)
			}
		}
		if page.Resync || int64(len(page.Changes)) != upgraded || !entities["project_members"] || !entities["labels"] || !entities["settings"] {
			t.Fatalf("the old device after the upgrade: %d of %d changes, %v, resync %v", len(page.Changes), upgraded, entities, page.Resync)
		}
	}

	// The first account owns what there was and goes on using it (MY-83).
	var label string
	if err := conn.QueryRowContext(t.Context(), `SELECT l.id FROM issue_labels il JOIN labels l ON l.id = il.label_id
		WHERE il.issue_id = ? AND il.deleted_at IS NULL AND l.deleted_at IS NULL AND l.project_id = ?`, issue, project).Scan(&label); err != nil {
		t.Fatalf("the issue lost its label: %v", err)
	}
	var inbox meBody
	if err := json.Unmarshal([]byte(f.expect(creds{token: personToken}, http.MethodGet, "/api/me", nil, http.StatusOK)), &inbox); err != nil || inbox.Inbox != 1 {
		t.Fatalf("inbox after the upgrade: %+v %v", inbox, err)
	}
	for _, m := range []map[string]any{
		{"name": "label.update", "args": map[string]any{"id": label, "patch": map[string]any{"color": "blue"}}},
		{"name": "notice.read", "args": map[string]any{"id": "01a00000-0000-7000-8000-000000000022"}},
		{"name": "setting.set", "args": map[string]any{"key": "max_running", "value": 3}},
		{"name": "issue.update", "args": map[string]any{"id": issue, "patch": map[string]any{"assignee_id": claudeOpus}}},
		{"name": "project.update", "args": map[string]any{"id": project, "patch": map[string]any{"name": "웹"}}},
	} {
		id, err := uuid.NewV7()
		if err != nil {
			t.Fatal(err)
		}
		m["id"] = id.String()
		out := f.expect(creds{token: personToken}, http.MethodPost, "/api/mutations", map[string]any{"mutations": []any{m}}, http.StatusOK)
		if !strings.Contains(out, `"ok":true`) {
			t.Fatalf("%s after the upgrade: %s", m["name"], out)
		}
	}

	cookie, me := f.login("", adminPassword)
	if me.ID != mutate.SeedActorID || me.Login != nil || !me.Admin || me.Name != "나" {
		t.Fatalf("first login: %+v", me)
	}
	session := creds{cookies: []*http.Cookie{cookie}}
	f.expect(session, http.MethodPost, "/api/me/login", map[string]string{"login": "Bad Name", "name": "민수"}, http.StatusBadRequest)
	f.expect(session, http.MethodPost, "/api/me/login", map[string]string{"login": "minsu", "name": "민수"}, http.StatusOK)
	f.expect(session, http.MethodPost, "/api/me/login", map[string]string{"login": "minsu2", "name": "민수"}, http.StatusConflict)
	var logged int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM changes WHERE entity = 'actors' AND entity_id = ? AND json_extract(row, '$.login') = 'minsu'`, mutate.SeedActorID).Scan(&logged); err != nil || logged != 1 {
		t.Fatalf("login not in the change log: %d %v", logged, err)
	}

	// MT_PASSWORD_HASH stays in .env after the upgrade: it is ignored with a warning.
	f.start()
	if !strings.Contains(f.logs.String(), "MT_PASSWORD_HASH is no longer read; remove it") {
		t.Fatal("no warning for a leftover MT_PASSWORD_HASH")
	}
	f.expect(creds{}, http.MethodPost, "/api/login", map[string]string{"login": "", "password": adminPassword}, http.StatusUnauthorized)
	cookie, me = f.login("minsu", adminPassword)
	if me.Login == nil || *me.Login != "minsu" || me.Name != "민수" {
		t.Fatalf("login after restart: %+v", me)
	}
	f.expect(creds{cookies: []*http.Cookie{cookie}}, http.MethodGet, "/api/me", nil, http.StatusOK)
	stillWorks()
	f.noSecrets(adminPassword, oldCookie, personToken, botToken, runnerToken)
}

func TestServerStartsWithoutAPassword(t *testing.T) {
	conn := freshDatabase(t)
	if _, err := auth.New(t.Context(), conn, "", sessionKey); err != nil {
		t.Fatalf("a personal server needs no password: %v", err)
	}
	if _, err := auth.New(t.Context(), conn, "not-a-hash", sessionKey); err == nil {
		t.Fatal("accepted an invalid MT_PASSWORD_HASH")
	}
	if _, err := auth.New(t.Context(), conn, passwordHash(t, adminPassword), sessionKey); err != nil {
		t.Fatal(err)
	}
	// Once the password is in the database, the variable is not needed.
	if _, err := auth.New(t.Context(), conn, "", sessionKey); err != nil {
		t.Fatal(err)
	}
}

// Every link that cannot be used gets the same answer, so a caller cannot
// tell whether a link ever existed.
func TestInviteLinks(t *testing.T) {
	f := newAccountsFixture(t, freshDatabase(t))
	admin, _ := f.login("", adminPassword)
	adminSession := creds{cookies: []*http.Cookie{admin}}

	secret, _ := f.invite(admin)
	var check struct{ Inviter string }
	if err := json.Unmarshal([]byte(f.expect(creds{}, http.MethodPost, "/api/join/check", map[string]string{"token": secret}, http.StatusOK)), &check); err != nil || check.Inviter != "나" {
		t.Fatalf("invite check: %+v %v", check, err)
	}
	for _, tc := range []struct {
		body   map[string]string
		status int
		reason string
	}{
		{map[string]string{"token": secret, "login": "Minji", "name": "민지", "password": "password-2"}, 400, "invalid login"},
		{map[string]string{"token": secret, "login": "minji", "name": " ", "password": "password-2"}, 400, "invalid name"},
		{map[string]string{"token": secret, "login": "minji", "name": "민지", "password": "short"}, 400, "password too short"},
		{map[string]string{"token": secret, "login": "minji", "name": "민지", "password": strings.Repeat("가", 25)}, 400, "password too long"},
	} {
		if status, out, _ := f.call(creds{}, http.MethodPost, "/api/join", tc.body); status != tc.status || strings.TrimSpace(out) != tc.reason {
			t.Fatalf("join %v: %d %s", tc.body, status, out)
		}
	}
	status, out, cookies := f.call(creds{}, http.MethodPost, "/api/join", map[string]string{"token": secret, "login": "minji", "name": "민지", "password": "password-2"})
	if status != http.StatusCreated || len(cookies) != 1 {
		t.Fatalf("join: %d %s", status, out)
	}
	minji := cookies[0]
	var me meBody
	if err := json.Unmarshal([]byte(f.expect(creds{cookies: []*http.Cookie{minji}}, http.MethodGet, "/api/me", nil, http.StatusOK)), &me); err != nil || me.Login == nil || *me.Login != "minji" || me.Admin || me.Name != "민지" {
		t.Fatalf("joined account: %+v %v", me, err)
	}
	if _, again := f.login("minji", "password-2"); again.ID != me.ID {
		t.Fatal("login reached another account")
	}
	// The account gets its own seed bots, without a runner, in the change log.
	var bots, logged int
	if err := f.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM bots b JOIN actors a ON a.id = b.actor_id WHERE a.owner_id = ? AND b.runner_id IS NULL AND a.name IN ('claude-opus', 'orchestrator')`, me.ID).Scan(&bots); err != nil || bots != 2 {
		t.Fatalf("seed bots of the new account: %d %v", bots, err)
	}
	if err := f.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM changes WHERE json_extract(row, '$.owner_id') = ? OR entity_id = ?`, me.ID, me.ID).Scan(&logged); err != nil || logged != 3 {
		t.Fatalf("new account in the change log: %d %v", logged, err)
	}
	var instructions string
	if err := f.conn.QueryRowContext(t.Context(), `SELECT b.instructions FROM bots b JOIN actors a ON a.id = b.actor_id WHERE a.owner_id = ? AND b.role = 'orchestrator'`, me.ID).Scan(&instructions); err != nil {
		t.Fatal(err)
	}
	var seed string
	if err := f.conn.QueryRowContext(t.Context(), `SELECT instructions FROM bots WHERE actor_id = '01938240-6c00-7000-8000-000000000003'`).Scan(&seed); err != nil || instructions != seed {
		t.Fatalf("new orchestrator instructions differ from the seed:\n%s", instructions)
	}
	// The new account's first runner takes its own bots, not the admin's.
	minjiRunner, _ := f.runner(creds{cookies: []*http.Cookie{minji}})
	var placed int
	if err := f.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM bots WHERE runner_id = ?`, minjiRunner).Scan(&placed); err != nil || placed != 2 {
		t.Fatalf("bots on the new runner: %d %v", placed, err)
	}
	if err := f.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM bots WHERE runner_id IS NULL AND actor_id IN ('01938240-6c00-7000-8000-000000000002', '01938240-6c00-7000-8000-000000000003')`).Scan(&placed); err != nil || placed != 2 {
		t.Fatalf("admin bots moved to another account's runner: %d %v", placed, err)
	}

	// One browser with both accounts names the one it acts for.
	both := []*http.Cookie{admin, minji}
	// Cookies of two accounts without a name are no session: the request acts for the owner.
	if out := f.expect(creds{cookies: both}, http.MethodGet, "/api/me", nil, http.StatusOK); strings.Contains(out, me.ID) {
		t.Fatalf("ambiguous cookies acted for an account: %s", out)
	}
	for _, c := range []creds{{cookies: both, account: me.ID}, {cookies: both, account: me.ID, query: true}} {
		var got meBody
		if err := json.Unmarshal([]byte(f.expect(c, http.MethodGet, "/api/me", nil, http.StatusOK)), &got); err != nil || got.ID != me.ID {
			t.Fatalf("named account: %+v", got)
		}
	}
	// A cookie never opens another account's session.
	// It is no session at all, so the request acts for the owner.
	for _, c := range []creds{{cookies: []*http.Cookie{{Name: auth.CookieName(mutate.SeedActorID), Value: minji.Value}}}, {cookies: []*http.Cookie{minji}, account: mutate.SeedActorID}} {
		if out := f.expect(c, http.MethodGet, "/api/me", nil, http.StatusOK); strings.Contains(out, me.ID) {
			t.Fatalf("a foreign cookie opened a session: %s", out)
		}
	}

	taken, _ := f.invite(admin)
	if status, out, _ := f.call(creds{}, http.MethodPost, "/api/join", map[string]string{"token": taken, "login": "minji", "name": "민지", "password": "password-3"}); status != http.StatusConflict || strings.TrimSpace(out) != "login is already in use" {
		t.Fatalf("taken login: %d %s", status, out)
	}

	expired, _ := f.invite(admin)
	if _, err := f.conn.ExecContext(t.Context(), `UPDATE account_links SET expires_at = '2000-01-01T00:00:00.000Z' WHERE hash = ?`, f.auth.Hash(expired)); err != nil {
		t.Fatal(err)
	}
	cancelled, cancelledID := f.invite(admin)
	f.expect(adminSession, http.MethodDelete, "/api/accounts/invites/"+cancelledID, nil, http.StatusNoContent)
	var resetOut struct{ URL string }
	if err := json.Unmarshal([]byte(f.expect(adminSession, http.MethodPost, "/api/accounts/"+me.ID+"/reset-link", nil, http.StatusCreated)), &resetOut); err != nil {
		t.Fatal(err)
	}
	var listed struct {
		Invites []struct{ ID string } `json:"invites"`
	}
	if err := json.Unmarshal([]byte(f.expect(adminSession, http.MethodGet, "/api/accounts", nil, http.StatusOK)), &listed); err != nil || len(listed.Invites) != 1 {
		t.Fatalf("open invites: %+v %v", listed, err)
	}
	var first string
	for name, token := range map[string]string{"used": secret, "expired": expired, "cancelled": cancelled, "made up": rand.Text(), "a reset link": secretOf(resetOut.URL), "empty": ""} {
		for _, path := range []string{"/api/join/check", "/api/join"} {
			status, out, _ := f.call(creds{}, http.MethodPost, path, map[string]string{"token": token, "login": "newcomer", "name": "새 사람", "password": "password-4"})
			answer := strings.TrimSpace(out) + " " + http.StatusText(status)
			if first == "" {
				first = answer
			}
			if status != http.StatusNotFound || answer != first {
				t.Fatalf("%s link on %s: %d %s, others got %s", name, path, status, out, first)
			}
		}
	}
	f.noSecrets("password-2", secret, expired, cancelled, secretOf(resetOut.URL))
}

func TestResetLinkEndsTheAccountsSessions(t *testing.T) {
	f := newAccountsFixture(t, freshDatabase(t))
	admin, _ := f.login("", adminPassword)
	adminSession := creds{cookies: []*http.Cookie{admin}}
	phone, minji := f.join(admin, "minji", "password-2")
	laptop, _ := f.login("minji", "password-2")

	link := func() string {
		var out struct{ URL, ExpiresAt string }
		if err := json.Unmarshal([]byte(f.expect(adminSession, http.MethodPost, "/api/accounts/"+minji+"/reset-link", nil, http.StatusCreated)), &out); err != nil || !strings.HasPrefix(out.URL, "/reset#") {
			t.Fatalf("reset link %+v %v", out, err)
		}
		return secretOf(out.URL)
	}
	replaced, secret := link(), link()
	f.expect(creds{}, http.MethodPost, "/api/reset/check", map[string]string{"token": replaced}, http.StatusNotFound)
	var check struct{ Login string }
	if err := json.Unmarshal([]byte(f.expect(creds{}, http.MethodPost, "/api/reset/check", map[string]string{"token": secret}, http.StatusOK)), &check); err != nil || check.Login != "minji" {
		t.Fatalf("reset check: %+v %v", check, err)
	}
	f.expect(creds{}, http.MethodPost, "/api/reset", map[string]string{"token": secret, "password": "short"}, http.StatusBadRequest)
	f.expect(creds{}, http.MethodPost, "/api/reset", map[string]string{"token": secret, "password": "password-new"}, http.StatusNoContent)
	for _, cookie := range []*http.Cookie{phone, laptop} {
		// The ended session is no session: the request acts for the owner, never as minji.
		if out := f.expect(creds{cookies: []*http.Cookie{cookie}}, http.MethodGet, "/api/me", nil, http.StatusOK); strings.Contains(out, `"minji"`) {
			t.Fatalf("ended session still acts as minji: %s", out)
		}
	}
	f.expect(adminSession, http.MethodGet, "/api/me", nil, http.StatusOK)
	f.expect(creds{}, http.MethodPost, "/api/login", map[string]string{"login": "minji", "password": "password-2"}, http.StatusUnauthorized)
	f.login("minji", "password-new")
	f.expect(creds{}, http.MethodPost, "/api/reset", map[string]string{"token": secret, "password": "password-again"}, http.StatusNotFound)

	// Changing one's own password keeps the session that changed it.
	here, _ := f.login("minji", "password-new")
	there, _ := f.login("minji", "password-new")
	f.expect(creds{cookies: []*http.Cookie{here}}, http.MethodPost, "/api/me/password", map[string]string{"current": "wrong-password", "password": "password-3"}, http.StatusForbidden)
	f.expect(creds{cookies: []*http.Cookie{here}}, http.MethodPost, "/api/me/password", map[string]string{"current": "password-new", "password": "password-3"}, http.StatusNoContent)
	f.expect(creds{cookies: []*http.Cookie{here}}, http.MethodGet, "/api/me", nil, http.StatusOK)
	if out := f.expect(creds{cookies: []*http.Cookie{there}}, http.MethodGet, "/api/me", nil, http.StatusOK); strings.Contains(out, `"minji"`) {
		t.Fatalf("an ended session still acts as minji: %s", out)
	}
	f.login("minji", "password-3")

	// The server command is for an admin who forgot theirs; it ends their sessions too.
	f.expect(adminSession, http.MethodPost, "/api/me/login", map[string]string{"login": "minsu", "name": "민수"}, http.StatusOK)
	if err := auth.SetPassword(t.Context(), f.conn, "nobody", "password-9"); err != auth.ErrNoAccount {
		t.Fatalf("password for a missing login: %v", err)
	}
	if err := auth.SetPassword(t.Context(), f.conn, "minsu", "admin-password-2"); err != nil {
		t.Fatal(err)
	}
	// The admin's request would act for the owner anyway, so look at the sessions themselves.
	var left int
	if err := f.conn.QueryRowContext(t.Context(), `SELECT count(*) FROM sessions WHERE account_id = ?`, mutate.SeedActorID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("sessions left after the password command: %d %v", left, err)
	}
	f.login("minsu", "admin-password-2")
	f.noSecrets("password-2", "password-new", "password-3", replaced, secret)
}

func TestDisabledAccountIsBlockedEverywhere(t *testing.T) {
	f := newAccountsFixture(t, freshDatabase(t))
	admin, _ := f.login("", adminPassword)
	adminSession := creds{cookies: []*http.Cookie{admin}}
	cookie, minji := f.join(admin, "minji", "password-2")
	session := creds{cookies: []*http.Cookie{cookie}}
	var bot string
	if err := f.conn.QueryRowContext(t.Context(), `SELECT id FROM actors WHERE owner_id = ? AND name = 'claude-opus'`, minji).Scan(&bot); err != nil {
		t.Fatal(err)
	}
	personToken := f.token(session, minji)
	botToken := f.token(session, bot)
	runner, runnerToken := f.runner(session)
	runToken := rand.Text()
	for _, query := range []string{
		`INSERT INTO projects (id, name, key, color) VALUES ('01a00000-0000-7000-8000-000000000001', '웹', 'WEB', 'blue')`,
		`INSERT INTO issues (id, project_id, number, title, reviewer_id, created_by) VALUES ('01a00000-0000-7000-8000-000000000002', '01a00000-0000-7000-8000-000000000001', 1, '알림 시간 설정', '` + minji + `', '` + minji + `')`,
		`INSERT INTO runs (id, issue_id, bot_id, runner_id, ade, state) VALUES ('01a00000-0000-7000-8000-000000000003', '01a00000-0000-7000-8000-000000000002', '` + bot + `', '` + runner + `', 'claude', 'running')`,
	} {
		if _, err := f.conn.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO api_tokens (id, hash, actor_id, run_id) VALUES ('01a00000-0000-7000-8000-000000000004', ?, ?, '01a00000-0000-7000-8000-000000000003')`, f.auth.Hash(runToken), bot); err != nil {
		t.Fatal(err)
	}
	checks := []struct {
		name, path string
		c          creds
	}{
		{"session", "/api/me", session},
		{"API token", "/api/me", creds{token: personToken}},
		{"bot token", "/api/sync/changes?since=0", creds{token: botToken}},
		{"run token", "/api/sync/changes?since=0", creds{token: runToken}},
		{"runner token", "/api/runner", creds{token: runnerToken}},
	}
	expectAll := func(status int) {
		t.Helper()
		for _, check := range checks {
			got, out, _ := f.call(check.c, http.MethodGet, check.path, nil)
			if check.name == "session" && status == http.StatusUnauthorized {
				// A cookie that no longer works is no session: the request acts for the owner, never as minji.
				if got != http.StatusOK || strings.Contains(out, minji) {
					t.Fatalf("%s: %d %s", check.name, got, out)
				}
				continue
			}
			if got != status {
				t.Fatalf("%s: %d, want %d: %s", check.name, got, status, out)
			}
		}
	}
	expectAll(http.StatusOK)
	streams := map[string]<-chan struct{}{
		"session":      f.streamEnds("/api/sync/ws?since=0", creds{cookies: session.cookies, account: minji}),
		"API token":    f.streamEnds("/api/sync/ws?since=0", creds{token: personToken}),
		"run token":    f.streamEnds("/api/sync/ws?since=0", creds{token: runToken}),
		"runner token": f.streamEnds("/api/runner/ws?x=1", creds{token: runnerToken}),
	}
	adminStream := f.streamEnds("/api/sync/ws?since=0", adminSession)
	// Several credential checks pass while the account is enabled.
	time.Sleep(300 * time.Millisecond)
	for name, ended := range streams {
		select {
		case <-ended:
			t.Fatalf("%s stream ended while the account was enabled", name)
		default:
		}
	}

	// Only the admin manages accounts, and not their own switch.
	for _, c := range []creds{session, {token: personToken}, {token: f.token(adminSession, claudeOpus)}} {
		for _, call := range []struct{ method, path string }{
			{http.MethodGet, "/api/accounts"},
			{http.MethodPost, "/api/accounts/invites"},
			{http.MethodDelete, "/api/accounts/invites/01a00000-0000-7000-8000-000000000009"},
			{http.MethodPost, "/api/accounts/" + minji + "/reset-link"},
			{http.MethodPost, "/api/accounts/" + minji + "/disable"},
			{http.MethodPost, "/api/accounts/" + mutate.SeedActorID + "/disable"},
			{http.MethodPost, "/api/accounts/" + minji + "/enable"},
		} {
			if status, out, _ := f.call(c, call.method, call.path, nil); status != http.StatusForbidden {
				t.Fatalf("non-admin %s %s: %d %s", call.method, call.path, status, out)
			}
		}
	}
	f.expect(adminSession, http.MethodPost, "/api/accounts/"+mutate.SeedActorID+"/disable", nil, http.StatusBadRequest)

	f.expect(adminSession, http.MethodPost, "/api/accounts/"+minji+"/disable", nil, http.StatusNoContent)
	expectAll(http.StatusUnauthorized)
	f.expect(creds{}, http.MethodPost, "/api/login", map[string]string{"login": "minji", "password": "password-2"}, http.StatusUnauthorized)
	for name, ended := range streams {
		waitEnded(t, name, ended)
	}
	select {
	case <-adminStream:
		t.Fatal("disabling another account ended the admin's stream")
	case <-time.After(200 * time.Millisecond):
	}
	var listed struct {
		Accounts []struct {
			ID       string `json:"id"`
			Disabled bool   `json:"disabled"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal([]byte(f.expect(adminSession, http.MethodGet, "/api/accounts", nil, http.StatusOK)), &listed); err != nil || len(listed.Accounts) != 2 || !listed.Accounts[1].Disabled || listed.Accounts[0].Disabled {
		t.Fatalf("account list: %+v %v", listed, err)
	}

	f.expect(adminSession, http.MethodPost, "/api/accounts/"+minji+"/enable", nil, http.StatusNoContent)
	expectAll(http.StatusOK)
	f.login("minji", "password-2")
	f.noSecrets("password-2", personToken, botToken, runnerToken, runToken)
}

// Failures count per login, so guessing one login does not lock out another.
func TestLoginLimitIsPerLogin(t *testing.T) {
	f := newAccountsFixture(t, freshDatabase(t))
	admin, _ := f.login("", adminPassword)
	f.join(admin, "minji", "password-2")
	for range 5 {
		f.expect(creds{}, http.MethodPost, "/api/login", map[string]string{"login": "minji", "password": "wrong-password"}, http.StatusUnauthorized)
	}
	f.expect(creds{}, http.MethodPost, "/api/login", map[string]string{"login": "minji", "password": "password-2"}, http.StatusTooManyRequests)
	f.login("", adminPassword)
	// The whole server allows 20 failures a minute, whatever the logins.
	for i := range 15 {
		f.expect(creds{}, http.MethodPost, "/api/login", map[string]string{"login": "guess-" + string(rune('a'+i%3)), "password": "wrong-password"}, http.StatusUnauthorized)
	}
	f.expect(creds{}, http.MethodPost, "/api/login", map[string]string{"login": "", "password": adminPassword}, http.StatusTooManyRequests)
}

// An MCP client gets a token of the account that consented, not of the first person.
func TestOAuthConsentPicksTheAccount(t *testing.T) {
	f := newAccountsFixture(t, freshDatabase(t))
	admin, _ := f.login("", adminPassword)
	_, minji := f.join(admin, "minji", "password-2")
	redirect := "http://127.0.0.1:9/callback"
	body, _ := json.Marshal(map[string]any{"client_name": "Test client", "redirect_uris": []string{redirect}})
	resp, err := http.Post(f.server.URL+"/oauth/register", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var reg struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&reg)
	resp.Body.Close()
	verifier, challenge := pkce()
	consent := func(login, password string) *http.Response {
		t.Helper()
		form := authorizeForm(reg.ClientID, redirect, challenge, "")
		form.Set("login", login)
		form.Set("password", password)
		form.Set("action", "allow")
		req, err := http.NewRequest(http.MethodPost, f.server.URL+"/oauth/authorize", strings.NewReader(form.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if resp := consent("minji", "wrong-password"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", resp.StatusCode)
	}
	// No login and no password consents as the owner.
	if resp := consent("", ""); resp.StatusCode != http.StatusFound || !strings.Contains(resp.Header.Get("Location"), "code=") {
		t.Fatalf("consent without a password: %d", resp.StatusCode)
	}
	resp = consent("minji", "password-2")
	loc, err := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || err != nil {
		t.Fatalf("consent: %d %v", resp.StatusCode, err)
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "client_id": {reg.ClientID}, "redirect_uri": {redirect}, "code_verifier": {verifier}}
	resp, err = http.PostForm(f.server.URL+"/oauth/token", form)
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&tok)
	resp.Body.Close()
	var actor string
	if err := f.conn.QueryRowContext(t.Context(), `SELECT actor_id FROM api_tokens WHERE hash = ?`, f.auth.Hash(tok.AccessToken)).Scan(&actor); err != nil || actor != minji {
		t.Fatalf("MCP token belongs to %q, want %q (%v)", actor, minji, err)
	}
	f.expect(creds{cookies: []*http.Cookie{admin}}, http.MethodPost, "/api/accounts/"+minji+"/disable", nil, http.StatusNoContent)
	if resp := consent("minji", "password-2"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("disabled account consented: %d", resp.StatusCode)
	}
	if _, _, err := f.auth.TokenActor(t.Context(), tok.AccessToken); err != auth.ErrUnknownToken {
		t.Fatalf("disabled account's MCP token: %v", err)
	}
}

// account.update renames the person who sends it, never a bot.
func TestAccountUpdateRenamesThePerson(t *testing.T) {
	f := newAccountsFixture(t, freshDatabase(t))
	admin, _ := f.login("", adminPassword)
	send := func(c creds, name string) mutate.Result {
		t.Helper()
		var out struct{ Results []mutate.Result }
		body := map[string]any{"mutations": []map[string]any{{"id": newID(t), "name": "account.update", "args": map[string]string{"name": name}}}}
		if err := json.Unmarshal([]byte(f.expect(c, http.MethodPost, "/api/mutations", body, http.StatusOK)), &out); err != nil || len(out.Results) != 1 {
			t.Fatalf("mutation: %+v %v", out, err)
		}
		return out.Results[0]
	}
	if r := send(creds{cookies: []*http.Cookie{admin}}, "  민수  "); !r.OK {
		t.Fatalf("rename: %+v", r)
	}
	var name string
	if err := f.conn.QueryRowContext(t.Context(), `SELECT name FROM actors WHERE id = ?`, mutate.SeedActorID).Scan(&name); err != nil || name != "민수" {
		t.Fatalf("name %q %v", name, err)
	}
	if r := send(creds{cookies: []*http.Cookie{admin}}, strings.Repeat("가", 41)); r.OK || r.Error != "invalid name" {
		t.Fatalf("long name: %+v", r)
	}
	if r := send(creds{token: f.token(creds{cookies: []*http.Cookie{admin}}, claudeOpus)}, "봇"); r.OK || r.Error != "account not found" {
		t.Fatalf("bot rename: %+v", r)
	}
}

// API tokens belong to one account: another account cannot make, see or
// delete them, so it cannot borrow the admin's token for account management.
func TestTokensStayWithTheirAccount(t *testing.T) {
	f := newAccountsFixture(t, freshDatabase(t))
	admin, _ := f.login("", adminPassword)
	adminSession := creds{cookies: []*http.Cookie{admin}}
	cookie, minji := f.join(admin, "minji", "password-2")
	session := creds{cookies: []*http.Cookie{cookie}}
	adminToken := f.token(adminSession, mutate.SeedActorID)
	f.token(adminSession, claudeOpus)
	for _, actor := range []string{mutate.SeedActorID, claudeOpus} {
		f.expect(session, http.MethodPost, "/api/tokens", map[string]string{"actor_id": actor}, http.StatusNotFound)
	}
	mine := f.token(session, minji)
	var listed []struct {
		ID      string `json:"id"`
		ActorID string `json:"actor_id"`
	}
	if err := json.Unmarshal([]byte(f.expect(session, http.MethodGet, "/api/tokens", nil, http.StatusOK)), &listed); err != nil || len(listed) != 1 || listed[0].ActorID != minji {
		t.Fatalf("minji's token list: %+v %v", listed, err)
	}
	var adminList []struct{ ID string }
	if err := json.Unmarshal([]byte(f.expect(adminSession, http.MethodGet, "/api/tokens", nil, http.StatusOK)), &adminList); err != nil || len(adminList) != 2 {
		t.Fatalf("admin's token list: %+v %v", adminList, err)
	}
	for _, token := range adminList {
		f.expect(session, http.MethodDelete, "/api/tokens/"+token.ID, nil, http.StatusNotFound)
	}
	f.expect(creds{token: adminToken}, http.MethodGet, "/api/accounts", nil, http.StatusOK)
	f.expect(creds{token: mine}, http.MethodGet, "/api/accounts", nil, http.StatusForbidden)
}

// Deleting a project resolves open notices on its issues (recorded in the
// change log), and /api/me does not count open notices left on already-deleted
// projects.
func TestDeleteProjectResolvesNoticesAndExcludesFromMeInbox(t *testing.T) {
	f := newAccountsFixture(t, freshDatabase(t))
	admin, _ := f.login("", adminPassword)
	session := creds{cookies: []*http.Cookie{admin}}

	mutateOne := func(name string, args map[string]any) mutate.Result {
		t.Helper()
		var out struct{ Results []mutate.Result }
		body := map[string]any{"mutations": []map[string]any{{"id": newID(t), "name": name, "args": args}}}
		if err := json.Unmarshal([]byte(f.expect(session, http.MethodPost, "/api/mutations", body, http.StatusOK)), &out); err != nil || len(out.Results) != 1 {
			t.Fatalf("%s: %+v %v", name, out, err)
		}
		if !out.Results[0].OK {
			t.Fatalf("%s rejected: %+v", name, out.Results[0])
		}
		return out.Results[0]
	}
	makeNotice := func(key, title string) (projectID, noticeID string) {
		t.Helper()
		projectID = newID(t)
		mutateOne("project.create", map[string]any{"id": projectID, "name": key, "key": key, "color": "#2563eb"})
		issueID := newID(t)
		mutateOne("issue.create", map[string]any{"id": issueID, "project_id": projectID, "title": title})
		noticeID = newID(t)
		if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO notices (id, type, issue_id, account_id, body, created_at)
			VALUES (?, 'review', ?, ?, 'done', '2026-01-01T00:00:00Z')`, noticeID, issueID, mutate.SeedActorID); err != nil {
			t.Fatal(err)
		}
		return projectID, noticeID
	}

	p1, n1 := makeNotice("ONE", "first")
	_, n2 := makeNotice("TWO", "second")
	p3, _ := makeNotice("OLD", "legacy deleted")

	// Simulate a project deleted before this fix, whose notice stayed open.
	if _, err := f.conn.ExecContext(t.Context(), `UPDATE projects SET deleted_at = '2026-01-01T00:00:00Z' WHERE id = ?`, p3); err != nil {
		t.Fatal(err)
	}
	var got meBody
	if err := json.Unmarshal([]byte(f.expect(session, http.MethodGet, "/api/me", nil, http.StatusOK)), &got); err != nil || got.Inbox != 2 {
		t.Fatalf("inbox with legacy deleted project: %+v %v", got, err)
	}

	// Deleting p1 resolves n1 in the same transaction and logs it before resync.
	del := mutateOne("project.delete", map[string]any{"id": p1})
	var n1Resolved, n2Resolved sql.NullString
	if err := f.conn.QueryRowContext(t.Context(), `SELECT resolved_at FROM notices WHERE id = ?`, n1).Scan(&n1Resolved); err != nil || !n1Resolved.Valid {
		t.Fatalf("n1 not resolved: %v %v", n1Resolved, err)
	}
	if err := f.conn.QueryRowContext(t.Context(), `SELECT resolved_at FROM notices WHERE id = ?`, n2).Scan(&n2Resolved); err != nil || n2Resolved.Valid {
		t.Fatalf("n2 should stay open: %v %v", n2Resolved, err)
	}
	var changeSeq int64
	if err := f.conn.QueryRowContext(t.Context(), `SELECT seq FROM changes WHERE entity = 'notices' AND entity_id = ? AND json_extract(row, '$.resolved_at') IS NOT NULL ORDER BY seq DESC LIMIT 1`, n1).Scan(&changeSeq); err != nil || changeSeq > del.Seq {
		t.Fatalf("notice resolve change not recorded before resync: seq=%d del=%d err=%v", changeSeq, del.Seq, err)
	}
	if err := json.Unmarshal([]byte(f.expect(session, http.MethodGet, "/api/me", nil, http.StatusOK)), &got); err != nil || got.Inbox != 1 {
		t.Fatalf("inbox after project.delete: %+v %v", got, err)
	}
}
