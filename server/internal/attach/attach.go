// Package attach stores image attachments under the data directory and serves them back.
// Rows live in the synchronized `attachments` table; the bytes stay on disk, named by row id.
package attach

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // register decoders for DecodeConfig
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"my-ticket/server/internal/access"
	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	mtsync "my-ticket/server/internal/sync"
)

const MaxSize = 10 << 20

// Only raster images: SVG and HTML could run script when opened from our origin.
var allowed = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/gif": true}

type Files struct {
	store *mtsync.Store
	conn  *sql.DB
	dir   string
}

func New(store *mtsync.Store, conn *sql.DB, dir string) *Files {
	return &Files{store: store, conn: conn, dir: dir}
}

// Register mounts the routes; the router's auth middleware already guards everything under /api/.
func (f *Files) Register(router chi.Router) {
	router.Post("/api/attachments", f.upload)
	router.Get("/api/attachments/{id}/file", f.download)
}

func (f *Files) path(id string) string { return filepath.Join(f.dir, id) }

type uploaded struct {
	ID       string `json:"id"`
	IssueID  string `json:"issue_id"`
	Filename string `json:"filename"`
	Mime     string `json:"mime"`
	Size     int64  `json:"size"`
	Width    *int   `json:"width"`
	Height   *int   `json:"height"`
	URL      string `json:"url"`
}

func (f *Files) upload(w http.ResponseWriter, r *http.Request) {
	// A little headroom over the file limit for the multipart framing.
	r.Body = http.MaxBytesReader(w, r.Body, MaxSize+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "file too large (max 10MB)", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid multipart form", http.StatusBadRequest)
		return
	}
	defer r.MultipartForm.RemoveAll()
	issueID := r.FormValue("issue_id")
	if _, err := uuid.Parse(issueID); err != nil {
		http.Error(w, "issue_id is required", http.StatusBadRequest)
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "file is required", http.StatusBadRequest)
		return
	}
	defer file.Close()
	if header.Size > MaxSize {
		http.Error(w, "file too large (max 10MB)", http.StatusRequestEntityTooLarge)
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxSize+1))
	if err != nil {
		http.Error(w, "cannot read file", http.StatusBadRequest)
		return
	}
	if len(data) > MaxSize {
		http.Error(w, "file too large (max 10MB)", http.StatusRequestEntityTooLarge)
		return
	}
	// The declared type is client-controlled; trust only what the bytes say.
	kind := http.DetectContentType(data)
	if !allowed[kind] {
		http.Error(w, "only png, jpeg, webp and gif images are allowed", http.StatusUnsupportedMediaType)
		return
	}
	width, height := dimensions(kind, data)
	// The new-issue form quotes the file in the description before the issue exists, so it names the file itself.
	id, err := uuid.NewV7()
	if given := r.FormValue("id"); given != "" {
		parsed, perr := uuid.Parse(given)
		if perr != nil || parsed.String() != given {
			http.Error(w, "id must be a lowercase uuid", http.StatusBadRequest)
			return
		}
		id, err = parsed, nil
	}
	if err != nil {
		f.fail(w, r, fmt.Errorf("generate attachment id: %w", err))
		return
	}
	out := uploaded{
		ID: id.String(), IssueID: issueID, Filename: cleanName(header.Filename, kind), Mime: kind,
		Size: int64(len(data)), URL: "/api/attachments/" + id.String() + "/file",
	}
	if width > 0 && height > 0 {
		out.Width, out.Height = &width, &height
	}
	if err := os.MkdirAll(f.dir, 0o750); err != nil {
		f.fail(w, r, fmt.Errorf("create files directory: %w", err))
		return
	}
	// Exclusive create: a client-chosen id must never overwrite another attachment's bytes.
	if err := writeNew(f.path(out.ID), data); err != nil {
		if errors.Is(err, os.ErrExist) {
			http.Error(w, "attachment id already used", http.StatusConflict)
			return
		}
		f.fail(w, r, fmt.Errorf("write attachment file: %w", err))
		return
	}
	found, taken := true, false
	err = f.store.Write(r.Context(), func(tx *sql.Tx) (bool, error) {
		// Only into an issue of the account's projects (SPEC §13.3).
		_, role, err := access.IssueRole(r.Context(), tx, auth.AccountID(r.Context()), issueID)
		if err != nil {
			return false, fmt.Errorf("look up issue: %w", err)
		}
		if !role.Sees() {
			found = false
			return false, nil
		}
		// A deleted attachment keeps its row after the sweeper removed its
		// file, so the exclusive create above does not catch its id.
		if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM attachments WHERE id = ?)`, out.ID).Scan(&taken); err != nil || taken {
			return false, err
		}
		if err := db.New(tx).CreateAttachment(r.Context(), db.CreateAttachmentParams{
			ID: out.ID, IssueID: issueID, Filename: out.Filename, Mime: out.Mime, Size: out.Size,
			Width: nullInt(out.Width), Height: nullInt(out.Height),
		}); err != nil {
			return false, fmt.Errorf("insert attachment: %w", err)
		}
		if _, err := mtsync.Record(r.Context(), tx, "attachments", out.ID, "put", "", auth.ActorID(r.Context())); err != nil {
			return false, fmt.Errorf("record attachment: %w", err)
		}
		return true, nil
	})
	if err != nil || !found || taken {
		_ = os.Remove(f.path(out.ID))
		switch {
		case err != nil:
			f.fail(w, r, err)
		case taken:
			http.Error(w, "attachment id already used", http.StatusConflict)
		default:
			http.Error(w, "issue not found", http.StatusNotFound)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(out)
}

func writeNew(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return fmt.Errorf("write file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("close file: %w", err)
	}
	return nil
}

func (f *Files) download(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		http.NotFound(w, r)
		return
	}
	row, err := db.New(f.conn).GetAttachment(r.Context(), id)
	if err != nil || row.DeletedAt.Valid || !allowed[row.Mime] {
		http.NotFound(w, r)
		return
	}
	// A file is served while its issue is in one of the account's projects (SPEC §7.6).
	if _, role, err := access.IssueRole(r.Context(), f.conn, auth.AccountID(r.Context()), row.IssueID); err != nil || !role.Sees() {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(f.path(id))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", row.Mime)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": row.Filename}))
	// Bytes never change for an id, but the response is behind login, so keep it out of shared caches.
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", info.ModTime(), file)
}

func (f *Files) fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "attachment request", "error", err)
	http.Error(w, "attachment request failed", http.StatusInternalServerError)
}

// Sweep removes files of attachments that were deleted with their issue or comment.
func (f *Files) Sweep(ctx context.Context) error {
	rows, err := f.conn.QueryContext(ctx, "SELECT id FROM attachments WHERE deleted_at IS NOT NULL")
	if err != nil {
		return fmt.Errorf("list deleted attachments: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("scan deleted attachment: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate deleted attachments: %w", err)
	}
	for _, id := range ids {
		if err := os.Remove(f.path(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove attachment file: %w", err)
		}
	}
	return nil
}

// Run sweeps at start and after every committed change, so deleting a comment frees its files at once.
func (f *Files) Run(ctx context.Context) {
	for {
		wake := f.store.Subscribe()
		if err := f.Sweep(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "sweep attachments", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
	}
}

func nullInt(v *int) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(*v), Valid: true}
}

func dimensions(kind string, data []byte) (int, int) {
	if kind == "image/webp" {
		return webpSize(data)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// webpSize reads the canvas size from the first chunk (lossy, lossless or extended).
func webpSize(b []byte) (int, int) {
	if len(b) < 30 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WEBP" {
		return 0, 0
	}
	switch string(b[12:16]) {
	case "VP8 ":
		if b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0
		}
		return int(b[26]) | int(b[27]&0x3f)<<8, int(b[28]) | int(b[29]&0x3f)<<8
	case "VP8L":
		if b[20] != 0x2f {
			return 0, 0
		}
		bits := uint32(b[21]) | uint32(b[22])<<8 | uint32(b[23])<<16 | uint32(b[24])<<24
		return int(bits&0x3fff) + 1, int(bits>>14&0x3fff) + 1
	case "VP8X":
		return (int(b[24]) | int(b[25])<<8 | int(b[26])<<16) + 1, (int(b[27]) | int(b[28])<<8 | int(b[29])<<16) + 1
	}
	return 0, 0
}

var extensions = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif"}

// cleanName keeps a readable base name: no path parts, no control characters, bounded length.
func cleanName(name, kind string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`[]()<>"`, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	for len(name) > 100 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" || name == "." || name == ".." || name == "/" {
		return "image" + extensions[kind]
	}
	return name
}
