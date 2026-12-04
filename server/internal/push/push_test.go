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

func TestWorkspacesShareAnEndpointWithoutSharingPushState(t *testing.T) {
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

// People notices (assigned, mention, added) push to the recipient account's
// subscription with the SPEC §11 title/body/url and obey push_assigned,
// push_mention and push_added per account.
func TestPeopleNoticesPushPayloadAndSettings(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()

	// Create a second account (민지) and subscribe both accounts on separate endpoints.
	const minji = "01938240-6c00-7000-8000-000000000009"
	for _, q := range []string{
		`UPDATE actors SET name = '서연', login = 'seoyeon' WHERE id = '` + mutate.SeedActorID + `'`,
		`INSERT INTO actors (id, kind, name, login) VALUES ('` + minji + `', 'human', '민지', 'minji')`,
		`INSERT INTO accounts (actor_id, password_hash, admin) VALUES ('` + minji + `', '', 0)`,
	} {
		if _, err := f.conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	devA := pushtest.NewDevice(t)
	svcA := pushtest.NewService(t, devA, http.StatusCreated)
	devB := pushtest.NewDevice(t)
	svcB := pushtest.NewService(t, devB, http.StatusCreated)
	if err := f.service.Save(ctx, mutate.SeedActorID, devA.Subscription(svcA.URL)); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Save(ctx, minji, devB.Subscription(svcB.URL)); err != nil {
		t.Fatal(err)
	}

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.conn.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	project := newID(t)
	exec(`INSERT INTO projects (id, name, key, color, owner_id) VALUES (?, '디자인 시스템', 'DS', 'blue', ?)`, project, mutate.SeedActorID)
	issue := newID(t)
	exec(`INSERT INTO issues (id, project_id, number, title, reviewer_id, created_by) VALUES (?, ?, 30, '로그인 속도 개선', ?, ?)`,
		issue, project, mutate.SeedActorID, mutate.SeedActorID)

	// Insert assigned, mention and added notices for minji (actor = 서연).
	assignedID, mentionID, addedID := newID(t), newID(t), newID(t)
	exec(`INSERT INTO notices (id, type, issue_id, actor_id, account_id, created_at) VALUES (?, 'assigned', ?, ?, ?, '2026-01-01T00:00:00.000Z')`,
		assignedID, issue, mutate.SeedActorID, minji)
	exec(`INSERT INTO notices (id, type, issue_id, body, actor_id, account_id, created_at) VALUES (?, 'mention', ?, '@minji 배포 전에 확인 부탁', ?, ?, '2026-01-01T00:01:00.000Z')`,
		mentionID, issue, mutate.SeedActorID, minji)
	exec(`INSERT INTO notices (id, type, issue_id, project_id, actor_id, account_id, created_at) VALUES (?, 'added', NULL, ?, ?, ?, '2026-01-01T00:02:00.000Z')`,
		addedID, project, mutate.SeedActorID, minji)

	for _, n := range []push.Notice{
		{ID: assignedID, Kind: "assigned", IssueID: issue, ActorID: mutate.SeedActorID, Account: minji},
		{ID: mentionID, Kind: "mention", IssueID: issue, Body: "@minji 배포 전에 확인 부탁", ActorID: mutate.SeedActorID, Account: minji},
		{ID: addedID, Kind: "added", ProjectID: project, ActorID: mutate.SeedActorID, Account: minji},
	} {
		if err := f.service.Notify(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if got := svcA.Requests(); len(got) != 0 {
		t.Fatalf("account A received B's pushes: %+v", got)
	}
	got := svcB.Requests()
	if len(got) != 3 {
		t.Fatalf("account B pushes = %d, want 3", len(got))
	}
	want := []struct{ title, body, url string }{
		{"할당됨 · DS-30", "로그인 속도 개선\n서연 님이 나에게 할당", "/issue/DS-30"},
		{"멘션 · DS-30", "로그인 속도 개선\n서연: @minji 배포 전에 확인 부탁", "/issue/DS-30"},
		{"프로젝트에 추가됨", "디자인 시스템\n서연 님이 프로젝트에 추가", "/projects/" + project},
	}
	for i, w := range want {
		p := got[i].Payload
		if p.Title != w.title || p.Body != w.body || p.URL != w.url || p.Account != minji || p.AccountName != "민지" || p.Count != 3 {
			t.Errorf("push[%d] = %+v, want title=%q body=%q url=%q account=%q count=3", i, p, w.title, w.body, w.url, minji)
		}
	}

	// Turning off push_mention for minji suppresses only mention for minji, not assigned/added.
	exec(`INSERT INTO settings (id, account_id, key, value) VALUES (?, ?, 'push_mention', 'false')`, newID(t), minji)
	if err := f.service.Notify(ctx, push.Notice{ID: mentionID, Kind: "mention", IssueID: issue, Body: "@minji 다시", ActorID: mutate.SeedActorID, Account: minji}); err != nil {
		t.Fatal(err)
	}
	if len(svcB.Requests()) != 3 {
		t.Fatalf("push_mention=false still sent a push")
	}
	if err := f.service.Notify(ctx, push.Notice{ID: addedID, Kind: "added", ProjectID: project, ActorID: mutate.SeedActorID, Account: minji}); err != nil {
		t.Fatal(err)
	}
	if len(svcB.Requests()) != 4 {
		t.Fatalf("push_added should still be enabled")
	}

	// Cancel notice: sent to bot owner with actor and bot name, obeys push_canceled.
	cancelID := newID(t)
	exec(`INSERT INTO notices (id, type, issue_id, actor_id, body, account_id, created_at) VALUES (?, 'canceled', ?, ?, 'sonnet', ?, '2026-01-01T00:03:00.000Z')`,
		cancelID, issue, mutate.SeedActorID, minji)
	if err := f.service.Notify(ctx, push.Notice{ID: cancelID, Kind: "canceled", IssueID: issue, Body: "sonnet", ActorID: mutate.SeedActorID, Account: minji}); err != nil {
		t.Fatal(err)
	}
	if len(svcB.Requests()) != 5 {
		t.Fatalf("cancel notice pushes = %d, want 5", len(svcB.Requests()))
	}
	cp := svcB.Requests()[4].Payload
	if cp.Title != "실행 취소됨 · DS-30" || cp.Body != "로그인 속도 개선\n서연 님이 sonnet의 실행을 취소" || cp.URL != "/issue/DS-30" {
		t.Fatalf("cancel push = %+v", cp)
	}
	exec(`INSERT INTO settings (id, account_id, key, value) VALUES (?, ?, 'push_canceled', 'false')`, newID(t), minji)
	if err := f.service.Notify(ctx, push.Notice{ID: cancelID, Kind: "canceled", IssueID: issue, Body: "sonnet", ActorID: mutate.SeedActorID, Account: minji}); err != nil {
		t.Fatal(err)
	}
	if len(svcB.Requests()) != 5 {
		t.Fatalf("push_canceled=false still sent a push")
	}
}
