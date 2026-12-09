package db_test

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
)

// Upgrading a 0.2.0 database moves each project's finish settings to its
// owner's run settings, and the owner's bots run as before (SPEC §6.4 0.3.0
// step 1). Devices that synced before read both rows from the change log.
func TestRunSettingsUpgrade(t *testing.T) {
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "my-ticket.db")+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.MigrateTo(t.Context(), conn, 22); err != nil {
		t.Fatal(err)
	}
	const (
		bot      = "01938240-6c00-7000-8000-000000000002"
		invited  = "01a00000-0000-7000-8000-0000000000b1"
		review   = "01a00000-0000-7000-8000-000000000101"
		merge    = "01a00000-0000-7000-8000-000000000102"
		deploy   = "01a00000-0000-7000-8000-000000000103"
		archived = "01a00000-0000-7000-8000-000000000104"
		gone     = "01a00000-0000-7000-8000-000000000105"
		theirs   = "01a00000-0000-7000-8000-000000000106"
	)
	exec(t, conn,
		`INSERT INTO actors (id, kind, name, login) VALUES ('`+invited+`', 'human', '민지', 'minji')`,
		`INSERT INTO accounts (actor_id) VALUES ('`+invited+`')`,
		`INSERT INTO projects (id, name, key, color, owner_id) VALUES ('`+review+`', 'Review', 'REV', 'blue', '`+firstAccount+`')`,
		`INSERT INTO projects (id, name, key, color, owner_id, finish, test_cmd) VALUES ('`+merge+`', 'Merge', 'MRG', 'red', '`+firstAccount+`', 'merge', 'make test')`,
		`INSERT INTO projects (id, name, key, color, owner_id, finish, test_cmd, deploy_cmd, push_after_merge, default_branch)
			VALUES ('`+deploy+`', 'Deploy', 'DEP', 'green', '`+firstAccount+`', 'deploy', 'make test', 'make deploy', 1, 'trunk')`,
		`INSERT INTO projects (id, name, key, color, owner_id, finish, archived_at) VALUES ('`+archived+`', 'Old', 'OLD', 'gray', '`+firstAccount+`', 'merge', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO projects (id, name, key, color, owner_id, finish, deleted_at) VALUES ('`+gone+`', 'Gone', 'GONE', 'gray', '`+firstAccount+`', 'deploy', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO projects (id, name, key, color, owner_id, finish, deploy_cmd) VALUES ('`+theirs+`', 'Theirs', 'THR', 'blue', '`+invited+`', 'deploy', 'make ship')`,
	)
	runs := map[string]string{}
	for i, project := range []string{review, merge, deploy} {
		issue := "01a00000-0000-7000-8000-00000000020" + string(rune('1'+i))
		run := "01a00000-0000-7000-8000-00000000030" + string(rune('1'+i))
		exec(t, conn,
			`INSERT INTO issues (id, project_id, number, title, status, assignee_id, reviewer_id, created_by)
				VALUES ('`+issue+`', '`+project+`', 1, '일', 'in_progress', '`+bot+`', '`+firstAccount+`', '`+firstAccount+`')`,
			`INSERT INTO runs (id, issue_id, bot_id, state, ade) VALUES ('`+run+`', '`+issue+`', '`+bot+`', 'running', 'claude')`,
		)
		runs[project] = run
	}
	var seq int64
	if err := conn.QueryRowContext(t.Context(), `SELECT COALESCE(max(seq), 0) FROM changes`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateTo(t.Context(), conn, 23); err != nil {
		t.Fatal(err)
	}

	// One row per live project, the owner's, with the project's values.
	got := column(t, conn, `SELECT project_id || ' ' || account_id || ' ' || finish || ' ' || COALESCE(test_cmd, '-') || ' ' ||
		COALESCE(deploy_cmd, '-') || ' ' || push_after_merge || ' ' || (deleted_at IS NULL) FROM run_settings ORDER BY project_id`)
	want := []string{
		review + " " + firstAccount + " review - - 0 1",
		merge + " " + firstAccount + " merge make test - 0 1",
		deploy + " " + firstAccount + " deploy make test make deploy 1 1",
		archived + " " + firstAccount + " merge - - 0 1",
		theirs + " " + invited + " deploy - make ship 0 1",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("run settings:\n%v\nwant:\n%v", got, want)
	}
	canonicalV7(t, column(t, conn, `SELECT id FROM run_settings`))
	if got := column(t, conn, `SELECT name FROM pragma_table_info('projects') WHERE name IN ('finish', 'test_cmd', 'deploy_cmd', 'push_after_merge')`); len(got) != 0 {
		t.Fatalf("projects still has %v", got)
	}

	// The change log carries each row with its scope, and every project again
	// without the moved columns.
	logged := column(t, conn, `SELECT entity || ' ' || op || ' ' || COALESCE(project_id, '-') || ' ' || COALESCE(account_id, '-') || ' ' ||
		CASE entity WHEN 'run_settings' THEN json_extract(row, '$.project_id') || ' ' || json_extract(row, '$.finish') || ' ' ||
			json_type(row, '$.push_after_merge') ELSE json_extract(row, '$.id') || ' ' || (json_type(row, '$.finish') IS NULL) END
		FROM changes WHERE seq > ? ORDER BY seq`, seq)
	wantLogged := []string{
		"run_settings put - " + firstAccount + " " + review + " review false",
		"run_settings put - " + firstAccount + " " + merge + " merge false",
		"run_settings put - " + firstAccount + " " + deploy + " deploy true",
		"run_settings put - " + firstAccount + " " + archived + " merge false",
		"run_settings put - " + invited + " " + theirs + " deploy false",
		"projects put " + review + " - " + review + " 1",
		"projects put " + merge + " - " + merge + " 1",
		"projects put " + deploy + " - " + deploy + " 1",
		"projects put " + archived + " - " + archived + " 1",
		"projects delete " + gone + " - " + gone + " 1",
		"projects put " + theirs + " - " + theirs + " 1",
	}
	slices.Sort(logged[:5])
	slices.Sort(wantLogged[:5])
	if !slices.Equal(logged, wantLogged) {
		t.Fatalf("change log:\n%v\nwant:\n%v", logged, wantLogged)
	}
	var text string
	if err := conn.QueryRowContext(t.Context(), `SELECT row FROM changes WHERE entity = 'projects' AND entity_id = ? AND seq > ?`, deploy, seq).Scan(&text); err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(text), &row); err != nil {
		t.Fatal(err)
	}
	if row["default_branch"] != "trunk" || row["owner_id"] != firstAccount || row["next_number"] != float64(1) {
		t.Fatalf("logged project row: %v", row)
	}

	// The owner's bot reads what the project had, also once 0.4.0 turned the
	// finish mode into finish steps (a runner before 0.4.0 reads Finish).
	if err := db.MigrateTo(t.Context(), conn, 28); err != nil {
		t.Fatal(err)
	}
	for project, want := range map[string][4]string{
		review: {"review", "", "", "false"},
		merge:  {"merge", "make test", "", "false"},
		deploy: {"deploy", "make test", "make deploy", "true"},
	} {
		b, err := mutate.LoadBrief(t.Context(), conn, runs[project])
		if err != nil {
			t.Fatal(err)
		}
		if got := [4]string{b.Finish, b.TestCmd, b.DeployCmd, map[bool]string{true: "true", false: "false"}[b.Push]}; got != want {
			t.Errorf("brief in %s: %v, want %v", project, got, want)
		}
	}
}
