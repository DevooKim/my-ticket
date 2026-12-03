//! Device-local SQLite (SPEC §7.4, §12): synced rows as the server's JSON,
//! `last_seq`, the outbox, and a few app settings. The token is not here; it
//! lives in the Keychain.

use std::path::Path;

use rusqlite::{params, Connection, OptionalExtension};
use serde_json::Value;

use crate::model::{change_row, row_id, Change, Pending, TABLES};
use crate::Result;

pub struct Store {
    conn: Connection,
}

pub struct Loaded {
    /// None until the first bootstrap has been stored.
    pub last_seq: Option<i64>,
    pub rows: Value,
    pub outbox: Vec<Pending>,
}

impl Store {
    pub fn open(path: &Path) -> Result<Self> {
        let conn = Connection::open(path)?;
        // WAL keeps a reader from waiting on the sync thread's writes.
        conn.pragma_update(None, "journal_mode", "WAL")?;
        conn.busy_timeout(std::time::Duration::from_secs(5))?;
        conn.execute_batch(
            "CREATE TABLE IF NOT EXISTS rows(
                 entity TEXT NOT NULL, id TEXT NOT NULL, row TEXT NOT NULL,
                 PRIMARY KEY(entity, id));
             CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
             CREATE TABLE IF NOT EXISTS outbox(
                 n INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE,
                 name TEXT NOT NULL, args TEXT NOT NULL, at TEXT NOT NULL);",
        )?;
        Ok(Self { conn })
    }

    pub fn meta(&self, key: &str) -> Result<Option<String>> {
        Ok(self
            .conn
            .query_row("SELECT value FROM meta WHERE key=?", [key], |r| r.get(0))
            .optional()?)
    }

    pub fn set_meta(&self, key: &str, value: &str) -> Result<()> {
        self.conn.execute(
            "INSERT INTO meta(key, value) VALUES(?1, ?2)
             ON CONFLICT(key) DO UPDATE SET value=excluded.value",
            params![key, value],
        )?;
        Ok(())
    }

    pub fn load(&self) -> Result<Loaded> {
        let last_seq = self.meta("last_seq")?.and_then(|v| v.parse().ok());
        let mut rows = serde_json::Map::new();
        for table in TABLES {
            rows.insert(table.into(), Value::Array(Vec::new()));
        }
        let mut stmt = self.conn.prepare("SELECT entity, row FROM rows")?;
        let mut cursor = stmt.query([])?;
        while let Some(r) = cursor.next()? {
            let entity: String = r.get(0)?;
            let text: String = r.get(1)?;
            if let (Some(Value::Array(list)), Ok(row)) =
                (rows.get_mut(&entity), serde_json::from_str::<Value>(&text))
            {
                list.push(row);
            }
        }
        Ok(Loaded {
            last_seq,
            rows: Value::Object(rows),
            outbox: self.outbox()?,
        })
    }

    pub fn outbox(&self) -> Result<Vec<Pending>> {
        let mut stmt = self
            .conn
            .prepare("SELECT id, name, args, at FROM outbox ORDER BY n")?;
        let list = stmt
            .query_map([], |r| {
                let args: String = r.get(2)?;
                Ok(Pending {
                    id: r.get(0)?,
                    name: r.get(1)?,
                    args: serde_json::from_str(&args).unwrap_or(Value::Null),
                    at: r.get(3)?,
                })
            })?
            .collect::<rusqlite::Result<Vec<_>>>()?;
        Ok(list)
    }

    /// Replaces every table with a bootstrap snapshot in one transaction.
    pub fn save_bootstrap(&mut self, seq: i64, rows: &Value) -> Result<()> {
        let tx = self.conn.transaction()?;
        tx.execute("DELETE FROM rows", [])?;
        {
            let mut insert =
                tx.prepare("INSERT OR REPLACE INTO rows(entity, id, row) VALUES(?1, ?2, ?3)")?;
            for table in TABLES {
                for row in rows
                    .get(table)
                    .and_then(Value::as_array)
                    .into_iter()
                    .flatten()
                {
                    if let Some(id) = row_id(table, row) {
                        insert.execute(params![table, id, row.to_string()])?;
                    }
                }
            }
        }
        set_seq(&tx, seq)?;
        tx.commit()?;
        Ok(())
    }

    /// Stores changes, advances `last_seq` and drops the requests they settled, atomically.
    pub fn save_changes(&mut self, changes: &[Change], seq: i64, settled: &[String]) -> Result<()> {
        let tx = self.conn.transaction()?;
        {
            let mut insert =
                tx.prepare("INSERT OR REPLACE INTO rows(entity, id, row) VALUES(?1, ?2, ?3)")?;
            for change in changes {
                insert.execute(params![
                    change.entity,
                    change.id,
                    change_row(change).to_string()
                ])?;
            }
            let mut remove = tx.prepare("DELETE FROM outbox WHERE id=?")?;
            for id in settled {
                remove.execute([id])?;
            }
        }
        set_seq(&tx, seq)?;
        tx.commit()?;
        Ok(())
    }

    pub fn enqueue(&self, pending: &Pending) -> Result<()> {
        self.conn.execute(
            "INSERT INTO outbox(id, name, args, at) VALUES(?1, ?2, ?3, ?4)",
            params![
                pending.id,
                pending.name,
                pending.args.to_string(),
                pending.at
            ],
        )?;
        Ok(())
    }

    pub fn remove_outbox(&self, ids: &[String]) -> Result<()> {
        for id in ids {
            self.conn.execute("DELETE FROM outbox WHERE id=?", [id])?;
        }
        Ok(())
    }

    /// Drops the rows and `last_seq` for a resync (SPEC §7.7). The outbox stays.
    pub fn drop_rows(&mut self) -> Result<()> {
        let tx = self.conn.transaction()?;
        tx.execute("DELETE FROM rows", [])?;
        tx.execute("DELETE FROM meta WHERE key='last_seq'", [])?;
        tx.commit()?;
        Ok(())
    }

    /// Forgets the synced copy (another server, or the token was replaced).
    /// The outbox goes too: its requests were meant for the old server.
    pub fn reset(&mut self) -> Result<()> {
        let tx = self.conn.transaction()?;
        tx.execute("DELETE FROM rows", [])?;
        tx.execute("DELETE FROM outbox", [])?;
        tx.execute("DELETE FROM meta WHERE key='last_seq'", [])?;
        tx.commit()?;
        Ok(())
    }
}

fn set_seq(tx: &rusqlite::Transaction<'_>, seq: i64) -> rusqlite::Result<()> {
    tx.execute(
        "INSERT INTO meta(key, value) VALUES('last_seq', ?1)
         ON CONFLICT(key) DO UPDATE SET value=excluded.value",
        [seq.to_string()],
    )?;
    Ok(())
}

#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    use crate::model::Op;
    use serde_json::json;

    pub fn temp_path(name: &str) -> std::path::PathBuf {
        let path = std::env::temp_dir().join(format!(
            "mt-mac-{name}-{}-{}.db",
            std::process::id(),
            crate::model::uuid7()
        ));
        let _ = std::fs::remove_file(&path);
        path
    }

    #[test]
    fn bootstrap_changes_and_outbox_survive_reopen() {
        let path = temp_path("store");
        {
            let mut store = Store::open(&path).unwrap();
            assert_eq!(store.load().unwrap().last_seq, None);
            store
                .save_bootstrap(
                    10,
                    &json!({"issues": [{"id": "i1", "title": "a"}], "bots": [{"actor_id": "b1"}]}),
                )
                .unwrap();
            let p = Pending {
                id: "m1".into(),
                name: "issue.update".into(),
                args: json!({"id": "i1"}),
                at: "t".into(),
            };
            let q = Pending {
                id: "m2".into(),
                ..p.clone()
            };
            store.enqueue(&p).unwrap();
            store.enqueue(&q).unwrap();
            let change = Change {
                seq: 11,
                entity: "issues",
                id: "i1".into(),
                op: Op::Delete,
                row: json!({"id": "i1", "title": "a"}),
            };
            store.save_changes(&[change], 11, &["m1".into()]).unwrap();
        }
        let store = Store::open(&path).unwrap();
        let loaded = store.load().unwrap();
        assert_eq!(loaded.last_seq, Some(11));
        assert_eq!(loaded.rows["issues"][0]["deleted_at"], true);
        assert_eq!(loaded.rows["bots"][0]["actor_id"], "b1");
        assert_eq!(
            loaded
                .outbox
                .iter()
                .map(|p| p.id.as_str())
                .collect::<Vec<_>>(),
            ["m2"]
        );
        let _ = std::fs::remove_file(path);
    }
}
