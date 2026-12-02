// Package backup writes daily SQLite snapshots with VACUUM INTO and keeps the newest few.
package backup

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// Keep is how many snapshots stay in the backup directory.
	Keep   = 7
	prefix = "my-ticket-"
	suffix = ".db"
	layout = "20060102T150405Z"
)

// Snapshot copies the database into dir and removes all but the newest keep snapshots.
func Snapshot(ctx context.Context, conn *sql.DB, dir string, keep int, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create backup directory: %w", err)
	}
	// VACUUM INTO accepts an existing empty file, so a unique temp file avoids name races
	// and a crash never leaves a half-written file under a snapshot name.
	tmp, err := os.CreateTemp(dir, ".snapshot-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create backup temp file: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close backup temp file: %w", err)
	}
	defer os.Remove(tmpPath)
	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", tmpPath); err != nil {
		return "", fmt.Errorf("vacuum into backup: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return "", fmt.Errorf("restrict backup permissions: %w", err)
	}
	path := filepath.Join(dir, prefix+now.UTC().Format(layout)+suffix)
	if err := os.Rename(tmpPath, path); err != nil {
		return "", fmt.Errorf("move backup into place: %w", err)
	}
	if err := prune(dir, keep); err != nil {
		return path, err
	}
	return path, nil
}

// Latest returns the time of the newest snapshot in dir, or false when there is none.
func Latest(dir string) (time.Time, bool, error) {
	names, err := list(dir)
	if err != nil || len(names) == 0 {
		return time.Time{}, false, err
	}
	at, err := time.Parse(layout, strings.TrimSuffix(strings.TrimPrefix(names[len(names)-1], prefix), suffix))
	if err != nil {
		return time.Time{}, false, fmt.Errorf("parse backup name: %w", err)
	}
	return at, true, nil
}

// Daily takes a snapshot whenever the newest one is a day old, checking every hour until ctx ends.
// Restarts do not add extra snapshots because the schedule is read from the files themselves.
func Daily(ctx context.Context, conn *sql.DB, dir string) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := runIfDue(ctx, conn, dir, time.Now()); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "daily backup", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func runIfDue(ctx context.Context, conn *sql.DB, dir string, now time.Time) error {
	latest, ok, err := Latest(dir)
	if err != nil {
		return err
	}
	if ok && now.Sub(latest) < 24*time.Hour {
		return nil
	}
	path, err := Snapshot(ctx, conn, dir, Keep, now)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "backup written", "path", path)
	return nil
}

func list(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read backup directory: %w", err)
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type().IsRegular() && strings.HasPrefix(name, prefix) && strings.HasSuffix(name, suffix) {
			if _, err := time.Parse(layout, strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)); err == nil {
				names = append(names, name)
			}
		}
	}
	sort.Strings(names)
	return names, nil
}

func prune(dir string, keep int) error {
	names, err := list(dir)
	if err != nil {
		return err
	}
	for len(names) > keep {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
			return fmt.Errorf("remove old backup: %w", err)
		}
		names = names[1:]
	}
	return nil
}
