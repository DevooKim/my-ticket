package db_test

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"my-ticket/server/internal/auth"
	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

// Upgrading a 0.2.0 database fills issues.run_by with the owner of the bot
// each live issue is assigned to (SPEC §6.4 0.3.0 step 3): every write
// before was the owner's own, so a queued run and a todo issue waiting on a
// blocker still start after the upgrade.
func TestRunByUpgrade(t *testing.T) {
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "my-ticket.db")+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.MigrateTo(t.Context(), conn, 24); err != nil {
		t.Fatal(err)
	}
	const (
		bot        = "01938240-6c00-7000-8000-000000000002"
		invited    = "01a00000-0000-7000-8000-0000000000b1"
		invitedBot = "01a00000-0000-7000-8000-0000000000b2"
		project    = "01a00000-0000-7000-8000-000000000101"
		theirs     = "01a00000-0000-7000-8000-000000000102"
		blocker    = "01a00000-0000-7000-8000-000000000201"
		waiting    = "01a00000-0000-7000-8000-000000000202"
		rework     = "01a00000-0000-7000-8000-000000000203"
		shelved    = "01a00000-0000-7000-8000-000000000204"
		person     = "01a00000-0000-7000-8000-000000000205"
		gone       = "01a00000-0000-7000-8000-000000000206"
		their      = "01a00000-0000-7000-8000-000000000207"
		queued     = "01a00000-0000-7000-8000-000000000301"
	)
	issue := func(id, p string, number int, status, assignee, deleted string) string {
		return `INSERT INTO issues (id, project_id, number, title, status, assignee_id, reviewer_id, created_by, deleted_at)
			VALUES ('` + id + `', '` + p + `', ` + string(rune('0'+number)) + `, '일', '` + status + `', ` + assignee + `, '` + firstAccount + `', '` + firstAccount + `', ` + deleted + `)`
	}
	exec(t, conn,
		`INSERT INTO actors (id, kind, name, login) VALUES ('`+invited+`', 'human', '민지', 'minji')`,
		`INSERT INTO accounts (actor_id) VALUES ('`+invited+`')`,
		`INSERT INTO actors (id, kind, name, owner_id) VALUES ('`+invitedBot+`', 'bot', 'claude-opus', '`+invited+`')`,
		`INSERT INTO bots (actor_id, ade, model, role, scope, instructions) VALUES ('`+invitedBot+`', 'claude', 'opus', 'worker', 'commit', '')`,
		`INSERT INTO projects (id, name, key, color, owner_id) VALUES ('`+project+`', 'Web', 'WEB', 'blue', '`+firstAccount+`')`,
		`INSERT INTO projects (id, name, key, color, owner_id) VALUES ('`+theirs+`', 'Theirs', 'THR', 'red', '`+invited+`')`,
		`INSERT INTO project_members (id, project_id, actor_id, role) VALUES ('01a00000-0000-7000-8000-000000000601', '`+project+`', '`+firstAccount+`', 'owner')`,
		`INSERT INTO project_members (id, project_id, actor_id, role) VALUES ('01a00000-0000-7000-8000-000000000602', '`+theirs+`', '`+invited+`', 'owner')`,
		issue(blocker, project, 1, "todo", "NULL", "NULL"),
		issue(waiting, project, 2, "todo", "'"+bot+"'", "NULL"),
		issue(rework, project, 3, "in_progress", "'"+bot+"'", "NULL"),
		issue(shelved, project, 4, "backlog", "'"+bot+"'", "NULL"),
		issue(person, project, 5, "todo", "'"+firstAccount+"'", "NULL"),
		issue(gone, project, 6, "todo", "'"+bot+"'", "'2026-01-01T00:00:00.000Z'"),
		issue(their, theirs, 1, "in_review", "'"+invitedBot+"'", "NULL"),
		`INSERT INTO relations (id, issue_id, other_id, type) VALUES ('01a00000-0000-7000-8000-000000000401', '`+blocker+`', '`+waiting+`', 'blocks')`,
		// A rework that waits for a free slot while its issue is in progress.
		`INSERT INTO runs (id, issue_id, bot_id, attempt, state, ade, feedback) VALUES ('`+queued+`', '`+rework+`', '`+bot+`', 2, 'queued', 'claude', '다시')`,
	)
	var seq int64
	if err := conn.QueryRowContext(t.Context(), `SELECT COALESCE(max(seq), 0) FROM changes`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateTo(t.Context(), conn, 25); err != nil {
		t.Fatal(err)
	}

	got := column(t, conn, `SELECT id || ' ' || COALESCE(run_by, '-') FROM issues ORDER BY id`)
	want := []string{
		blocker + " -", waiting + " " + firstAccount, rework + " " + firstAccount, shelved + " " + firstAccount,
		person + " -", gone + " -", their + " " + invited,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("run_by:\n%v\nwant:\n%v", got, want)
	}

	// Devices that synced before learn the column from the change log, in the issue's project.
	logged := column(t, conn, `SELECT entity_id || ' ' || op || ' ' || COALESCE(project_id, '-') || ' ' || COALESCE(account_id, '-')
		FROM changes WHERE seq > ? ORDER BY seq`, seq)
	wantLogged := []string{
		waiting + " put " + project + " -", rework + " put " + project + " -", shelved + " put " + project + " -", their + " put " + theirs + " -",
	}
	if !slices.Equal(logged, wantLogged) {
		t.Fatalf("change log:\n%v\nwant:\n%v", logged, wantLogged)
	}
	var text string
	if err := conn.QueryRowContext(t.Context(), `SELECT row FROM changes WHERE entity = 'issues' AND entity_id = ? AND seq > ?`, rework, seq).Scan(&text); err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(text), &row); err != nil {
		t.Fatal(err)
	}
	read, err := mtsync.New(conn).IssueByID(t.Context(), firstAccount, rework)
	if err != nil {
		t.Fatal(err)
	}
	delete(read, "key")
	for column, value := range read {
		if logged, ok := row[column]; !ok || jsonText(t, logged) != jsonText(t, value) {
			t.Errorf("logged issue row %s = %v, the table has %v", column, logged, value)
		}
	}

	// The queued rework still starts, and so does the todo issue once its blocker is done.
	service := mutate.New(mtsync.New(conn))
	if err := service.ResumeQueue(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithIdentity(t.Context(), firstAccount, firstAccount)
	args, _ := json.Marshal(map[string]any{"id": blocker, "patch": map[string]any{"status": "done"}})
	result, err := service.Apply(ctx, mutate.Request{ID: "01a00000-0000-7000-8000-000000000501", Name: "issue.update", Args: args})
	if err != nil || !result.OK {
		t.Fatalf("finishing the blocker: %+v %v", result, err)
	}
	if got := column(t, conn, `SELECT i.id || ' ' || r.state FROM runs r JOIN issues i ON i.id = r.issue_id ORDER BY i.id`); !slices.Equal(got, []string{
		waiting + " starting", rework + " starting",
	}) {
		t.Fatalf("runs after the upgrade: %v", got)
	}
}

func jsonText(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
