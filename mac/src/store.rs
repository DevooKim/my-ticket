//! Device-local SQLite copy of the synced tables (SPEC §7, §12).
//! Rows are kept as the server's JSON so the schema never drifts from the API.

use std::path::Path;

use rusqlite::{params, Connection, OptionalExtension};
use serde_json::Value;

pub struct Store {
    conn: Connection,
}

#[derive(Clone, Debug, Default)]
pub struct IssueRow {
    pub key: String,
    pub title: String,
    pub status: String,
    pub priority: i64,
}

impl Store {
    pub fn open(path: &Path) -> rusqlite::Result<Self> {
        let conn = Connection::open(path)?;
        // WAL lets the UI thread read while the sync thread writes.
        conn.pragma_update(None, "journal_mode", "WAL")?;
        conn.execute_batch(
            "CREATE TABLE IF NOT EXISTS rows(
                 entity TEXT NOT NULL, id TEXT NOT NULL, row TEXT NOT NULL,
                 PRIMARY KEY(entity, id));
             CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);",
        )?;
        Ok(Self { conn })
    }

    pub fn meta(&self, key: &str) -> rusqlite::Result<Option<String>> {
        self.conn
            .query_row("SELECT value FROM meta WHERE key=?", [key], |r| r.get(0))
            .optional()
    }

    pub fn set_meta(&self, key: &str, value: &str) -> rusqlite::Result<()> {
        self.conn.execute(
            "INSERT INTO meta(key, value) VALUES(?1, ?2)
             ON CONFLICT(key) DO UPDATE SET value=excluded.value",
            params![key, value],
        )?;
        Ok(())
    }

    pub fn last_seq(&self) -> rusqlite::Result<i64> {
        Ok(self
            .meta("last_seq")?
            .and_then(|v| v.parse().ok())
            .unwrap_or(0))
    }

    /// Replaces every table with a bootstrap snapshot in one transaction.
    pub fn replace_all(&mut self, seq: i64, rows: &Value) -> rusqlite::Result<()> {
        let tx = self.conn.transaction()?;
        tx.execute("DELETE FROM rows", [])?;
        if let Some(tables) = rows.as_object() {
            for (entity, list) in tables {
                for row in list.as_array().into_iter().flatten() {
                    tx.execute(
                        "INSERT OR REPLACE INTO rows(entity, id, row) VALUES(?1, ?2, ?3)",
                        params![entity, row_id(entity, row), row.to_string()],
                    )?;
                }
            }
        }
        tx.execute(
            "INSERT INTO meta(key, value) VALUES('last_seq', ?1)
             ON CONFLICT(key) DO UPDATE SET value=excluded.value",
            [seq.to_string()],
        )?;
        tx.commit()
    }

    /// Applies one change and advances `last_seq` atomically.
    pub fn apply_change(
        &mut self,
        seq: i64,
        entity: &str,
        id: &str,
        op: &str,
        row: &Value,
    ) -> rusqlite::Result<()> {
        let tx = self.conn.transaction()?;
        if op == "delete" {
            tx.execute(
                "DELETE FROM rows WHERE entity=?1 AND id=?2",
                params![entity, id],
            )?;
        } else {
            tx.execute(
                "INSERT OR REPLACE INTO rows(entity, id, row) VALUES(?1, ?2, ?3)",
                params![entity, id, row.to_string()],
            )?;
        }
        tx.execute(
            "INSERT INTO meta(key, value) VALUES('last_seq', ?1)
             ON CONFLICT(key) DO UPDATE SET value=excluded.value",
            [seq.to_string()],
        )?;
        tx.commit()
    }

    /// Notices that still need me: unread and unresolved (SPEC §12 menu bar count).
    pub fn pending_notices(&self) -> rusqlite::Result<i64> {
        self.conn.query_row(
            "SELECT count(*) FROM rows WHERE entity='notices'
             AND json_extract(row,'$.deleted_at') IS NULL
             AND json_extract(row,'$.resolved_at') IS NULL
             AND json_extract(row,'$.read_at') IS NULL",
            [],
            |r| r.get(0),
        )
    }

    pub fn issues(&self) -> rusqlite::Result<Vec<IssueRow>> {
        let mut stmt = self.conn.prepare(
            "SELECT p.row IS NULL, json_extract(p.row,'$.key'),
                    json_extract(i.row,'$.number'),
                    json_extract(i.row,'$.title'),
                    json_extract(i.row,'$.status'),
                    json_extract(i.row,'$.priority')
             FROM rows i
             LEFT JOIN rows p ON p.entity='projects'
                 AND p.id=json_extract(i.row,'$.project_id')
             WHERE i.entity='issues' AND json_extract(i.row,'$.deleted_at') IS NULL
             ORDER BY json_extract(i.row,'$.created_at') DESC,
                      json_extract(i.row,'$.number') DESC",
        )?;
        let rows = stmt.query_map([], |r| {
            let key: Option<String> = r.get(1)?;
            let number: Option<i64> = r.get(2)?;
            Ok(IssueRow {
                // Unnumbered (offline-created) issues show as KEY-… (SPEC §6.2).
                key: format!(
                    "{}-{}",
                    key.unwrap_or_else(|| "?".into()),
                    number.map_or("…".to_string(), |n| n.to_string())
                ),
                title: r.get::<_, Option<String>>(3)?.unwrap_or_default(),
                status: r.get::<_, Option<String>>(4)?.unwrap_or_default(),
                priority: r.get::<_, Option<i64>>(5)?.unwrap_or(0),
            })
        })?;
        rows.collect()
    }
}

/// Bootstrap rows are keyed by `id`, except tables keyed by another column.
fn row_id(entity: &str, row: &Value) -> String {
    let field = match entity {
        "bots" => "actor_id",
        "settings" => "key",
        _ => "id",
    };
    row.get(field)
        .and_then(Value::as_str)
        .unwrap_or_default()
        .to_string()
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn temp_store(name: &str) -> (Store, std::path::PathBuf) {
        let path = std::env::temp_dir().join(format!("mt-mac-{name}-{}.db", std::process::id()));
        let _ = std::fs::remove_file(&path);
        (Store::open(&path).expect("open"), path)
    }

    fn snapshot() -> Value {
        json!({
            "projects": [{"id": "p1", "key": "SPK", "deleted_at": null}],
            "issues": [
                {"id": "i1", "project_id": "p1", "number": 1, "title": "first",
                 "status": "todo", "priority": 2, "created_at": "2026-01-01T00:00:00Z", "deleted_at": null},
                {"id": "i2", "project_id": "p1", "number": null, "title": "offline",
                 "status": "backlog", "priority": 0, "created_at": "2026-01-02T00:00:00Z", "deleted_at": null}
            ],
            "notices": [
                {"id": "n1", "read_at": null, "resolved_at": null, "deleted_at": null},
                {"id": "n2", "read_at": "2026-01-01T00:00:00Z", "resolved_at": null, "deleted_at": null}
            ],
            "settings": [{"key": "max_running", "value": 2, "deleted_at": null}]
        })
    }

    #[test]
    fn bootstrap_then_changes_update_the_list() {
        let (mut store, path) = temp_store("sync");
        store.replace_all(10, &snapshot()).expect("bootstrap");
        assert_eq!(store.last_seq().expect("seq"), 10);

        let issues = store.issues().expect("issues");
        let titles: Vec<_> = issues
            .iter()
            .map(|i| (i.key.as_str(), i.title.as_str()))
            .collect();
        // Newest first; an issue without a number shows as KEY-… until the server numbers it.
        assert_eq!(titles, [("SPK-…", "offline"), ("SPK-1", "first")]);
        assert_eq!(store.pending_notices().expect("notices"), 1);

        let renamed = json!({"id": "i1", "project_id": "p1", "number": 1, "title": "renamed",
            "status": "done", "priority": 2, "created_at": "2026-01-01T00:00:00Z", "deleted_at": null});
        store
            .apply_change(11, "issues", "i1", "put", &renamed)
            .expect("put");
        store
            .apply_change(12, "issues", "i2", "delete", &Value::Null)
            .expect("delete");
        assert_eq!(store.last_seq().expect("seq"), 12);
        let issues = store.issues().expect("issues");
        assert_eq!(issues.len(), 1);
        assert_eq!(
            (issues[0].title.as_str(), issues[0].status.as_str()),
            ("renamed", "done")
        );
        let _ = std::fs::remove_file(path);
    }

    #[test]
    fn keyed_tables_and_meta_round_trip() {
        let (mut store, path) = temp_store("meta");
        store.replace_all(1, &snapshot()).expect("bootstrap");
        // settings rows are keyed by `key`, not `id`.
        store
            .apply_change(
                2,
                "settings",
                "max_running",
                "put",
                &json!({"key": "max_running", "value": 3}),
            )
            .expect("setting");
        store.set_meta("token", "t").expect("meta");
        assert_eq!(store.meta("token").expect("meta").as_deref(), Some("t"));
        assert_eq!(store.meta("missing").expect("meta"), None);
        let _ = std::fs::remove_file(path);
    }
}
