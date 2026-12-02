package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"my-ticket/server/internal/db"
)

func TestOpenMigratesAndSeedsOnce(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "data #1?", "my-ticket.db")
	for _, tc := range []struct{ phase, maxRunning string }{
		{"first startup", "2"},
		{"restart", "3"},
	} {
		t.Run(tc.phase, func(t *testing.T) {
			conn, err := db.Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()

			for table, want := range map[string]int{"actors": 3, "bots": 2, "settings": 1, "projects": 0} {
				var got int
				if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&got); err != nil || got != want {
					t.Fatalf("%s count = %d, want %d (err: %v)", table, got, want, err)
				}
			}

			var humanName, botName, ade, model, role, scope string
			var effort sql.NullString
			var enabled bool
			if err := conn.QueryRowContext(ctx, `SELECT name FROM actors WHERE kind = 'human'`).Scan(&humanName); err != nil || humanName != "나" {
				t.Fatalf("human name = %q, err = %v", humanName, err)
			}
			if err := conn.QueryRowContext(ctx, `SELECT a.name, b.ade, b.model, b.effort, b.role, b.scope, b.enabled
				FROM bots b JOIN actors a ON a.id = b.actor_id WHERE a.name = 'claude-opus'`).
				Scan(&botName, &ade, &model, &effort, &role, &scope, &enabled); err != nil {
				t.Fatal(err)
			}
			if botName != "claude-opus" || ade != "claude" || model != "opus" || effort.Valid || role != "worker" || scope != "commit" || !enabled {
				t.Fatalf("unexpected seed bot: %q %q %q %v %q %q %v", botName, ade, model, effort, role, scope, enabled)
			}

			// The orchestrator is the same agent with the orchestrator role, and
			// clients that synced before it was added read it from the change log.
			var orchRole, orchModel, orchInstructions string
			if err := conn.QueryRowContext(ctx, `SELECT b.role, b.model, b.instructions FROM bots b JOIN actors a ON a.id = b.actor_id
				WHERE a.name = 'orchestrator'`).Scan(&orchRole, &orchModel, &orchInstructions); err != nil ||
				orchRole != "orchestrator" || orchModel != "opus" || !strings.Contains(orchInstructions, "mt approve") {
				t.Fatalf("orchestrator bot: %q %q %v", orchRole, orchModel, err)
			}
			var logged int
			if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM changes WHERE entity_id = '01938240-6c00-7000-8000-000000000003'
				AND json_extract(row, '$.deleted_at') IS NULL`).Scan(&logged); err != nil || logged != 2 {
				t.Fatalf("orchestrator changes = %d, %v", logged, err)
			}

			queries := db.New(conn)
			const key = "max_running"
			setting, err := queries.GetSetting(ctx, key)
			if err != nil || setting.Value != tc.maxRunning {
				t.Fatalf("setting = %+v, want %q (err: %v)", setting, tc.maxRunning, err)
			}
			if err := queries.UpdateSetting(ctx, db.UpdateSettingParams{Key: key, Value: "3"}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSQLitePragmasPerConnection(t *testing.T) {
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "my-ticket.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for range 2 {
		c, err := conn.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for pragma, want := range map[string]string{"journal_mode": "wal", "foreign_keys": "1"} {
			var got string
			if err := c.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil || got != want {
				t.Fatalf("%s = %q, want %q (err: %v)", pragma, got, want, err)
			}
		}
	}
}

func TestSQLiteConstraints(t *testing.T) {
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "my-ticket.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	const projectID = "01938240-6c00-7000-8000-000000000010"
	const insertProject = `INSERT INTO projects (id, name, key, color) VALUES (?, 'Example', ?, 'blue')`
	if _, err := conn.ExecContext(ctx, insertProject, projectID, "DEMO"); err != nil {
		t.Fatal(err)
	}
	const insertIssue = `INSERT INTO issues (id, project_id, title, reviewer_id, created_by, status, priority)
		SELECT ?, ?, 'Example issue', id, id, ?, ? FROM actors WHERE kind = 'human'`
	id := "01938240-6c00-7000-8000-000000000011"
	for _, tc := range []struct {
		name, query string
		args        []any
		code        int
	}{
		{"duplicate project key", insertProject, []any{id, "DEMO"}, sqlite3.SQLITE_CONSTRAINT_UNIQUE},
		{"project key lowercase", insertProject, []any{id, "demo"}, sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"project key too short", insertProject, []any{id, "A"}, sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"project key too long", insertProject, []any{id, "ABCDEF"}, sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"invalid status", insertIssue, []any{id, projectID, "invalid", 0}, sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"invalid priority", insertIssue, []any{id, projectID, "todo", 5}, sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"fractional priority", insertIssue, []any{id, projectID, "todo", 1.5}, sqlite3.SQLITE_CONSTRAINT_CHECK},
		{"missing project", insertIssue, []any{id, id, "todo", 0}, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := conn.ExecContext(ctx, tc.query, tc.args...)
			var constraint *sqlite.Error
			if !errors.As(err, &constraint) || constraint.Code() != tc.code {
				t.Fatalf("got %v, want SQLite code %d", err, tc.code)
			}
		})
	}

	if _, err := conn.ExecContext(ctx, insertIssue, id, projectID, "todo", 0); err != nil {
		t.Fatal(err)
	}
	issue, err := db.New(conn).GetIssue(ctx, id)
	if err != nil || issue.Number.Valid || issue.Status != "todo" {
		t.Fatalf("unnumbered issue = %+v, err = %v", issue, err)
	}
}
