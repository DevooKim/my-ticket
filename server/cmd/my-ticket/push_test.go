package main

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"my-ticket/server/internal/api"
	"my-ticket/server/internal/push"
	"my-ticket/server/internal/push/pushtest"
)

func TestPushEndpointsNeedThePerson(t *testing.T) {
	f := newRunnerFixture(t, "review")
	// A second router over the same data, with push on.
	router, schema, _ := newRouter(f.conn, f.store, f.auth, t.TempDir(), testBuild)
	api.RegisterPush(schema, push.New(f.conn, push.Config{Public: "public", Private: "private"}, nil))
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	f.server = server

	// A run token is what a bot holds inside its worktree.
	issue := f.assign(seedBot)
	run := f.run(issue)
	token := rand.Text()
	if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO api_tokens (id, hash, actor_id, run_id) VALUES (?, ?, ?, ?)`, newID(t), f.auth.Hash(token), seedBot, run.ID); err != nil {
		t.Fatal(err)
	}
	sub := map[string]string{"endpoint": "https://push.example.invalid/x", "p256dh": "a", "auth": "b"}
	f.call(http.MethodGet, "/api/push", token, nil, nil, http.StatusForbidden)
	f.call(http.MethodPost, "/api/push/subscribe", token, sub, nil, http.StatusForbidden)
	f.call(http.MethodPost, "/api/push/status", token, map[string]string{"endpoint": sub["endpoint"]}, nil, http.StatusForbidden)
	f.call(http.MethodPost, "/api/push/unsubscribe", token, map[string]string{"endpoint": sub["endpoint"]}, nil, http.StatusForbidden)
	// A plain bot token, not tied to a run, is no better.
	bot := rand.Text()
	if _, err := f.conn.ExecContext(t.Context(), `INSERT INTO api_tokens (id, hash, actor_id) VALUES (?, ?, ?)`, newID(t), f.auth.Hash(bot), seedBot); err != nil {
		t.Fatal(err)
	}
	f.call(http.MethodPost, "/api/push/subscribe", bot, sub, nil, http.StatusForbidden)
	f.call(http.MethodGet, "/api/push", bot, nil, nil, http.StatusForbidden)
	// The person's own token works, and so does no token at all: that is the owner.
	f.call(http.MethodPost, "/api/push/subscribe", f.human, sub, nil, http.StatusNoContent)
	f.call(http.MethodGet, "/api/push", "", nil, nil, http.StatusOK)
}

// A person's phone hears about each kind of inbox item the server opens, through the real run flow.
func TestPushReachesTheDeviceForInboxNotices(t *testing.T) {
	f := newRunnerFixture(t, "review")
	f.setRepo(gitRepo(t))
	f.startRunner([]string{"claude"}, make(chan finishCall, 1))
	public, private, err := push.GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	pusher := push.New(f.conn, push.Config{Public: public, Private: private, Subject: "https://example.invalid/contact"}, nil)
	device := pushtest.NewDevice(t)
	service := pushtest.NewService(t, device, http.StatusCreated)
	if err := pusher.Save(t.Context(), "01938240-6c00-7000-8000-000000000001", device.Subscription(service.Endpoint())); err != nil {
		t.Fatal(err)
	}
	watcher, err := pusher.Watch(t.Context(), f.store)
	if err != nil {
		t.Fatal(err)
	}
	go watcher.Run(t.Context())

	next := func(want int) pushtest.Received {
		t.Helper()
		var got []pushtest.Received
		eventually(t, func() bool { got = service.Requests(); return len(got) >= want },
			func() string { return fmt.Sprintf("pushes %d, want %d", len(got), want) })
		return got[want-1]
	}

	// mt done on a review project opens a review request.
	_, _, token := f.agentRun()
	f.call(http.MethodPost, "/api/agent/done", token, map[string]string{"summary": "썸네일 320px로 변경"}, nil)
	review := next(1).Payload
	if review.Title != "리뷰 요청 · TEST-1" || review.Body != "Fake issue\n썸네일 320px로 변경" || review.URL != "/issue/TEST-1" || review.Count != 1 {
		t.Fatalf("review push: %+v", review)
	}

	// A question with its kind switched off stays quiet; switching it on lets the next one through.
	f.mutate("setting.set", map[string]any{"key": "push_question", "value": false})
	issue, _, token := f.agentRun()
	f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "정렬 기준은?"}, nil, http.StatusNoContent)
	f.waitState(issue, "waiting")
	// The watcher reads the setting when it sends, so it must see the question before the setting flips back.
	time.Sleep(300 * time.Millisecond)
	f.mutate("setting.set", map[string]any{"key": "push_question", "value": true})
	issue, _, token = f.agentRun()
	f.call(http.MethodPost, "/api/agent/ask", token, map[string]string{"body": "색은 어떻게?"}, nil, http.StatusNoContent)
	f.waitState(issue, "waiting")
	question := next(2).Payload
	if question.Title != "질문 · TEST-3" || question.Body != "Fake issue\n색은 어떻게?" || question.Count != 3 {
		t.Fatalf("question push: %+v", question)
	}

	// mt fail opens a failure with its reason.
	_, _, token = f.agentRun()
	f.call(http.MethodPost, "/api/agent/fail", token, map[string]string{"body": "저장소에 빌드 설정 없음"}, nil, http.StatusNoContent)
	failure := next(3).Payload
	if failure.Title != "실패 · TEST-4" || failure.Body != "Fake issue\n저장소에 빌드 설정 없음" {
		t.Fatalf("failure push: %+v", failure)
	}
	time.Sleep(200 * time.Millisecond)
	if got := len(service.Requests()); got != 3 {
		t.Fatalf("pushes: %d, want 3 (the switched-off question must not be sent)", got)
	}
}
