package backup

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"my-ticket/server/internal/db"
)

func TestSnapshotCopiesDataAndKeepsNewest(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "my-ticket.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `INSERT INTO projects(id, key, name, color) VALUES ('p1', 'BAK', 'Backup', 'blue')`); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "backups")
	start := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		snapshots int
		want      int
	}{
		{"first", 1, 1},
		{"up to keep", 6, 7},
		{"over keep", 3, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var last string
			for range tc.snapshots {
				start = start.Add(24 * time.Hour)
				if last, err = Snapshot(ctx, conn, dir, Keep, start); err != nil {
					t.Fatal(err)
				}
			}
			names, err := list(dir)
			if err != nil || len(names) != tc.want {
				t.Fatalf("snapshots = %v (err %v), want %d", names, err, tc.want)
			}
			if names[len(names)-1] != filepath.Base(last) {
				t.Fatalf("newest = %s, want %s", names[len(names)-1], filepath.Base(last))
			}
			info, err := os.Stat(last)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("mode = %v (err %v), want 0600", info.Mode().Perm(), err)
			}
			restored, err := db.Open(ctx, last)
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			var key string
			if err := restored.QueryRowContext(ctx, `SELECT key FROM projects WHERE id = 'p1'`).Scan(&key); err != nil || key != "BAK" {
				t.Fatalf("restored key = %q, err = %v", key, err)
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != Keep {
		t.Fatalf("backup dir has %d entries (err %v), want only %d snapshots", len(entries), err, Keep)
	}
}

func TestRunIfDueTakesOneSnapshotPerDay(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "my-ticket.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	dir := filepath.Join(t.TempDir(), "backups")
	now := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		after time.Duration
		want  int
	}{
		{"no snapshot yet", 0, 1},
		{"restart within a day", time.Hour, 1},
		{"almost a day", 22 * time.Hour, 1},
		{"a day later", 24 * time.Hour, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := runIfDue(ctx, conn, dir, now.Add(tc.after)); err != nil {
				t.Fatal(err)
			}
			names, err := list(dir)
			if err != nil || len(names) != tc.want {
				t.Fatalf("snapshots = %v (err %v), want %d", names, err, tc.want)
			}
		})
	}
}
