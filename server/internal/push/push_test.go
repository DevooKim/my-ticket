package push_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	"my-ticket/server/internal/push"
	"my-ticket/server/internal/push/pushtest"
	mtsync "my-ticket/server/internal/sync"
)

const seedBot = "01938240-6c00-7000-8000-000000000002"

func newID(t *testing.T) string {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	return id.String()
}

type fixture struct {
	t       *testing.T
	conn    *sql.DB
	store   *mtsync.Store
	service *push.Service
	cfg     push.Config
	project string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	public, private, err := push.GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	cfg := push.Config{Public: public, Private: private, Subject: "https://example.invalid/contact"}
	f := &fixture{t: t, conn: conn, store: mtsync.New(conn), service: push.New(conn, cfg, nil), cfg: cfg, project: newID(t)}
	f.mutate("project.create", map[string]any{"id": f.project, "name": "Example", "key": "TEST", "color": "blue"})
	return f
}

func (f *fixture) mutate(name string, args map[string]any) {
	f.t.Helper()
	data, err := json.Marshal(args)
	if err != nil {
		f.t.Fatal(err)
	}
	ctx := auth.WithIdentity(f.t.Context(), mutate.SeedActorID, mutate.SeedActorID)
	result, err := mutate.New(f.store).Apply(ctx, mutate.Request{ID: newID(f.t), Name: name, Args: data})
	if err != nil || !result.OK {
		f.t.Fatalf("%s: %+v %v", name, result, err)
	}
}

func (f *fixture) issue(title, reviewer string) string {
	f.t.Helper()
	id := newID(f.t)
	args := map[string]any{"id": id, "project_id": f.project, "title": title}
	if reviewer != "" {
		args["reviewer_id"] = reviewer
	}
	f.mutate("issue.create", args)
	return id
}

// notice inserts an inbox row the way the server does and records it in the change log.
func (f *fixture) notice(issue, kind, body string) string {
	f.t.Helper()
	id := newID(f.t)
	f.writeNotice(`INSERT INTO notices (id, type, issue_id, body, created_at, account_id) VALUES (?, ?, ?, ?, '2026-01-01T00:00:00.000Z', ?)`, id, id, kind, issue, body, mutate.SeedActorID)
	return id
}

func (f *fixture) writeNotice(query, id string, args ...any) {
	f.t.Helper()
	err := f.store.Write(f.t.Context(), func(tx *sql.Tx) (bool, error) {
		if _, err := tx.ExecContext(f.t.Context(), query, args...); err != nil {
			return false, err
		}
		_, err := mtsync.Record(f.t.Context(), tx, "notices", id, "put", newID(f.t), mutate.SeedActorID)
		return true, err
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) subscribe(code int) (*pushtest.Service, pushtest.Device) {
	f.t.Helper()
	dev := pushtest.NewDevice(f.t)
	svc := pushtest.NewService(f.t, dev, code)
	if err := f.service.Save(f.t.Context(), mutate.SeedActorID, dev.Subscription(svc.Endpoint())); err != nil {
		f.t.Fatal(err)
	}
	return svc, dev
}

func TestNotifySendsEncryptedPayload(t *testing.T) {
	f := newFixture(t)
	svc, _ := f.subscribe(http.StatusCreated)
	issue := f.issue("목록 이미지 늦게 뜸", "")
	f.notice(issue, "review", "")

	if err := f.service.Notify(t.Context(), push.Notice{ID: "n1", Kind: "review", IssueID: issue, Body: "변경 3건\n두 번째 줄"}); err != nil {
		t.Fatal(err)
	}
	got := svc.Requests()
	if len(got) != 1 {
		t.Fatalf("requests: %d", len(got))
	}
	want := push.Payload{Title: "리뷰 요청 · TEST-1", Body: "목록 이미지 늦게 뜸\n변경 3건", URL: "/issue/TEST-1", Tag: "notice-n1", Count: 1, Account: mutate.SeedActorID, AccountName: "나"}
	if got[0].Payload != want {
		t.Fatalf("payload %+v, want %+v", got[0].Payload, want)
	}
	header := got[0].Header
	if header.Get("TTL") != "86400" || header.Get("Urgency") != "high" || header.Get("Content-Encoding") != "aes128gcm" {
		t.Fatalf("headers: %v", header)
	}
	if auth := header.Get("Authorization"); !strings.HasPrefix(auth, "vapid t=") || !strings.HasSuffix(auth, ", k="+f.cfg.Public) {
		t.Fatalf("VAPID header: %s", auth)
	}
}

func TestProfilesShareAnEndpointWithoutSharingPushState(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	issue := f.issue("Example issue", "")
	other := newID(t)
	if _, err := f.conn.ExecContext(ctx, `INSERT INTO actors (id, kind, name, login) VALUES (?, 'human', '민지', 'minji')`, other); err != nil {
		t.Fatal(err)
	}
	if _, err := f.conn.ExecContext(ctx, `INSERT INTO accounts (actor_id) VALUES (?)`, other); err != nil {
		t.Fatal(err)
	}
	f.notice(issue, "review", "")
	device := pushtest.NewDevice(t)
	shared := pushtest.NewService(t, device, http.StatusCreated)
	endpoint := shared.Endpoint()
	for _, account := range []string{mutate.SeedActorID, other} {
		if err := f.service.Save(ctx, account, device.Subscription(endpoint)); err != nil {
			t.Fatal(err)
		}
	}
	for _, account := range []string{mutate.SeedActorID, other} {
		if err := f.service.Notify(ctx, push.Notice{ID: newID(t), Account: account, Kind: "review", IssueID: issue}); err != nil {
			t.Fatal(err)
		}
	}
	got := shared.Requests()
	if len(got) != 2 || got[0].Payload.Account != mutate.SeedActorID || got[0].Payload.Count != 1 ||
		got[1].Payload.Account != other || got[1].Payload.AccountName != "민지" || got[1].Payload.Count != 0 {
		t.Fatalf("shared endpoint received %+v", got)
	}
	if err := f.service.Remove(ctx, mutate.SeedActorID, endpoint); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.service.Has(ctx, other, endpoint); err != nil || !ok {
		t.Fatalf("second subscription: %v, %v", ok, err)
	}
}

func TestNotifyFallsBackToRunText(t *testing.T) {
	f := newFixture(t)
	svc, _ := f.subscribe(http.StatusCreated)
	issue := f.issue("로그인 오류", "")
	run := newID(t)
	if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO runs (id, issue_id, bot_id, ade, state, error) VALUES (?, ?, ?, 'claude', 'failed', ?)`, run, issue, seedBot, "테스트 2개 실패\n로그 참고"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Notify(t.Context(), push.Notice{ID: "n1", Kind: "failed", IssueID: issue, RunID: run}); err != nil {
		t.Fatal(err)
	}
	got := svc.Requests()
	if len(got) != 1 || got[0].Payload.Title != "실패 · TEST-1" || got[0].Payload.Body != "로그인 오류\n테스트 2개 실패" {
		t.Fatalf("requests: %+v", got)
	}
}

func TestNotifySkips(t *testing.T) {
	f := newFixture(t)
	svc, _ := f.subscribe(http.StatusCreated)
	mine := f.issue("내 이슈", "")
	bots := f.issue("봇이 보는 하위 이슈", seedBot)
	f.mutate("setting.set", map[string]any{"key": "push_question", "value": false})

	for _, tc := range []struct{ name, kind, issue string }{
		{"kind switched off", "question", mine},
		{"reviewed by a bot", "review", bots},
		{"unknown issue", "review", newID(t)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := f.service.Notify(t.Context(), push.Notice{ID: "n", Kind: tc.kind, IssueID: tc.issue, Body: "x"}); err != nil {
				t.Fatal(err)
			}
		})
	}
	if got := svc.Requests(); len(got) != 0 {
		t.Fatalf("sent %d pushes, want none", len(got))
	}
	// Switching the kind back on sends again.
	f.mutate("setting.set", map[string]any{"key": "push_question", "value": true})
	if err := f.service.Notify(t.Context(), push.Notice{ID: "n", Kind: "question", IssueID: mine, Body: "x"}); err != nil {
		t.Fatal(err)
	}
	if got := svc.Requests(); len(got) != 1 {
		t.Fatalf("sent %d pushes, want 1", len(got))
	}
}

func TestSettingRejectsNonBooleanPush(t *testing.T) {
	f := newFixture(t)
	data, _ := json.Marshal(map[string]any{"key": "push_review", "value": "yes"})
	result, err := mutate.New(f.store).Apply(t.Context(), mutate.Request{ID: newID(t), Name: "setting.set", Args: data})
	if err != nil || result.OK {
		t.Fatalf("result %+v, err %v", result, err)
	}
}

func TestNotifyOffWithoutKeys(t *testing.T) {
	f := newFixture(t)
	svc, _ := f.subscribe(http.StatusCreated)
	issue := f.issue("키 없음", "")
	off := push.New(f.conn, push.Config{}, nil)
	if off.Enabled() || off.PublicKey() != "" {
		t.Fatal("service without keys must be off")
	}
	if err := off.Notify(t.Context(), push.Notice{ID: "n", Kind: "review", IssueID: issue}); err != nil {
		t.Fatal(err)
	}
	if len(svc.Requests()) != 0 {
		t.Fatal("sent a push without keys")
	}
}

func TestExpiredSubscriptionsAreDeleted(t *testing.T) {
	f := newFixture(t)
	gone, _ := f.subscribe(http.StatusGone)
	missing, _ := f.subscribe(http.StatusNotFound)
	broken, _ := f.subscribe(http.StatusInternalServerError)
	healthy, _ := f.subscribe(http.StatusCreated)
	issue := f.issue("만료 확인", "")
	f.notice(issue, "review", "")

	if err := f.service.Notify(t.Context(), push.Notice{ID: "n", Kind: "review", IssueID: issue}); err != nil {
		t.Fatal(err)
	}
	for name, svc := range map[string]*pushtest.Service{"gone": gone, "missing": missing, "broken": broken, "healthy": healthy} {
		if len(svc.Requests()) != 1 {
			t.Errorf("%s got %d requests, want 1", name, len(svc.Requests()))
		}
	}
	var left int
	if err := f.conn.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM push_subscriptions`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	// 410 and 404 are dropped; a server error may be temporary and stays.
	if left != 2 {
		t.Fatalf("subscriptions left: %d, want 2", left)
	}
}

func TestSubscriptionLifecycle(t *testing.T) {
	f := newFixture(t)
	dev := pushtest.NewDevice(t)
	sub := dev.Subscription("https://push.example.invalid/abc")
	if err := f.service.Save(t.Context(), mutate.SeedActorID, push.Subscription{Endpoint: "not a url", P256dh: "a", Auth: "b"}); err == nil {
		t.Fatal("accepted an invalid subscription")
	}
	for range 2 { // saving the same endpoint twice keeps one row
		if err := f.service.Save(t.Context(), mutate.SeedActorID, sub); err != nil {
			t.Fatal(err)
		}
	}
	if found, err := f.service.Has(t.Context(), mutate.SeedActorID, sub.Endpoint); err != nil || !found {
		t.Fatalf("has: %v %v", found, err)
	}
	var rows int
	if err := f.conn.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM push_subscriptions`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows: %d %v", rows, err)
	}
	if err := f.service.Remove(t.Context(), mutate.SeedActorID, sub.Endpoint); err != nil {
		t.Fatal(err)
	}
	if found, _ := f.service.Has(t.Context(), mutate.SeedActorID, sub.Endpoint); found {
		t.Fatal("subscription survived Remove")
	}
}

func TestWatcherPushesNoticesOnce(t *testing.T) {
	f := newFixture(t)
	svc, _ := f.subscribe(http.StatusCreated)
	issue := f.issue("감시 확인", "")
	bots := f.issue("봇 하위 이슈", seedBot)
	// A notice from before the watcher started is history, not news.
	f.notice(issue, "failed", "예전 실패")

	watcher, err := f.service.Watch(t.Context(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { watcher.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	// settle waits for the watcher to deliver n pushes, then gives a wrong extra one time to show up.
	settle := func(n int) []pushtest.Received {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for len(svc.Requests()) < n && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(100 * time.Millisecond)
		got := svc.Requests()
		if len(got) != n {
			t.Fatalf("pushes: %d, want %d", len(got), n)
		}
		return got
	}
	settle(0)

	review := f.notice(issue, "review", "변경 3건")
	got := settle(1)
	if p := got[0].Payload; p.Title != "리뷰 요청 · TEST-1" || p.Body != "감시 확인\n변경 3건" || p.Tag != "notice-"+review {
		t.Fatalf("payload: %+v", p)
	}
	// A bot's sub-issue never reaches the person.
	f.notice(bots, "review", "하위 이슈")
	settle(1)
	// A write that leaves the text as it was stays quiet.
	f.writeNotice(`UPDATE notices SET body = body WHERE id = ?`, review, review)
	settle(1)
	// New text on an open notice is news again (a second question joins the first).
	f.writeNotice(`UPDATE notices SET body = ? WHERE id = ?`, review, "변경 4건", review)
	got = settle(2)
	if got[1].Payload.Body != "감시 확인\n변경 4건" {
		t.Fatalf("second payload: %+v", got[1].Payload)
	}
	// Reading or closing it is not news either.
	f.writeNotice(`UPDATE notices SET read_at = ? WHERE id = ?`, review, "2026-01-02T00:00:00.000Z", review)
	f.writeNotice(`UPDATE notices SET resolved_at = ? WHERE id = ?`, review, "2026-01-02T00:00:00.000Z", review)
	settle(2)
}
