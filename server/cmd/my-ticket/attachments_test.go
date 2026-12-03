package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"my-ticket/server/internal/attach"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

func TestAttachments(t *testing.T) {
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	password := rand.Text()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a, err := auth.New(t.Context(), conn, string(hash), rand.Text()+rand.Text())
	if err != nil {
		t.Fatal(err)
	}
	store := mtsync.New(conn)
	dir := filepath.Join(t.TempDir(), "files")
	router, _, _ := newRouter(conn, store, a, dir, testBuild)
	sweeper := attach.New(store, conn, dir)

	serve := func(req *http.Request, cookie *http.Cookie) *httptest.ResponseRecorder {
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	login, err := json.Marshal(map[string]string{"password": password})
	if err != nil {
		t.Fatal(err)
	}
	loginReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/login", bytes.NewReader(login))
	loginReq.Header.Set("Content-Type", "application/json")
	cookies := serve(loginReq, nil).Result().Cookies()
	if len(cookies) != 1 {
		t.Fatal("missing login cookie")
	}
	cookie := cookies[0]

	newID := func() string {
		id, err := uuid.NewV7()
		if err != nil {
			t.Fatal(err)
		}
		return id.String()
	}
	mutateAll := func(batch ...map[string]any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"mutations": batch})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/mutations", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := serve(req, cookie)
		var out struct{ Results []mutate.Result }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("mutations: %d %s", rec.Code, rec.Body)
		}
		for _, r := range out.Results {
			if !r.OK {
				t.Fatalf("mutation rejected: %+v", r)
			}
		}
	}
	projectID, issueID := newID(), newID()
	mutateAll(
		map[string]any{"id": newID(), "name": "project.create", "args": map[string]string{"id": projectID, "name": "Fake", "key": "TEST", "color": "blue"}},
		map[string]any{"id": newID(), "name": "issue.create", "args": map[string]string{"id": issueID, "title": "Fake", "project_id": projectID}},
	)

	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 7, 5))); err != nil {
		t.Fatal(err)
	}
	upload := func(issue, name string, data []byte, cookie *http.Cookie, id ...string) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		if err := w.WriteField("issue_id", issue); err != nil {
			t.Fatal(err)
		}
		for _, given := range id {
			if err := w.WriteField("id", given); err != nil {
				t.Fatal(err)
			}
		}
		part, err := w.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/attachments", &body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		return serve(req, cookie)
	}
	download := func(id string, cookie *http.Cookie) *httptest.ResponseRecorder {
		return serve(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/attachments/"+id+"/file", nil), cookie)
	}

	if rec := upload(issueID, "a.png", pngData.Bytes(), nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous upload: %d", rec.Code)
	}
	rec := upload(issueID, "../screen shot[1].png", pngData.Bytes(), cookie)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	var made struct {
		ID, Filename, Mime, URL string
		Size                    int64
		Width, Height           int
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil {
		t.Fatal(err)
	}
	if made.Mime != "image/png" || made.Width != 7 || made.Height != 5 || made.Size != int64(pngData.Len()) || made.Filename != "screen shot1.png" || made.URL != "/api/attachments/"+made.ID+"/file" {
		t.Fatalf("unexpected upload result: %+v", made)
	}

	// Login is required for the file address itself, not only for the API.
	if rec := download(made.ID, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous download: %d", rec.Code)
	}
	got := download(made.ID, cookie)
	if got.Code != http.StatusOK || got.Header().Get("Content-Type") != "image/png" || !bytes.Equal(got.Body.Bytes(), pngData.Bytes()) ||
		got.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download: %d %v", got.Code, got.Header())
	}
	if rec := download(newID(), cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown attachment: %d", rec.Code)
	}

	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`)
	huge := append(append([]byte{}, pngData.Bytes()...), make([]byte, attach.MaxSize)...)
	for _, tc := range []struct {
		name string
		file string
		data []byte
		code int
	}{
		{"text", "notes.txt", []byte("hello"), http.StatusUnsupportedMediaType},
		{"text named png", "fake.png", []byte("not an image"), http.StatusUnsupportedMediaType},
		{"svg", "a.svg", svg, http.StatusUnsupportedMediaType},
		{"empty", "empty.png", nil, http.StatusUnsupportedMediaType},
		{"over 10MB", "big.png", huge, http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := upload(issueID, tc.file, tc.data, cookie); rec.Code != tc.code {
				t.Fatalf("got %d (%s), want %d", rec.Code, strings.TrimSpace(rec.Body.String()), tc.code)
			}
		})
	}
	if rec := upload(newID(), "a.png", pngData.Bytes(), cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("upload to a missing issue: %d", rec.Code)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("rejected uploads left files behind: %v, %v", entries, err)
	}

	// The new-issue form names the file before the issue exists, so a given id is kept. It must not take over another file's id.
	chosen := newID()
	if rec := upload(issueID, "named.png", pngData.Bytes(), cookie, chosen); rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"id":"`+chosen+`"`) {
		t.Fatalf("upload with a given id: %d %s", rec.Code, rec.Body)
	}
	if rec := download(chosen, cookie); rec.Code != http.StatusOK {
		t.Fatalf("download of a given id: %d", rec.Code)
	}
	for name, id := range map[string]string{"taken": chosen, "not a uuid": "../x", "upper case": strings.ToUpper(newID())} {
		want := http.StatusBadRequest
		if name == "taken" {
			want = http.StatusConflict
		}
		if rec := upload(issueID, "again.png", pngData.Bytes(), cookie, id); rec.Code != want {
			t.Fatalf("%s id: got %d, want %d", name, rec.Code, want)
		}
	}
	if rec := upload(newID(), "a.png", pngData.Bytes(), cookie, newID()); rec.Code != http.StatusNotFound {
		t.Fatalf("given id to a missing issue: %d", rec.Code)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatalf("rejected uploads left files behind: %v, %v", entries, err)
	}

	// A comment that quotes the image claims it, and deleting the comment frees the file.
	commentID := newID()
	mutateAll(map[string]any{"id": newID(), "name": "comment.create", "args": map[string]string{"id": commentID, "issue_id": issueID, "body": "![shot](" + made.URL + ")"}})
	row, err := db.New(conn).GetAttachment(t.Context(), made.ID)
	if err != nil || !row.CommentID.Valid || row.CommentID.String != commentID {
		t.Fatalf("comment did not claim attachment: %+v, %v", row, err)
	}
	mutateAll(map[string]any{"id": newID(), "name": "comment.delete", "args": map[string]string{"id": commentID}})
	if err := sweeper.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, made.ID)); !os.IsNotExist(err) {
		t.Fatalf("file survived its comment: %v", err)
	}
	if rec := download(made.ID, cookie); rec.Code != http.StatusNotFound {
		t.Fatalf("download after delete: %d", rec.Code)
	}
	// The id of a deleted attachment whose file is gone is taken like a live one (SPEC §13.4).
	if rec := upload(issueID, "again.png", pngData.Bytes(), cookie, made.ID); rec.Code != http.StatusConflict {
		t.Fatalf("deleted attachment's id: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, made.ID)); !os.IsNotExist(err) {
		t.Fatalf("refused upload left its file: %v", err)
	}

	// An image the description also quotes outlives the comment; deleting the issue removes everything.
	second := upload(issueID, "b.png", pngData.Bytes(), cookie)
	var kept struct{ ID, URL string }
	if err := json.Unmarshal(second.Body.Bytes(), &kept); err != nil || second.Code != http.StatusCreated {
		t.Fatalf("second upload: %d", second.Code)
	}
	quote := "![b](" + kept.URL + ")"
	commentID = newID()
	mutateAll(
		map[string]any{"id": newID(), "name": "issue.update", "args": map[string]any{"id": issueID, "patch": map[string]string{"description": quote}}},
		map[string]any{"id": newID(), "name": "comment.create", "args": map[string]string{"id": commentID, "issue_id": issueID, "body": quote}},
		map[string]any{"id": newID(), "name": "comment.delete", "args": map[string]string{"id": commentID}},
	)
	if err := sweeper.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if rec := download(kept.ID, cookie); rec.Code != http.StatusOK {
		t.Fatalf("quoted attachment was removed with the comment: %d", rec.Code)
	}
	mutateAll(map[string]any{"id": newID(), "name": "issue.delete", "args": map[string]string{"id": issueID}})
	if err := sweeper.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("files left after issue delete: %v, %v", entries, err)
	}
	changes, err := db.New(conn).ListChanges(t.Context(), db.ListChangesParams{PageSize: 1000})
	if err != nil {
		t.Fatal(err)
	}
	var puts, deletes int
	for _, c := range changes {
		if c.Entity == "attachments" && c.Op == "put" {
			puts++
		}
		if c.Entity == "attachments" && c.Op == "delete" {
			deletes++
		}
	}
	if puts < 4 || deletes != 3 {
		t.Fatalf("attachment changes did not reach the sync log: %d puts, %d deletes", puts, deletes)
	}
}
