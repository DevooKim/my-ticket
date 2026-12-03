package db_test

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"

	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
)

// Upgrading a 0.3.0 database turns each finish mode into finish steps that do
// the same: review waits for approval, merge and deploy go on without it, and
// a command the mode never ran is dropped (SPEC §6.4 0.4.0 step 1). The deploy
// command stays where a scope `deploy` bot deployed it after the approval.
func TestFinishStepsUpgrade(t *testing.T) {
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "my-ticket.db")+"?_pragma=foreign_keys(ON)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.MigrateTo(t.Context(), conn, 25); err != nil {
		t.Fatal(err)
	}
	const (
		bot      = "01938240-6c00-7000-8000-000000000002"
		minji    = "01a00000-0000-7000-8000-0000000000b1"
		junho    = "01a00000-0000-7000-8000-0000000000b2"
		minjiBot = "01a00000-0000-7000-8000-0000000000c1"
		junhoBot = "01a00000-0000-7000-8000-0000000000c2"
		review   = "01a00000-0000-7000-8000-000000000101"
		merge    = "01a00000-0000-7000-8000-000000000102"
		deploy   = "01a00000-0000-7000-8000-000000000103"
		pr       = "01a00000-0000-7000-8000-000000000104"
		theirs   = "01a00000-0000-7000-8000-000000000105"
		theirPR  = "01a00000-0000-7000-8000-000000000106"
		junhos   = "01a00000-0000-7000-8000-000000000107"
	)
	exec(t, conn,
		`INSERT INTO actors (id, kind, name, login) VALUES ('`+minji+`', 'human', '민지', 'minji'), ('`+junho+`', 'human', '준호', 'junho')`,
		`INSERT INTO accounts (actor_id) VALUES ('`+minji+`'), ('`+junho+`')`,
		// 민지 has a scope deploy bot that is on; 준호's is off.
		`INSERT INTO actors (id, kind, name, owner_id) VALUES ('`+minjiBot+`', 'bot', 'ship', '`+minji+`'), ('`+junhoBot+`', 'bot', 'ship', '`+junho+`')`,
		`INSERT INTO bots (actor_id, ade, role, scope, enabled) VALUES ('`+minjiBot+`', 'claude', 'worker', 'deploy', 1), ('`+junhoBot+`', 'claude', 'worker', 'deploy', 0)`,
		`INSERT INTO projects (id, name, key, color, owner_id) VALUES ('`+review+`', 'Review', 'REV', 'blue', '`+firstAccount+`'),
			('`+merge+`', 'Merge', 'MRG', 'red', '`+firstAccount+`'), ('`+deploy+`', 'Deploy', 'DEP', 'green', '`+firstAccount+`'),
			('`+theirs+`', 'Theirs', 'THR', 'blue', '`+minji+`'), ('`+junhos+`', 'Junho', 'JUN', 'blue', '`+junho+`')`,
		`INSERT INTO projects (id, name, key, color, owner_id, merge_via, github_repo) VALUES ('`+pr+`', 'PR', 'PRS', 'gray', '`+firstAccount+`', 'github', 'acme/web'),
			('`+theirPR+`', 'Their PR', 'TPR', 'gray', '`+minji+`', 'github', 'acme/ship')`,
		`INSERT INTO run_settings (id, project_id, account_id, finish, test_cmd, deploy_cmd, push_after_merge, deleted_at) VALUES
			('01a00000-0000-7000-8000-000000000201', '`+review+`', '`+firstAccount+`', 'review', 'make test', 'make deploy', 1, NULL),
			('01a00000-0000-7000-8000-000000000202', '`+merge+`', '`+firstAccount+`', 'merge', 'make test', 'make deploy', 0, NULL),
			('01a00000-0000-7000-8000-000000000203', '`+deploy+`', '`+firstAccount+`', 'deploy', 'make test', 'make deploy', 1, NULL),
			('01a00000-0000-7000-8000-000000000204', '`+pr+`', '`+firstAccount+`', 'review', NULL, 'make deploy', 0, NULL),
			('01a00000-0000-7000-8000-000000000205', '`+theirs+`', '`+minji+`', 'review', NULL, 'make ship', 0, NULL),
			('01a00000-0000-7000-8000-000000000206', '`+theirPR+`', '`+minji+`', 'review', NULL, 'make ship', 0, NULL),
			('01a00000-0000-7000-8000-000000000207', '`+junhos+`', '`+junho+`', 'review', NULL, 'make ship', 0, NULL),
			('01a00000-0000-7000-8000-000000000208', '`+review+`', '`+junho+`', 'review', NULL, NULL, 0, '2026-01-01T00:00:00.000Z')`,
	)
	issue, run := "01a00000-0000-7000-8000-000000000501", "01a00000-0000-7000-8000-000000000601"
	exec(t, conn,
		`INSERT INTO issues (id, project_id, number, title, status, assignee_id, reviewer_id, created_by)
			VALUES ('`+issue+`', '`+deploy+`', 1, '일', 'in_progress', '`+bot+`', '`+firstAccount+`', '`+firstAccount+`')`,
		`INSERT INTO runs (id, issue_id, bot_id, state, ade) VALUES ('`+run+`', '`+issue+`', '`+bot+`', 'running', 'claude')`,
	)
	// What an operator lists before the upgrade: the deploy commands it drops.
	dropped := column(t, conn, `SELECT p.key || ' ' || rs.deploy_cmd FROM run_settings rs JOIN projects p ON p.id = rs.project_id
		WHERE rs.deleted_at IS NULL AND rs.deploy_cmd IS NOT NULL AND (rs.finish = 'merge' OR (rs.finish = 'review' AND NOT (p.merge_via = 'local'
			AND EXISTS (SELECT 1 FROM bots b JOIN actors a ON a.id = b.actor_id WHERE a.owner_id = rs.account_id AND b.scope = 'deploy'
				AND b.enabled AND b.deleted_at IS NULL AND a.deleted_at IS NULL)))) ORDER BY p.key`)
	var seq int64
	if err := conn.QueryRowContext(t.Context(), `SELECT COALESCE(max(seq), 0) FROM changes`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	if err := db.MigrateTo(t.Context(), conn, 26); err != nil {
		t.Fatal(err)
	}

	got := column(t, conn, `SELECT p.key || ' ' || rs.approve || ' ' || COALESCE(rs.test_cmd, '-') || ' ' || COALESCE(rs.deploy_cmd, '-') || ' ' ||
		rs.push_after_merge || ' ' || (rs.deleted_at IS NULL) FROM run_settings rs JOIN projects p ON p.id = rs.project_id ORDER BY rs.id`)
	want := []string{
		"REV 1 make test - 1 1",
		"MRG 0 make test - 0 1",
		"DEP 0 make test make deploy 1 1",
		"PRS 1 - - 0 1",
		"THR 1 - make ship 0 1",
		"TPR 1 - - 0 1",
		"JUN 1 - - 0 1",
		"REV 1 - - 0 0",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("run settings:\n%v\nwant:\n%v", got, want)
	}
	if !slices.Equal(dropped, []string{"JUN make ship", "MRG make deploy", "PRS make deploy", "REV make deploy", "TPR make ship"}) {
		t.Fatalf("listed as dropped: %v", dropped)
	}
	if got := column(t, conn, `SELECT name FROM pragma_table_info('run_settings') WHERE name IN ('finish', 'approve')`); !slices.Equal(got, []string{"approve"}) {
		t.Fatalf("run_settings columns %v", got)
	}
	if got := column(t, conn, `SELECT name FROM pragma_table_info('project_repos') WHERE name LIKE 'branch_%' ORDER BY name`); !slices.Equal(got, []string{"branch_checked", "branch_found"}) {
		t.Fatalf("project_repos columns %v", got)
	}

	// Each device replaces its rows: approve as a JSON boolean, no finish, the
	// account's scope, and a left member's row stays deleted.
	logged := column(t, conn, `SELECT op || ' ' || account_id || ' ' || json_type(row, '$.approve') || ' ' || (json_type(row, '$.finish') IS NULL) || ' ' ||
		COALESCE(json_extract(row, '$.deploy_cmd'), '-') FROM changes WHERE seq > ? AND entity = 'run_settings' ORDER BY entity_id`, seq)
	wantLogged := []string{
		"put " + firstAccount + " true 1 -",
		"put " + firstAccount + " false 1 -",
		"put " + firstAccount + " false 1 make deploy",
		"put " + firstAccount + " true 1 -",
		"put " + minji + " true 1 make ship",
		"put " + minji + " true 1 -",
		"put " + junho + " true 1 -",
		"delete " + junho + " true 1 -",
	}
	if !slices.Equal(logged, wantLogged) {
		t.Fatalf("change log:\n%v\nwant:\n%v", logged, wantLogged)
	}

	// The owner's bot is told the same steps, and a runner before 0.4.0 reads the same mode.
	b, err := mutate.LoadBrief(t.Context(), conn, run)
	if err != nil {
		t.Fatal(err)
	}
	if !b.SkipApproval || b.Finish != "deploy" || b.TestCmd != "make test" || b.DeployCmd != "make deploy" || !b.Push {
		t.Fatalf("brief %+v", b)
	}
}
