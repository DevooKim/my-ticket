package sync_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"my-ticket/server/internal/db"
	"my-ticket/server/internal/mutate"
	mtsync "my-ticket/server/internal/sync"
)

// perfAccount is the second account of the size test.
const perfAccount = "01938240-6c00-7000-8000-0000000000b0"

// fillForSize gives the first account and a second one a project each, with
// 2,000 issues and 10,000 comments in the first (SPEC §7.5).
func fillForSize(t *testing.T, conn *sql.DB) {
	t.Helper()
	ctx := t.Context()
	for _, q := range []string{
		`INSERT INTO actors (id, kind, name, login) VALUES ('` + perfAccount + `', 'human', '민지', 'minji')`,
		`INSERT INTO accounts (actor_id) VALUES ('` + perfAccount + `')`,
		`INSERT INTO projects (id, name, key, color, owner_id) VALUES ('01938240-6c00-7000-8000-0000000000a1', 'A', 'AAA', 'blue', '` + mutate.SeedActorID + `'),
			('01938240-6c00-7000-8000-0000000000b1', 'B', 'BBB', 'blue', '` + perfAccount + `')`,
		`INSERT INTO project_members (id, project_id, actor_id, role) SELECT id, id, owner_id, 'owner' FROM projects`,
		// The first account has 2,000 issues and 10,000 comments; the second 20 and 100.
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2020)
			INSERT INTO issues (id, project_id, number, title, description, reviewer_id, created_by)
			SELECT printf('01938240-6c00-7000-8000-%012x', 4096 + i), p.id, i, '이슈 ' || i, printf('%.*c', 400, 'x'), p.owner_id, p.owner_id
			FROM n JOIN projects p ON p.key = CASE WHEN i <= 2000 THEN 'AAA' ELSE 'BBB' END`,
		`WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i < 10099)
			INSERT INTO comments (id, issue_id, author_id, body)
			SELECT printf('01938240-6c00-7000-8000-%012x', 65536 + n.i), i.id, i.reviewer_id, printf('%.*c', 200, 'y')
			FROM n JOIN issues i ON i.id = printf('01938240-6c00-7000-8000-%012x', 4096 + 1 + CASE WHEN n.i < 10000 THEN n.i % 2000 ELSE 2000 + n.i % 20 END)`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// TestBootstrapSize times a bootstrap at the SPEC §7.5 size. It is slow, so
// it runs only with MT_SIZE_TEST=1.
func TestBootstrapSize(t *testing.T) {
	if os.Getenv("MT_SIZE_TEST") == "" {
		t.Skip("set MT_SIZE_TEST=1 to time a bootstrap")
	}
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fillForSize(t, conn)
	store := mtsync.New(conn)
	for _, account := range []string{mutate.SeedActorID, perfAccount} {
		var took []time.Duration
		var rows int
		for range 7 {
			start := time.Now()
			snapshot, err := bootstrapFor(t.Context(), store, account)
			if err != nil {
				t.Fatal(err)
			}
			took = append(took, time.Since(start))
			rows = len(snapshot.Rows["issues"]) + len(snapshot.Rows["comments"])
		}
		slices.Sort(took)
		t.Logf("bootstrap for %s: median %v, fastest %v, %d issues and comments", account, took[len(took)/2], took[0], rows)
	}
}

func bootstrapFor(ctx context.Context, store *mtsync.Store, account string) (mtsync.Snapshot, error) {
	return store.Bootstrap(ctx, account)
}

// TestChangesSize times reading the change log page by page for each
// account when the first account wrote nearly all of it. It runs only with
// MT_SIZE_TEST=1.
func TestChangesSize(t *testing.T) {
	if os.Getenv("MT_SIZE_TEST") == "" {
		t.Skip("set MT_SIZE_TEST=1 to time reading changes")
	}
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fillForSize(t, conn)
	// 100,000 changes: one in a hundred is the second account's.
	if _, err := conn.ExecContext(t.Context(), `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 100000)
		INSERT INTO changes (entity, entity_id, op, row, project_id)
		SELECT 'issues', printf('01938240-6c00-7000-8000-%012x', 4096 + 1 + i % 2000), 'put', '{}',
			CASE i % 100 WHEN 0 THEN '01938240-6c00-7000-8000-0000000000b1' ELSE '01938240-6c00-7000-8000-0000000000a1' END FROM n`); err != nil {
		t.Fatal(err)
	}
	store := mtsync.New(conn)
	for _, account := range []string{mutate.SeedActorID, perfAccount} {
		start := time.Now()
		first, err := store.Changes(t.Context(), account, 0, mtsync.PageSize)
		if err != nil {
			t.Fatal(err)
		}
		one := time.Since(start)
		start = time.Now()
		pages, seen := 0, 0
		for since := int64(0); ; pages++ {
			page, err := store.Changes(t.Context(), account, since, mtsync.PageSize)
			if err != nil {
				t.Fatal(err)
			}
			seen += len(page.Changes)
			if page.Seq == since {
				break
			}
			since = page.Seq
		}
		t.Logf("changes for %s: first page %v (%d), all %d pages %v (%d changes)", account, one, len(first.Changes), pages, time.Since(start), seen)
	}
}
