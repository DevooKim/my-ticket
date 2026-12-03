package runner

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"my-ticket/server/internal/adapter/fake"
)

func TestDirectoryListingLimit(t *testing.T) {
	home := t.TempDir()
	for i := range directoryLimit + 1 {
		if err := os.Mkdir(filepath.Join(home, fmt.Sprintf("folder-%03d", i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	out, err := (&Runner{HomeDir: home}).browseDirectories(t.Context(), "")
	if err != nil || len(out.Folders) != directoryLimit || !out.Truncated {
		t.Fatalf("expected capped listing: %v, %v", out, err)
	}
	if !slices.IsSortedFunc(out.Folders, func(a, b Directory) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatal("folders are not sorted")
	}
}

func TestBlockedDirectoryDoesNotHoldRunner(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	defer close(release)
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ws, err := websocket.Accept(w, req, nil)
		if err == nil {
			accepted <- ws
		}
	}))
	defer server.Close()
	repo := gitRepo(t)
	r := &Runner{
		URL: server.URL, HomeDir: t.TempDir(), State: State{Dir: t.TempDir()}, Adapter: fake.New(), Log: slog.New(slog.DiscardHandler),
		listDirectories: func(ctx context.Context, home, rel string) (*DirectoryListing, error) {
			if rel == "." {
				started <- struct{}{}
				<-release // A stuck OS call does not observe the context.
				return nil, ctx.Err()
			}
			return listDirectories(ctx, home, rel)
		},
	}
	if err := os.Mkdir(filepath.Join(r.HomeDir, "Other"), 0o700); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = r.Run(ctx) }()
	defer func() { cancel(); <-done }()
	var ws *websocket.Conn
	select {
	case ws = <-accepted:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer ws.CloseNow()
	read := func() Message {
		t.Helper()
		for {
			var msg Message
			if err := wsjson.Read(ctx, ws, &msg); err != nil {
				t.Fatal(err)
			}
			// Model detection reports whenever it finishes.
			if msg.T != TypeModels {
				return msg
			}
		}
	}
	send := func(msg Message) {
		t.Helper()
		if err := wsjson.Write(ctx, ws, msg); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(); got.T != TypeHello {
		t.Fatalf("expected hello, got %+v", got)
	}
	requested := time.Now()
	send(Message{T: TypeDirectories, ID: "blocked"})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// An explicit home path is the same in-flight request as an omitted path.
	send(Message{T: TypeDirectories, ID: "duplicate", Body: r.HomeDir + "/."})
	job := &Job{Run: "01938240-6c00-7000-8000-0000000000aa", Issue: "TEST-1", Repo: repo, Branch: "mt/test-1", BaseBranch: "main", ADE: "claude"}
	send(Message{T: TypeStart, Job: job})
	if got := read(); got.T != TypeState || got.Run != job.Run || got.State != "running" {
		t.Fatalf("expected start and report before directory timeout, got %+v", got)
	}
	a, b := read(), read()
	ids := []string{a.ID, b.ID}
	slices.Sort(ids)
	if a.Error != DirectoryPermissionRequired || b.Error != DirectoryPermissionRequired || !slices.Equal(ids, []string{"blocked", "duplicate"}) {
		t.Fatalf("expected shared directory timeout, got %+v and %+v", a, b)
	}
	if elapsed := time.Since(requested); elapsed < 2*time.Second || elapsed > 3500*time.Millisecond {
		t.Fatalf("expected directory deadline at 2s, got %s", elapsed)
	}
	send(Message{T: TypeDirectories, ID: "retry"})
	if got := read(); got.ID != "retry" || got.Error != DirectoryPermissionRequired {
		t.Fatalf("expected original syscall to remain in flight, got %+v", got)
	}
	select {
	case <-started:
		t.Fatal("duplicate started a second filesystem read")
	default:
	}
	send(Message{T: TypeDirectories, ID: "other", Body: filepath.Join(r.HomeDir, "Other")})
	if got := read(); got.ID != "other" || got.Directories == nil || got.Error != "" {
		t.Fatalf("expected an unrelated folder to remain usable, got %+v", got)
	}
}
