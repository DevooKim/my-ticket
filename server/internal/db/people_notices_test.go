package db_test

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"my-ticket/server/internal/db"
)

// Upgrading a 0.2.0 database rebuilds notices for people notices (SPEC §6.4
// 0.3.0 step 2) while keeping every existing inbox item and change row intact.
func TestUpgradePreserves020Notices(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "my-ticket.db")
	conn, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}

	// Rewind to before migration 00024 so notices has the pre-0.3.0 schema.
	for _, query := range []string{
		`DELETE FROM goose_db_version WHERE version_id >= 24`,
		`ALTER TABLE bots DROP COLUMN run_mode`,              // 00029
		`ALTER TABLE projects DROP COLUMN instructions`,      // 00028
		`ALTER TABLE project_repos DROP COLUMN branch_found`, // 00026
		`ALTER TABLE project_repos DROP COLUMN branch_checked`,
		`ALTER TABLE run_settings ADD COLUMN finish TEXT NOT NULL DEFAULT 'review' CHECK (finish IN ('review', 'merge', 'deploy'))`,
		`ALTER TABLE run_settings DROP COLUMN approve`,
		`ALTER TABLE issues DROP COLUMN run_by`, // 00025
		`DROP TABLE notices`,
		`CREATE TABLE notices (
			id TEXT PRIMARY KEY NOT NULL,
			type TEXT NOT NULL CHECK (type IN ('review', 'question', 'failed')),
			issue_id TEXT NOT NULL REFERENCES issues(id),
			run_id TEXT REFERENCES runs(id),
			read_at TEXT,
			resolved_at TEXT,
			deleted_at TEXT,
			body TEXT NOT NULL DEFAULT '',
			in_terminal BOOLEAN NOT NULL DEFAULT FALSE CHECK (in_terminal IN (0, 1)),
			created_at TEXT,
			account_id TEXT REFERENCES actors(id)
		)`,
		`CREATE UNIQUE INDEX notices_open ON notices(run_id, type, in_terminal) WHERE resolved_at IS NULL AND deleted_at IS NULL`,
		`CREATE INDEX notices_account ON notices(account_id) WHERE resolved_at IS NULL AND deleted_at IS NULL`,
	} {
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}

	const (
		first   = "01938240-6c00-7000-8000-000000000001"
		project = "01a00000-0000-7000-8000-000000000101"
		issue   = "01a00000-0000-7000-8000-000000000201"
		n1      = "01a00000-0000-7000-8000-000000000301"
		n2      = "01a00000-0000-7000-8000-000000000302"
	)
	for _, query := range []string{
		`INSERT INTO projects (id, name, key, color, owner_id) VALUES ('` + project + `', '웹 앱', 'WEB', 'blue', '` + first + `')`,
		`INSERT INTO issues (id, project_id, number, title, reviewer_id, created_by) VALUES ('` + issue + `', '` + project + `', 1, '로그인', '` + first + `', '` + first + `')`,
		`INSERT INTO notices (id, type, issue_id, body, in_terminal, created_at, account_id) VALUES ('` + n1 + `', 'review', '` + issue + `', '요약', 0, '2026-01-01T00:00:00.000Z', '` + first + `')`,
		`INSERT INTO notices (id, type, issue_id, body, in_terminal, created_at, resolved_at, account_id) VALUES ('` + n2 + `', 'question', '` + issue + `', '질문', 1, '2026-01-01T00:01:00.000Z', '2026-01-01T00:02:00.000Z', '` + first + `')`,
		`INSERT INTO changes (entity, entity_id, op, row, account_id) VALUES ('notices', '` + n1 + `', 'put', '{"id":"` + n1 + `"}', '` + first + `')`,
	} {
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	var changesBefore int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM changes WHERE entity = 'notices'`).Scan(&changesBefore); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	conn, err = db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	var kind, body, createdAt, accountID string
	var issueID, actorID, projectID, resolvedAt sql.NullString
	var inTerm bool
	if err := conn.QueryRowContext(ctx, `SELECT type, issue_id, body, in_terminal, created_at, resolved_at, account_id, actor_id, project_id
		FROM notices WHERE id = ?`, n1).Scan(&kind, &issueID, &body, &inTerm, &createdAt, &resolvedAt, &accountID, &actorID, &projectID); err != nil {
		t.Fatal(err)
	}
	if kind != "review" || issueID.String != issue || body != "요약" || inTerm || resolvedAt.Valid || accountID != first || actorID.Valid || projectID.Valid {
		t.Fatalf("unexpected migrated notice n1: %q %v %q %v %v %q %v %v", kind, issueID, body, inTerm, resolvedAt, accountID, actorID, projectID)
	}
	if err := conn.QueryRowContext(ctx, `SELECT type, in_terminal, resolved_at FROM notices WHERE id = ?`, n2).Scan(&kind, &inTerm, &resolvedAt); err != nil {
		t.Fatal(err)
	}
	if kind != "question" || !inTerm || !resolvedAt.Valid {
		t.Fatalf("unexpected migrated notice n2: %q %v %v", kind, inTerm, resolvedAt)
	}
	var changesAfter int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM changes WHERE entity = 'notices'`).Scan(&changesAfter); err != nil || changesAfter != changesBefore {
		t.Fatalf("changes count = %d, want %d (err: %v)", changesAfter, changesBefore, err)
	}

	// New kinds work, including added with a null issue_id.
	for _, query := range []string{
		`INSERT INTO notices (id, type, issue_id, actor_id, account_id, created_at) VALUES ('01a00000-0000-7000-8000-000000000303', 'assigned', '` + issue + `', '` + first + `', '` + first + `', '2026-01-01T00:03:00.000Z')`,
		`INSERT INTO notices (id, type, issue_id, body, actor_id, account_id, created_at) VALUES ('01a00000-0000-7000-8000-000000000304', 'mention', '` + issue + `', '@minji 확인', '` + first + `', '` + first + `', '2026-01-01T00:04:00.000Z')`,
		`INSERT INTO notices (id, type, issue_id, project_id, actor_id, account_id, created_at) VALUES ('01a00000-0000-7000-8000-000000000305', 'added', NULL, '` + project + `', '` + first + `', '` + first + `', '2026-01-01T00:05:00.000Z')`,
	} {
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO notices (id, type, account_id) VALUES ('01a00000-0000-7000-8000-000000000306', 'bogus', '`+first+`')`)
	var constraint *sqlite.Error
	if !errors.As(err, &constraint) || constraint.Code() != sqlite3.SQLITE_CONSTRAINT_CHECK {
		t.Fatalf("bogus type err = %v, want CHECK constraint", err)
	}
}
