package push_test

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"my-ticket/server/internal/push"
	"my-ticket/server/internal/push/pushtest"
)

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

// The endpoint is a capability URL: a failed send must not write it to the log.
func TestFailedSendKeepsEndpointOutOfLog(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newFixture(t)
	f.service = push.New(f.conn, f.cfg, &http.Client{Transport: failingTransport{}})
	const endpoint = "https://push.example.invalid/send/secret-capability-path"
	if err := f.service.Save(t.Context(), "01938240-6c00-7000-8000-000000000001", pushtest.NewDevice(t).Subscription(endpoint)); err != nil {
		t.Fatal(err)
	}
	issue := f.issue("목록 이미지 늦게 뜸", "")
	f.notice(issue, "review", "")
	if err := f.service.Notify(t.Context(), push.Notice{ID: "n1", Kind: "review", IssueID: issue, Body: "변경 3건"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "push send failed") {
		t.Fatalf("failure not logged: %s", logs.String())
	}
	if strings.Contains(logs.String(), "secret-capability-path") {
		t.Fatalf("endpoint in log: %s", logs.String())
	}
}
