//! The device store the screen reads (SPEC §7.4): server rows, `last_seq` and
//! the outbox in memory, mirrored to SQLite before anything is shown.

use std::collections::HashMap;
use std::path::Path;
use std::sync::{Arc, Mutex, MutexGuard};

use serde_json::Value;

use crate::model::{apply_changes, replay, settle, uuid7, Change, MutationResult, Pending, Rows};
use crate::store::Store;
use crate::{time, Error, Result};

pub struct Engine {
    store: Store,
    base: Rows,
    last_seq: Option<i64>,
    outbox: Vec<Pending>,
    accepted: HashMap<String, i64>,
    view: Arc<Rows>,
}

/// The engine shared by the sync thread and the UI.
#[derive(Clone)]
pub struct Shared(Arc<Mutex<Engine>>);

impl Shared {
    pub fn new(engine: Engine) -> Self {
        Shared(Arc::new(Mutex::new(engine)))
    }

    pub fn lock(&self) -> MutexGuard<'_, Engine> {
        // A panic while holding the lock leaves plain data behind; keep going.
        self.0.lock().unwrap_or_else(|e| e.into_inner())
    }
}

impl Engine {
    pub fn open(path: &Path) -> Result<Self> {
        let store = Store::open(path)?;
        let loaded = store.load()?;
        let base = Rows::from_snapshot(&loaded.rows);
        let view = Arc::new(replay(&base, &loaded.outbox));
        Ok(Self {
            store,
            base,
            last_seq: loaded.last_seq,
            outbox: loaded.outbox,
            accepted: HashMap::new(),
            view,
        })
    }

    /// Rows as the screen shows them: server rows with the outbox replayed.
    pub fn view(&self) -> Arc<Rows> {
        self.view.clone()
    }

    /// The device has a copy to show (a bootstrap has been stored).
    pub fn ready(&self) -> bool {
        self.last_seq.is_some()
    }

    pub fn last_seq(&self) -> Option<i64> {
        self.last_seq
    }

    pub fn pending(&self) -> usize {
        self.outbox.len()
    }

    pub fn meta(&self, key: &str) -> Result<Option<String>> {
        self.store.meta(key)
    }

    pub fn set_meta(&self, key: &str, value: &str) -> Result<()> {
        self.store.set_meta(key, value)
    }

    fn refresh(&mut self) {
        self.view = Arc::new(replay(&self.base, &self.outbox));
    }

    /// Takes a bootstrap: its rows replace every row held, so what the
    /// account no longer sees is gone. Requests the server applied by its seq
    /// leave the outbox, since their own change may never arrive.
    pub fn bootstrap(&mut self, seq: i64, rows: &Value) -> Result<()> {
        self.store.save_bootstrap(seq, rows)?;
        let settled: Vec<String> = self
            .accepted
            .iter()
            .filter(|(_, through)| **through <= seq)
            .map(|(id, _)| id.clone())
            .collect();
        self.store.remove_outbox(&settled)?;
        self.base = Rows::from_snapshot(rows);
        self.last_seq = Some(seq);
        settle(&mut self.outbox, &mut self.accepted, seq, None);
        self.refresh();
        Ok(())
    }

    /// The account's view changed (SPEC §7.7): drop the rows and `last_seq`
    /// and keep the outbox; the next connection starts with a bootstrap. The
    /// screen keeps the old rows until then.
    pub fn resync(&mut self) -> Result<()> {
        self.store.drop_rows()?;
        self.last_seq = None;
        Ok(())
    }

    /// Applies changes newer than `last_seq`. Returns whether anything changed.
    pub fn receive(&mut self, changes: &[Change]) -> Result<bool> {
        let current = self.last_seq.unwrap_or(-1);
        let fresh: Vec<Change> = changes
            .iter()
            .filter(|c| c.seq > current)
            .cloned()
            .collect();
        let Some(last) = fresh.last().map(|c| c.seq) else {
            return Ok(false);
        };
        let settled: Vec<String> = self
            .accepted
            .iter()
            .filter(|(_, seq)| **seq <= last)
            .map(|(id, _)| id.clone())
            .collect();
        self.store.save_changes(&fresh, last, &settled)?;
        self.last_seq = Some(last);
        self.base = apply_changes(&self.base, &fresh);
        settle(&mut self.outbox, &mut self.accepted, last, None);
        self.refresh();
        Ok(true)
    }

    /// Moves `last_seq` to a ping's cursor, past changes the account does not
    /// see (SPEC §7.2). Returns whether a waiting request settled.
    pub fn advance(&mut self, seq: i64) -> Result<bool> {
        if self.last_seq.is_none_or(|last| seq <= last) {
            return Ok(false);
        }
        let settled: Vec<String> = self
            .accepted
            .iter()
            .filter(|(_, through)| **through <= seq)
            .map(|(id, _)| id.clone())
            .collect();
        self.store.save_changes(&[], seq, &settled)?;
        self.last_seq = Some(seq);
        settle(&mut self.outbox, &mut self.accepted, seq, None);
        if settled.is_empty() {
            return Ok(false);
        }
        self.refresh();
        Ok(true)
    }

    /// Queues a named request (SPEC §7.3) and shows its effect at once.
    /// Fails without a stored copy, as the web does, so nothing is typed into a void.
    pub fn request(&mut self, name: &str, args: Value) -> Result<String> {
        if !self.ready() {
            return Err(Error::Other("store is not ready".into()));
        }
        let pending = Pending {
            id: uuid7(),
            name: name.into(),
            args,
            at: time::now_iso(),
        };
        self.store.enqueue(&pending)?;
        let id = pending.id.clone();
        self.outbox.push(pending);
        self.refresh();
        Ok(id)
    }

    /// Requests the server has not accepted yet, oldest first.
    pub fn unsent(&self, limit: usize) -> Vec<Pending> {
        self.outbox
            .iter()
            .filter(|p| !self.accepted.contains_key(&p.id))
            .take(limit)
            .cloned()
            .collect()
    }

    /// Takes the server's answers. Returns the reasons of refused requests.
    pub fn results(&mut self, results: &[MutationResult]) -> Result<Vec<String>> {
        let seq = self.last_seq.unwrap_or(0);
        let done: Vec<String> = results
            .iter()
            .filter(|r| match r {
                MutationResult::Rejected { .. } => true,
                MutationResult::Ok { seq: s, .. } => s.unwrap_or(0) <= seq,
            })
            .map(|r| r.id().to_string())
            .collect();
        self.store.remove_outbox(&done)?;
        let reasons = results
            .iter()
            .filter_map(|r| settle(&mut self.outbox, &mut self.accepted, seq, Some(r)))
            .collect();
        self.refresh();
        Ok(reasons)
    }

    /// Forgets the synced copy and the outbox (server address or token changed).
    pub fn reset(&mut self) -> Result<()> {
        self.store.reset()?;
        self.base = Rows::default();
        self.last_seq = None;
        self.outbox.clear();
        self.accepted.clear();
        self.refresh();
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::Op;
    use crate::store::tests::temp_path;
    use serde_json::json;

    #[test]
    fn requests_show_at_once_and_survive_a_restart() {
        let path = temp_path("engine");
        let mut engine = Engine::open(&path).unwrap();
        assert!(
            engine.request("issue.update", json!({})).is_err(),
            "not ready before bootstrap"
        );
        engine
            .bootstrap(
                3,
                &json!({"issues": [{"id": "i1", "title": "a", "status": "todo"}]}),
            )
            .unwrap();
        let id = engine
            .request(
                "issue.update",
                json!({"id": "i1", "patch": {"status": "done"}}),
            )
            .unwrap();
        assert_eq!(engine.view().get("issues", "i1").unwrap()["status"], "done");
        drop(engine);

        // Offline restart: the outbox is still there and still applied.
        let mut engine = Engine::open(&path).unwrap();
        assert_eq!(engine.pending(), 1);
        assert_eq!(engine.view().get("issues", "i1").unwrap()["status"], "done");
        assert_eq!(engine.unsent(10)[0].id, id);

        // The server accepts as seq 4; the request stays until change 4 arrives.
        let reasons = engine
            .results(&[MutationResult::Ok {
                id: id.clone(),
                seq: Some(4),
            }])
            .unwrap();
        assert!(reasons.is_empty());
        assert_eq!(engine.pending(), 1);
        assert!(
            engine.unsent(10).is_empty(),
            "accepted requests are not sent again"
        );
        engine
            .receive(&[Change {
                seq: 4,
                entity: "issues",
                id: "i1".into(),
                op: Op::Put,
                row: json!({"id": "i1", "title": "a", "status": "done"}),
            }])
            .unwrap();
        assert_eq!(engine.pending(), 0);
        assert_eq!(engine.view().get("issues", "i1").unwrap()["status"], "done");
        drop(engine);
        assert_eq!(Engine::open(&path).unwrap().pending(), 0);
        let _ = std::fs::remove_file(path);
    }

    #[test]
    fn a_refused_request_rolls_back_and_says_why() {
        let path = temp_path("engine-reject");
        let mut engine = Engine::open(&path).unwrap();
        engine
            .bootstrap(1, &json!({"notices": [{"id": "n1", "type": "review", "issue_id": "i1", "resolved_at": null}]}))
            .unwrap();
        let id = engine
            .request("issue.approve", json!({"id": "i1"}))
            .unwrap();
        assert!(!engine.view().get("notices", "n1").unwrap()["resolved_at"].is_null());
        let reasons = engine
            .results(&[MutationResult::Rejected {
                id,
                error: "issue is not waiting for review".into(),
            }])
            .unwrap();
        assert_eq!(reasons, ["issue is not waiting for review"]);
        assert!(engine.view().get("notices", "n1").unwrap()["resolved_at"].is_null());
        assert_eq!(engine.pending(), 0);
        drop(engine);
        assert_eq!(Engine::open(&path).unwrap().pending(), 0);
        let _ = std::fs::remove_file(path);
    }

    #[test]
    fn a_resync_drops_rows_out_of_view_and_keeps_the_outbox() {
        let path = temp_path("engine-resync");
        let mut engine = Engine::open(&path).unwrap();
        engine
            .bootstrap(
                5,
                &json!({
                    "projects": [{"id": "p1"}, {"id": "p2"}],
                    "issues": [{"id": "i1", "project_id": "p1", "title": "a"}, {"id": "i2", "project_id": "p2", "title": "b"}],
                }),
            )
            .unwrap();
        let deleted = engine
            .request("project.delete", json!({"id": "p2"}))
            .unwrap();
        let edit = engine
            .request(
                "issue.update",
                json!({"id": "i1", "patch": {"title": "보낼 것"}}),
            )
            .unwrap();
        // The delete is accepted, but its change is out of view and never arrives.
        engine
            .results(&[MutationResult::Ok {
                id: deleted,
                seq: Some(6),
            }])
            .unwrap();
        engine.resync().unwrap();
        assert!(!engine.ready());
        assert_eq!(engine.pending(), 2);
        drop(engine);

        // Even after a restart, the next connection bootstraps.
        let mut engine = Engine::open(&path).unwrap();
        assert!(!engine.ready());
        engine
            .bootstrap(
                7,
                &json!({"projects": [{"id": "p1"}], "issues": [{"id": "i1", "project_id": "p1", "title": "a"}]}),
            )
            .unwrap();
        let view = engine.view();
        assert!(view.get("projects", "p2").is_none());
        assert!(view.get("issues", "i2").is_none());
        assert_eq!(view.get("issues", "i1").unwrap()["title"], "보낼 것");
        // What the server accepted is kept in memory only, so after a restart the
        // delete goes again; the server answers it from its stored result.
        assert!(engine.unsent(10).iter().any(|p| p.id == edit));
        let _ = std::fs::remove_file(path);
    }

    #[test]
    fn a_bootstrap_settles_accepted_requests() {
        let path = temp_path("engine-settle");
        let mut engine = Engine::open(&path).unwrap();
        engine
            .bootstrap(1, &json!({"projects": [{"id": "p1"}]}))
            .unwrap();
        let id = engine
            .request("project.delete", json!({"id": "p1"}))
            .unwrap();
        engine
            .results(&[MutationResult::Ok { id, seq: Some(2) }])
            .unwrap();
        engine.resync().unwrap();
        engine.bootstrap(3, &json!({})).unwrap();
        assert_eq!(engine.pending(), 0);
        drop(engine);
        assert_eq!(Engine::open(&path).unwrap().pending(), 0);
        let _ = std::fs::remove_file(path);
    }

    #[test]
    fn a_ping_moves_the_cursor_forward_only() {
        let path = temp_path("engine-cursor");
        let mut engine = Engine::open(&path).unwrap();
        assert!(!engine.advance(5).unwrap(), "no cursor before a bootstrap");
        assert_eq!(engine.last_seq(), None);
        engine.bootstrap(3, &json!({})).unwrap();
        engine.advance(9).unwrap();
        assert_eq!(engine.last_seq(), Some(9));
        engine.advance(4).unwrap();
        assert_eq!(engine.last_seq(), Some(9));
        drop(engine);
        assert_eq!(Engine::open(&path).unwrap().last_seq(), Some(9));
        let _ = std::fs::remove_file(path);
    }

    #[test]
    fn old_changes_are_ignored() {
        let path = temp_path("engine-old");
        let mut engine = Engine::open(&path).unwrap();
        engine.bootstrap(9, &json!({})).unwrap();
        let change = Change {
            seq: 9,
            entity: "issues",
            id: "x".into(),
            op: Op::Put,
            row: json!({"id": "x"}),
        };
        assert!(!engine.receive(&[change]).unwrap());
        assert!(engine.view().get("issues", "x").is_none());
        let _ = std::fs::remove_file(path);
    }
}
