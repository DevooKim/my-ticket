package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"

	"my-ticket/server/internal/db"
)

const firstAccount = "01938240-6c00-7000-8000-000000000001"

// oldDatabase is a database as the release before 00021 left it.
func oldDatabase(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "my-ticket.db")+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.MigrateTo(t.Context(), conn, 20); err != nil {
		t.Fatal(err)
	}
	return conn
}

func exec(t *testing.T, conn *sql.DB, statements ...string) {
	t.Helper()
	for _, s := range statements {
		if _, err := conn.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func upgrade(t *testing.T, conn *sql.DB) {
	t.Helper()
	if err := db.MigrateTo(t.Context(), conn, 21); err != nil {
		t.Fatal(err)
	}
}

func column(t *testing.T, conn *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := conn.QueryContext(t.Context(), query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s sql.NullString
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s.String)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func canonicalV7(t *testing.T, ids []string) {
	t.Helper()
	for _, id := range ids {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed.String() != id || parsed.Version() != 7 || parsed.Variant() != uuid.RFC4122 {
			t.Fatalf("%q is not a canonical UUIDv7", id)
		}
	}
	if len(slices.Compact(slices.Sorted(slices.Values(ids)))) != len(ids) {
		t.Fatalf("ids repeat: %v", ids)
	}
}

// Upgrading gives the first account everything a 0.1.0 or MY-82 database
// holds (SPEC §6.4 0.2.0 steps 3, 5, 6 and 9).
func TestOwnershipUpgrade(t *testing.T) {
	conn := oldDatabase(t)
	const (
		invited  = "01a00000-0000-7000-8000-0000000000b1"
		web      = "01a00000-0000-7000-8000-000000000101"
		app      = "01a00000-0000-7000-8000-000000000102"
		archived = "01a00000-0000-7000-8000-000000000103"
		gone     = "01a00000-0000-7000-8000-000000000104"
		webIssue = "01a00000-0000-7000-8000-000000000201"
		appIssue = "01a00000-0000-7000-8000-000000000202"
		bug      = "01a00000-0000-7000-8000-000000000301" // on issues of two projects
		idea     = "01a00000-0000-7000-8000-000000000302" // on no issue
		old      = "01a00000-0000-7000-8000-000000000303" // deleted before
	)
	exec(t, conn,
		`INSERT INTO actors (id, kind, name, login) VALUES ('`+invited+`', 'human', '민지', 'minji')`,
		`INSERT INTO accounts (actor_id) VALUES ('`+invited+`')`,
		`INSERT INTO projects (id, name, key, color) VALUES ('`+web+`', 'Web', 'WEB', 'blue'), ('`+app+`', 'App', 'APP', 'red')`,
		`INSERT INTO projects (id, name, key, color, archived_at) VALUES ('`+archived+`', 'Old', 'OLD', 'gray', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO projects (id, name, key, color, deleted_at) VALUES ('`+gone+`', 'Gone', 'GONE', 'gray', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO issues (id, project_id, number, title, reviewer_id, created_by) VALUES
			('`+webIssue+`', '`+web+`', 1, '목록', '`+firstAccount+`', '`+firstAccount+`'),
			('`+appIssue+`', '`+app+`', 1, '상세', '`+firstAccount+`', '`+firstAccount+`')`,
		`INSERT INTO labels (id, name, color) VALUES ('`+bug+`', '버그', 'red'), ('`+idea+`', '아이디어', 'green')`,
		`INSERT INTO labels (id, name, color, deleted_at) VALUES ('`+old+`', '옛것', 'gray', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO issue_labels (id, issue_id, label_id) VALUES
			('01a00000-0000-7000-8000-000000000401', '`+webIssue+`', '`+bug+`'),
			('01a00000-0000-7000-8000-000000000402', '`+appIssue+`', '`+bug+`')`,
		`INSERT INTO notices (id, type, issue_id, body, created_at) VALUES ('01a00000-0000-7000-8000-000000000501', 'review', '`+webIssue+`', '끝', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO settings (key, value) VALUES ('push_failed', 'false')`,
		`INSERT INTO push_subscriptions (id, hash, endpoint, p256dh, auth, created_at) VALUES
			('01a00000-0000-7000-8000-000000000601', x'01', 'https://push.example.invalid/a', 'k', 'a', '2026-01-01T00:00:00.000Z')`,
	)
	upgrade(t, conn)

	if got := column(t, conn, `SELECT DISTINCT owner_id FROM projects`); !slices.Equal(got, []string{firstAccount}) {
		t.Fatalf("project owners = %v", got)
	}
	members := column(t, conn, `SELECT project_id || ' ' || actor_id || ' ' || role FROM project_members ORDER BY project_id`)
	if want := []string{web + " " + firstAccount + " owner", app + " " + firstAccount + " owner",
		archived + " " + firstAccount + " owner", gone + " " + firstAccount + " owner"}; !slices.Equal(members, want) {
		t.Fatalf("members = %v", members)
	}
	canonicalV7(t, column(t, conn, `SELECT id FROM project_members`))
	if got := column(t, conn, `SELECT account_id FROM notices`); !slices.Equal(got, []string{firstAccount}) {
		t.Fatalf("notice accounts = %v", got)
	}

	settings := column(t, conn, `SELECT account_id || ' ' || key || '=' || value FROM settings ORDER BY account_id, key`)
	if want := []string{firstAccount + " max_running=2", firstAccount + " push_failed=false", invited + " max_running=2"}; !slices.Equal(settings, want) {
		t.Fatalf("settings = %v", settings)
	}
	canonicalV7(t, column(t, conn, `SELECT id FROM settings`))
	// Devices drop the rows they kept under the key.
	if got := column(t, conn, `SELECT entity_id FROM changes WHERE entity = 'settings' AND op = 'delete' ORDER BY entity_id`); !slices.Equal(got, []string{"max_running", "push_failed"}) {
		t.Fatalf("settings tombstones = %v", got)
	}
	if got := column(t, conn, `SELECT account_id FROM push_subscriptions`); !slices.Equal(got, []string{firstAccount}) {
		t.Fatalf("push accounts = %v", got)
	}

	// A label on two projects' issues becomes one label in each, with its issues.
	for _, tc := range []struct{ issue, project string }{{webIssue, web}, {appIssue, app}} {
		label := column(t, conn, `SELECT l.project_id || ' ' || l.name || ' ' || l.color FROM issue_labels il JOIN labels l ON l.id = il.label_id
			WHERE il.issue_id = ? AND il.deleted_at IS NULL AND l.deleted_at IS NULL`, tc.issue)
		if want := []string{tc.project + " 버그 red"}; !slices.Equal(label, want) {
			t.Fatalf("label of %s = %v", tc.issue, label)
		}
	}
	// A label no issue carries goes to every project of the first account that is not deleted.
	if got := column(t, conn, `SELECT project_id FROM labels WHERE name = '아이디어' AND deleted_at IS NULL ORDER BY project_id`); !slices.Equal(got, []string{web, app, archived}) {
		t.Fatalf("unused label copies = %v", got)
	}
	if got := column(t, conn, `SELECT id FROM labels WHERE project_id IS NULL AND deleted_at IS NULL`); len(got) != 0 {
		t.Fatalf("old labels still live: %v", got)
	}
	live := column(t, conn, `SELECT id FROM labels WHERE deleted_at IS NULL`)
	canonicalV7(t, live)
	if len(live) != 5 {
		t.Fatalf("live labels = %d, want 5", len(live))
	}
	logged := column(t, conn, `SELECT op || ' ' || entity_id FROM changes WHERE entity = 'labels'`)
	for _, want := range []string{"delete " + bug, "delete " + idea} {
		if !slices.Contains(logged, want) {
			t.Fatalf("label changes %v miss %q", logged, want)
		}
	}
	if slices.Contains(logged, "delete "+old) {
		t.Fatal("a label deleted before is logged again")
	}
	if got := column(t, conn, `SELECT count(*) FROM changes WHERE entity = 'issue_labels'`); !slices.Equal(got, []string{"2"}) {
		t.Fatalf("issue label changes = %v", got)
	}
}

// With no project at all, labels are only deleted.
func TestOwnershipUpgradeWithoutProjects(t *testing.T) {
	conn := oldDatabase(t)
	exec(t, conn, `INSERT INTO labels (id, name, color) VALUES ('01a00000-0000-7000-8000-000000000301', '버그', 'red')`)
	upgrade(t, conn)
	if got := column(t, conn, `SELECT id FROM labels WHERE deleted_at IS NULL`); len(got) != 0 {
		t.Fatalf("labels = %v, want none", got)
	}
	if got := column(t, conn, `SELECT op FROM changes WHERE entity = 'labels'`); !slices.Equal(got, []string{"delete"}) {
		t.Fatalf("label changes = %v", got)
	}
	var n int
	if err := conn.QueryRowContext(context.Background(), `SELECT count(*) FROM project_members`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("members = %d, %v", n, err)
	}
}
