package db

import (
	"database/sql"
	"encoding/json"
	"io/fs"
	"net/url"
	"path/filepath"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
)

// A database as the release before bots had runners left it: migrated up to
// 00016, with the runners given here.
func oldDatabase(t *testing.T, runners [][3]string) *sql.DB {
	t.Helper()
	uri := url.URL{Scheme: "file", Path: filepath.Join(t.TempDir(), "old.db")}
	uri.RawQuery = url.Values{"_pragma": {"busy_timeout(5000)", "foreign_keys(ON)"}}.Encode()
	conn, err := sql.Open("sqlite", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 16); err != nil {
		t.Fatal(err)
	}
	for _, r := range runners {
		var deleted any
		if r[2] != "" {
			deleted = r[2]
		}
		if _, err := conn.ExecContext(t.Context(), `INSERT INTO runners (id, name, tool, ades, version, deleted_at) VALUES (?, ?, 'herdr', '["claude"]', '', ?)`,
			r[0], r[1], deleted); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

func TestOldBotsMoveToTheFirstRunner(t *testing.T) {
	const (
		gone  = "0193a000-0000-7000-8000-000000000001"
		first = "0193a000-0000-7000-8000-000000000002"
		later = "0193a000-0000-7000-8000-000000000003"
	)
	for _, tc := range []struct {
		name    string
		runners [][3]string
		want    string
	}{
		// Registered first, though its name sorts last; the deleted one before it does not count.
		{"two runners", [][3]string{{gone, "old", "2026-11-01T00:00:00.000Z"}, {first, "zeta", ""}, {later, "alpha", ""}}, first},
		{"no runner", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := oldDatabase(t, tc.runners)
			var before int64
			if err := conn.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM changes`).Scan(&before); err != nil {
				t.Fatal(err)
			}
			if err := migrate(t.Context(), conn); err != nil {
				t.Fatal(err)
			}
			rows, err := conn.Query(`SELECT a.name, COALESCE(b.runner_id, '') FROM bots b JOIN actors a ON a.id = b.actor_id ORDER BY a.name`)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var bots []string
			for rows.Next() {
				var name, runner string
				if err := rows.Scan(&name, &runner); err != nil {
					t.Fatal(err)
				}
				if runner != tc.want {
					t.Fatalf("%s runs on %q, want %q", name, runner, tc.want)
				}
				bots = append(bots, name)
			}
			if !slices.Equal(bots, []string{"claude-opus", "orchestrator"}) {
				t.Fatalf("bots %v", bots)
			}

			// Devices that synced before hear of it; the row has every column, as sync writes it.
			logged, err := conn.Query(`SELECT row FROM changes WHERE seq > ? AND entity = 'bots' ORDER BY seq`, before)
			if err != nil {
				t.Fatal(err)
			}
			defer logged.Close()
			var n int
			for logged.Next() {
				var text string
				if err := logged.Scan(&text); err != nil {
					t.Fatal(err)
				}
				var row map[string]any
				if err := json.Unmarshal([]byte(text), &row); err != nil {
					t.Fatal(err)
				}
				var keys []string
				for key := range row {
					keys = append(keys, key)
				}
				slices.Sort(keys)
				want := []string{"actor_id", "ade", "deleted_at", "effort", "enabled", "instructions", "model", "role", "runner_id", "scope"}
				if !slices.Equal(keys, want) || row["runner_id"] != tc.want || row["enabled"] != true {
					t.Fatalf("logged row %s", text)
				}
				n++
			}
			if wantLogged := map[bool]int{true: 2, false: 0}[tc.want != ""]; n != wantLogged {
				t.Fatalf("%d bot rows logged, want %d", n, wantLogged)
			}
		})
	}
}
