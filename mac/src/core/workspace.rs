//! Workspaces on this Mac (SPEC §12): a server address and an account, named
//! and colored here. The server does not know about them. Each has its own
//! synced copy, `last_seq` and outbox (its own SQLite file) and its own
//! Keychain item, and syncs on its own connection, so one that is refused or
//! offline leaves the others alone.

use std::path::{Path, PathBuf};
use std::sync::Arc;

use rusqlite::{params, Connection};

use crate::api::{Client, Me};
use crate::engine::{Engine, Shared};
use crate::notify::{Note, Notifier};
use crate::secrets::Secrets;
use crate::store;
use crate::sync::{self, SyncEvent};
use crate::view::{inbox_items, InboxItem};
use crate::{model, time, Error, Result};

/// The colors in the web's order (`--profile-*` in web/src/app.css).
pub const COLORS: [&str; 6] = ["mint", "blue", "amber", "violet", "rose", "teal"];

/// The single-workspace store before workspaces (0.4.0 and earlier).
pub const LEGACY_DB: &str = "my-ticket.db";

#[derive(Clone, Debug, PartialEq)]
pub struct Workspace {
    /// Made on this Mac; the server never sees it.
    pub id: String,
    pub server: String,
    /// Empty until `GET /api/me` answered (a sign-in carried over offline).
    pub account_id: String,
    pub login: Option<String>,
    /// The account's display name.
    pub name: String,
    /// The name given on this Mac; the display name when unset.
    pub label: Option<String>,
    pub color: String,
    pub last_used_at: i64,
    /// The SQLite file in the app folder.
    pub db: String,
    /// The Keychain account the token is kept under.
    pub secret: String,
}

impl Workspace {
    pub fn title(&self) -> String {
        [
            self.label.as_deref(),
            Some(self.name.as_str()),
            self.login.as_deref(),
        ]
        .into_iter()
        .flatten()
        .find(|s| !s.trim().is_empty())
        .map(str::to_string)
        .unwrap_or_else(|| self.host().to_string())
    }

    pub fn host(&self) -> &str {
        let rest = self
            .server
            .split_once("://")
            .map_or(self.server.as_str(), |(_, r)| r);
        rest.split('/').next().unwrap_or(rest)
    }
}

/// The Keychain account for a sign-in: the server and the account, so two
/// accounts on one server never overwrite each other.
pub fn secret_key(server: &str, account_id: &str) -> String {
    format!("{server}#{account_id}")
}

/// The first color no workspace uses, else the next in turn (as the web).
pub fn next_color(list: &[Workspace]) -> String {
    COLORS
        .iter()
        .find(|c| !list.iter().any(|w| w.color == **c))
        .unwrap_or(&COLORS[list.len() % COLORS.len()])
        .to_string()
}

/// The list of workspaces, in its own SQLite file next to theirs.
pub struct List {
    conn: Connection,
}

impl List {
    pub fn open(path: &Path) -> Result<Self> {
        let conn = Connection::open(path)?;
        conn.busy_timeout(std::time::Duration::from_secs(5))?;
        conn.execute_batch(
            "CREATE TABLE IF NOT EXISTS workspaces(
                 id TEXT PRIMARY KEY, server TEXT NOT NULL, account_id TEXT NOT NULL,
                 login TEXT, name TEXT NOT NULL, label TEXT, color TEXT NOT NULL,
                 last_used_at INTEGER NOT NULL, db TEXT NOT NULL, secret TEXT NOT NULL);",
        )?;
        Ok(Self { conn })
    }

    /// Most recently used first.
    pub fn all(&self) -> Result<Vec<Workspace>> {
        let mut stmt = self.conn.prepare(
            "SELECT id, server, account_id, login, name, label, color, last_used_at, db, secret
             FROM workspaces ORDER BY last_used_at DESC, id",
        )?;
        let list = stmt
            .query_map([], |r| {
                Ok(Workspace {
                    id: r.get(0)?,
                    server: r.get(1)?,
                    account_id: r.get(2)?,
                    login: r.get(3)?,
                    name: r.get(4)?,
                    label: r.get(5)?,
                    color: r.get(6)?,
                    last_used_at: r.get(7)?,
                    db: r.get(8)?,
                    secret: r.get(9)?,
                })
            })?
            .collect::<rusqlite::Result<Vec<_>>>()?;
        Ok(list)
    }

    pub fn save(&self, w: &Workspace) -> Result<()> {
        self.conn.execute(
            "INSERT INTO workspaces(id, server, account_id, login, name, label, color, last_used_at, db, secret)
             VALUES(?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)
             ON CONFLICT(id) DO UPDATE SET server=excluded.server, account_id=excluded.account_id,
               login=excluded.login, name=excluded.name, label=excluded.label, color=excluded.color,
               last_used_at=excluded.last_used_at, db=excluded.db, secret=excluded.secret",
            params![
                w.id,
                w.server,
                w.account_id,
                w.login,
                w.name,
                w.label,
                w.color,
                w.last_used_at,
                w.db,
                w.secret
            ],
        )?;
        Ok(())
    }

    pub fn remove(&self, id: &str) -> Result<()> {
        self.conn
            .execute("DELETE FROM workspaces WHERE id=?", [id])?;
        Ok(())
    }
}

/// The sign-in from before workspaces becomes the first workspace, as it is:
/// the same SQLite file (rows, `last_seq`, outbox) and the same Keychain item
/// (keyed by the server alone). Nothing is renamed and the network is not
/// needed; the account is filled in by the next `GET /api/me`.
pub fn carry_over(dir: &Path, list: &List) -> Result<Option<Workspace>> {
    let legacy = dir.join(LEGACY_DB);
    if !list.all()?.is_empty() || !legacy.is_file() {
        return Ok(None);
    }
    let Some(server) = store::Store::open(&legacy)?.meta("server")? else {
        return Ok(None);
    };
    let workspace = Workspace {
        id: model::uuid7(),
        secret: server.clone(),
        server,
        account_id: String::new(),
        login: None,
        name: String::new(),
        label: None,
        color: COLORS[0].into(),
        last_used_at: time::now_ms(),
        db: LEGACY_DB.into(),
    };
    list.save(&workspace)?;
    Ok(Some(workspace))
}

pub type Events = Arc<dyn Fn(&str, SyncEvent) + Send + Sync>;

/// One workspace at run time.
pub struct Session {
    pub workspace: Workspace,
    pub engine: Shared,
    /// The server refused the token, or there is none: "로그인 필요".
    pub expired: bool,
    pub online: bool,
    pub notifier: Notifier,
    sync: Option<sync::Sync>,
}

impl Session {
    pub fn inbox(&self) -> Vec<InboxItem> {
        inbox_items(&self.engine.lock().view())
    }

    pub fn syncing(&self) -> bool {
        self.sync.is_some()
    }

    pub fn flush(&self) {
        if let Some(sync) = &self.sync {
            sync.flush();
        }
    }
}

/// An inbox item with the workspace it came from, for the menu bar.
#[derive(Clone)]
pub struct TrayItem {
    pub workspace: String,
    pub title: String,
    pub color: String,
    pub item: InboxItem,
}

/// What signing in did.
#[derive(Debug, PartialEq)]
pub enum SignedIn {
    Added(String),
    /// The account already had a workspace here: only its token changed.
    Renewed(String),
}

/// Every workspace on this Mac and its sync.
pub struct Hub {
    dir: PathBuf,
    list: List,
    secrets: Arc<dyn Secrets>,
    events: Events,
    sessions: Vec<Session>,
}

impl Hub {
    /// Opens the list (carrying an older sign-in over) and every workspace's store.
    pub fn open(dir: &Path, secrets: Arc<dyn Secrets>, events: Events) -> Result<Self> {
        let list = List::open(&dir.join("workspaces.db"))?;
        if let Some(w) = carry_over(dir, &list)? {
            eprintln!("[mt] carried the sign-in over as workspace {}", w.id);
        }
        let mut hub = Hub {
            dir: dir.to_path_buf(),
            list,
            secrets,
            events,
            sessions: Vec::new(),
        };
        for workspace in hub.list.all()? {
            match Engine::open(&hub.dir.join(&workspace.db)) {
                Ok(engine) => hub.sessions.push(Session {
                    workspace,
                    engine: Shared::new(engine),
                    expired: true,
                    online: false,
                    notifier: Notifier::default(),
                    sync: None,
                }),
                Err(err) => eprintln!("[mt] open workspace {}: {err}", workspace.id),
            }
        }
        Ok(hub)
    }

    /// `MT_SERVER`/`MT_TOKEN` (tests, development): one workspace for that
    /// server, the token as given, and no other workspace.
    pub fn only(&mut self, server: &str, token: &str) -> Result<String> {
        self.sessions.retain(|s| s.workspace.server == server);
        self.sessions.truncate(1);
        let id = match self.sessions.first() {
            Some(s) => s.workspace.id.clone(),
            None => {
                let mut w = self.blank(server);
                w.secret = server.into();
                self.add_session(w)?
            }
        };
        let secret = self.workspace(&id).map(|w| w.secret.clone());
        if let Some(secret) = secret {
            self.secrets.set(&secret, token)?;
        }
        Ok(id)
    }

    fn blank(&self, server: &str) -> Workspace {
        let id = model::uuid7();
        Workspace {
            db: format!("workspace-{id}.db"),
            secret: String::new(),
            id,
            server: server.into(),
            account_id: String::new(),
            login: None,
            name: String::new(),
            label: None,
            color: next_color(&self.workspaces()),
            last_used_at: time::now_ms(),
        }
    }

    fn add_session(&mut self, workspace: Workspace) -> Result<String> {
        let engine = Engine::open(&self.dir.join(&workspace.db))?;
        self.list.save(&workspace)?;
        let id = workspace.id.clone();
        self.sessions.push(Session {
            workspace,
            engine: Shared::new(engine),
            expired: true,
            online: false,
            notifier: Notifier::default(),
            sync: None,
        });
        Ok(id)
    }

    /// Starts every workspace that has a token; the rest need a sign-in.
    pub fn start_all(&mut self) {
        let ids: Vec<String> = self
            .sessions
            .iter()
            .map(|s| s.workspace.id.clone())
            .collect();
        for id in ids {
            self.start(&id);
        }
    }

    /// The token for a workspace, if one is kept.
    pub fn client(&self, id: &str) -> Option<Client> {
        let w = self.workspace(id)?;
        let token = self
            .secrets
            .get(&w.secret)
            .map_err(|err| eprintln!("[mt] {err}"))
            .ok()
            .flatten()?;
        Some(Client::new(&w.server, &token))
    }

    fn start(&mut self, id: &str) {
        let client = self.client(id);
        let events = self.events.clone();
        let Some(session) = self.session_mut(id) else {
            return;
        };
        session.online = false;
        match client {
            Some(client) => {
                let tag = id.to_string();
                session.sync = Some(sync::start(client, session.engine.clone(), move |e| {
                    events(&tag, e)
                }));
                session.expired = false;
            }
            None => {
                session.sync = None;
                session.expired = true;
            }
        }
    }

    pub fn sessions(&self) -> &[Session] {
        &self.sessions
    }

    pub fn workspaces(&self) -> Vec<Workspace> {
        self.sessions.iter().map(|s| s.workspace.clone()).collect()
    }

    /// Most recently used first, as the switcher lists them.
    pub fn workspaces_by_use(&self) -> Vec<Workspace> {
        let mut list = self.workspaces();
        list.sort_by(|a, b| b.last_used_at.cmp(&a.last_used_at).then(a.id.cmp(&b.id)));
        list
    }

    pub fn session(&self, id: &str) -> Option<&Session> {
        self.sessions.iter().find(|s| s.workspace.id == id)
    }

    pub fn session_mut(&mut self, id: &str) -> Option<&mut Session> {
        self.sessions.iter_mut().find(|s| s.workspace.id == id)
    }

    pub fn workspace(&self, id: &str) -> Option<&Workspace> {
        self.session(id).map(|s| &s.workspace)
    }

    /// The workspace the window shows: the one used last.
    pub fn current(&self) -> Option<&Session> {
        self.sessions
            .iter()
            .max_by_key(|s| s.workspace.last_used_at)
    }

    /// Makes a workspace the current one.
    pub fn select(&mut self, id: &str) -> Result<()> {
        let now = time::now_ms();
        let last = self
            .sessions
            .iter()
            .map(|s| s.workspace.last_used_at)
            .max()
            .unwrap_or(0);
        let Some(session) = self.session_mut(id) else {
            return Err(Error::Other("no such workspace".into()));
        };
        // Strictly after every other, even within one millisecond.
        session.workspace.last_used_at = now.max(last + 1);
        let saved = session.workspace.clone();
        self.list.save(&saved)
    }

    /// A sync event of one workspace. False when the workspace is gone (a
    /// late event after a sign-out).
    pub fn on_event(&mut self, id: &str, event: &SyncEvent) -> bool {
        let Some(session) = self.session_mut(id) else {
            return false;
        };
        match event {
            SyncEvent::Online(online) => session.online = *online,
            SyncEvent::Unauthorized => {
                // The rows stay; only this workspace stops.
                session.sync = None;
                session.online = false;
                session.expired = true;
            }
            SyncEvent::Changed | SyncEvent::Rejected(_) => {}
        }
        true
    }

    /// New notifications of one workspace, its name in front when there is
    /// more than one workspace (as the web push, SPEC §11).
    pub fn notes(&mut self, id: &str) -> Vec<Note> {
        let several = self.sessions.len() > 1;
        let Some(session) = self.session_mut(id) else {
            return Vec::new();
        };
        let engine = session.engine.lock();
        let (rows, ready) = (engine.view(), engine.ready());
        drop(engine);
        let title = session.workspace.title();
        session
            .notifier
            .update(&rows, ready)
            .into_iter()
            .map(|mut note| {
                if several {
                    note.title = format!("{title} · {}", note.title);
                }
                note
            })
            .collect()
    }

    /// The menu bar: open items of every signed-in workspace, newest first.
    pub fn tray(&self) -> Vec<TrayItem> {
        let mut items: Vec<TrayItem> = self
            .sessions
            .iter()
            .filter(|s| !s.expired)
            .flat_map(|s| {
                let title = s.workspace.title();
                s.inbox().into_iter().map(move |item| TrayItem {
                    workspace: s.workspace.id.clone(),
                    title: title.clone(),
                    color: s.workspace.color.clone(),
                    item,
                })
            })
            .collect();
        let at = |t: &TrayItem| time::parse(model::text(&t.item.notice, "created_at")).unwrap_or(0);
        items.sort_by_key(|t| std::cmp::Reverse(at(t)));
        items
    }

    /// The account behind a token, from `GET /api/me` (name, login, and the id
    /// of a workspace carried over without one).
    pub fn update_me(&mut self, id: &str, me: &Me) -> Result<()> {
        let Some(session) = self.session_mut(id) else {
            return Ok(());
        };
        let w = &mut session.workspace;
        if !w.account_id.is_empty() && w.account_id != me.id {
            return Ok(());
        }
        w.account_id = me.id.clone();
        w.login = me.login.clone();
        w.name = me.name.clone();
        let saved = w.clone();
        self.list.save(&saved)
    }

    /// Keeps a sign-in checked with `GET /api/me`. An account that already has
    /// a workspace here keeps it and its data and only gets the new token; a
    /// workspace carried over without an account takes the account if it is
    /// waiting for a sign-in to that server. Anything else is a new workspace.
    pub fn sign_in(&mut self, server: &str, token: &str, me: &Me) -> Result<SignedIn> {
        let existing = self
            .sessions
            .iter()
            .find(|s| s.workspace.server == server && s.workspace.account_id == me.id)
            .or_else(|| {
                self.sessions.iter().find(|s| {
                    s.workspace.server == server && s.workspace.account_id.is_empty() && s.expired
                })
            })
            .map(|s| s.workspace.id.clone());
        let (id, outcome) = match existing {
            Some(id) => {
                let secret = self
                    .workspace(&id)
                    .map(|w| w.secret.clone())
                    .unwrap_or_default();
                self.secrets.set(&secret, token.trim())?;
                (id.clone(), SignedIn::Renewed(id))
            }
            None => {
                let mut w = self.blank(server);
                w.secret = secret_key(server, &me.id);
                self.secrets.set(&w.secret, token.trim())?;
                let id = self.add_session(w)?;
                (id.clone(), SignedIn::Added(id))
            }
        };
        self.update_me(&id, me)?;
        self.select(&id)?;
        if let Some(session) = self.session_mut(&id) {
            session.sync = None;
        }
        self.start(&id);
        Ok(outcome)
    }

    /// Renames and recolors a workspace on this Mac. An empty name goes back
    /// to the account's display name.
    pub fn rename(&mut self, id: &str, label: &str, color: &str) -> Result<()> {
        let Some(session) = self.session_mut(id) else {
            return Ok(());
        };
        let label = label.trim();
        let w = &mut session.workspace;
        w.label = (!label.is_empty() && label != w.name).then(|| label.to_string());
        if COLORS.contains(&color) {
            w.color = color.into();
        }
        let saved = w.clone();
        self.list.save(&saved)
    }

    /// Signs one workspace out: its sync stops, its Keychain item, store and
    /// list entry go. Refused while requests wait to be sent (the web's rule,
    /// SPEC §7.4): `Err(n)` with their number.
    pub fn sign_out(&mut self, id: &str) -> std::result::Result<(), SignOut> {
        let Some(at) = self.sessions.iter().position(|s| s.workspace.id == id) else {
            return Ok(());
        };
        let pending = self.sessions[at].engine.lock().pending();
        if pending > 0 {
            return Err(SignOut::Pending(pending));
        }
        let session = self.sessions.remove(at);
        let Session {
            workspace,
            sync,
            engine,
            ..
        } = session;
        drop(sync);
        drop(engine);
        let remove = || -> Result<()> {
            self.secrets.delete(&workspace.secret)?;
            for suffix in ["", "-wal", "-shm"] {
                let path = self.dir.join(format!("{}{suffix}", workspace.db));
                match std::fs::remove_file(&path) {
                    Err(err) if err.kind() != std::io::ErrorKind::NotFound => {
                        return Err(err.into())
                    }
                    _ => {}
                }
            }
            self.list.remove(&workspace.id)
        };
        remove().map_err(SignOut::Failed)
    }

    pub fn stop_all(&mut self) {
        for session in &mut self.sessions {
            session.sync = None;
        }
    }
}

#[derive(Debug)]
pub enum SignOut {
    Pending(usize),
    Failed(Error),
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::secrets::Memory;
    use serde_json::json;
    use std::sync::Mutex;

    fn temp_dir(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!("mt-ws-{name}-{}", model::uuid7()));
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn me(id: &str, name: &str) -> Me {
        Me {
            id: id.into(),
            login: Some(format!("{id}-login")),
            name: name.into(),
        }
    }

    /// No server: every sync fails to connect and keeps retrying, which is
    /// what the tests want (nothing but the local stores is touched).
    const NOWHERE: &str = "http://127.0.0.1:9";

    type Seen = Arc<Mutex<Vec<(String, SyncEvent)>>>;

    fn open_hub(dir: &Path, secrets: Arc<dyn Secrets>) -> (Hub, Seen) {
        let seen = Arc::new(Mutex::new(Vec::new()));
        let log = seen.clone();
        let events: Events = Arc::new(move |id: &str, e| log.lock().unwrap().push((id.into(), e)));
        (Hub::open(dir, secrets, events).unwrap(), seen)
    }

    fn snapshot(title: &str) -> serde_json::Value {
        json!({
            "projects": [{"id": "p", "key": "WEB"}],
            "issues": [{"id": "i", "project_id": "p", "number": 3, "title": title}],
            "notices": [{"id": "n1", "type": "review", "issue_id": "i", "created_at": "2026-12-04T00:00:00Z"}],
        })
    }

    #[test]
    fn the_older_sign_in_becomes_the_first_workspace() {
        let dir = temp_dir("carry");
        let secrets: Arc<dyn Secrets> = Arc::new(Memory::default());
        // As 0.4.0 left it: the server in the store's meta, the token under the server.
        {
            let mut engine = Engine::open(&dir.join(LEGACY_DB)).unwrap();
            engine.set_meta("server", NOWHERE).unwrap();
            engine.bootstrap(7, &snapshot("알림 시간 설정")).unwrap();
            engine
                .request(
                    "issue.update",
                    json!({"id": "i", "patch": {"status": "done"}}),
                )
                .unwrap();
        }
        secrets.set(NOWHERE, "t-old").unwrap();

        let (mut hub, _) = open_hub(&dir, secrets.clone());
        assert_eq!(hub.sessions().len(), 1);
        let first = hub.current().unwrap();
        let id = first.workspace.id.clone();
        assert_eq!(first.workspace.db, LEGACY_DB);
        assert_eq!(
            first.workspace.secret, NOWHERE,
            "the Keychain item is not moved"
        );
        assert_eq!(
            first.workspace.title(),
            "127.0.0.1:9",
            "the host until /api/me answers"
        );
        {
            let engine = first.engine.lock();
            assert_eq!(engine.last_seq(), Some(7), "no first download again");
            assert_eq!(engine.pending(), 1, "the outbox stays");
        }
        hub.start_all();
        assert!(!hub.session(&id).unwrap().expired, "no sign-in again");
        assert_eq!(hub.client(&id).unwrap().bearer(), "Bearer t-old");
        hub.update_me(&id, &me("acc-1", "민지")).unwrap();
        hub.stop_all();
        drop(hub);

        // Started again: carried over once, the account remembered.
        let (hub, _) = open_hub(&dir, secrets);
        assert_eq!(hub.sessions().len(), 1);
        let w = &hub.current().unwrap().workspace;
        assert_eq!(
            (w.id.as_str(), w.account_id.as_str(), w.title()),
            (id.as_str(), "acc-1", "민지".into())
        );
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn a_fresh_install_has_no_workspace() {
        let dir = temp_dir("fresh");
        let (hub, _) = open_hub(&dir, Arc::new(Memory::default()));
        assert!(hub.current().is_none());
        assert!(!dir.join(LEGACY_DB).exists());
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn two_accounts_keep_their_own_data_and_keychain_items() {
        let dir = temp_dir("two");
        let secrets: Arc<dyn Secrets> = Arc::new(Memory::default());
        let (mut hub, _) = open_hub(&dir, secrets.clone());
        let SignedIn::Added(work) = hub
            .sign_in(NOWHERE, "t-work", &me("acc-w", "업무"))
            .unwrap()
        else {
            panic!()
        };
        let SignedIn::Added(home) = hub
            .sign_in(NOWHERE, "t-home ", &me("acc-h", "개인"))
            .unwrap()
        else {
            panic!()
        };
        assert_ne!(work, home);
        assert_eq!(
            hub.current().unwrap().workspace.id,
            home,
            "the new one is current"
        );
        // Same server, two Keychain items.
        let (w, h) = (
            hub.workspace(&work).unwrap().clone(),
            hub.workspace(&home).unwrap().clone(),
        );
        assert_ne!(w.secret, h.secret);
        assert_eq!(secrets.get(&w.secret).unwrap().as_deref(), Some("t-work"));
        assert_eq!(secrets.get(&h.secret).unwrap().as_deref(), Some("t-home"));
        assert_ne!(
            (w.color.as_str(), w.db.as_str()),
            (h.color.as_str(), h.db.as_str())
        );

        // Rows and outbox of one never show in the other.
        hub.session(&work)
            .unwrap()
            .engine
            .lock()
            .bootstrap(1, &snapshot("업무 이슈"))
            .unwrap();
        hub.session(&home)
            .unwrap()
            .engine
            .lock()
            .bootstrap(1, &json!({}))
            .unwrap();
        hub.session(&work)
            .unwrap()
            .engine
            .lock()
            .request(
                "comment.create",
                json!({"id": "c1", "issue_id": "i", "body": "x"}),
            )
            .unwrap();
        let rows = |id: &str| hub.session(id).unwrap().engine.lock().view();
        assert!(rows(&home).get("issues", "i").is_none());
        assert_eq!(hub.session(&home).unwrap().engine.lock().pending(), 0);
        assert_eq!(hub.session(&work).unwrap().engine.lock().pending(), 1);

        // The same account again: no new workspace, only the token changes.
        assert_eq!(
            hub.sign_in(NOWHERE, "t-work-2", &me("acc-w", "업무"))
                .unwrap(),
            SignedIn::Renewed(work.clone())
        );
        assert_eq!(hub.sessions().len(), 2);
        assert_eq!(secrets.get(&w.secret).unwrap().as_deref(), Some("t-work-2"));
        assert_eq!(hub.current().unwrap().workspace.id, work);
        assert_eq!(
            hub.session(&work).unwrap().engine.lock().pending(),
            1,
            "its data stays"
        );

        // Kept apart after a restart too.
        hub.stop_all();
        drop(hub);
        let (hub, _) = open_hub(&dir, secrets);
        assert_eq!(hub.sessions().len(), 2);
        assert!(hub
            .session(&home)
            .unwrap()
            .engine
            .lock()
            .view()
            .get("issues", "i")
            .is_none());
        assert!(hub
            .session(&work)
            .unwrap()
            .engine
            .lock()
            .view()
            .get("issues", "i")
            .is_some());
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn a_refused_token_stops_only_its_workspace() {
        let dir = temp_dir("401");
        let secrets: Arc<dyn Secrets> = Arc::new(Memory::default());
        let (mut hub, _) = open_hub(&dir, secrets);
        let SignedIn::Added(a) = hub.sign_in(NOWHERE, "ta", &me("a", "A")).unwrap() else {
            panic!()
        };
        let SignedIn::Added(b) = hub
            .sign_in("http://127.0.0.1:7", "tb", &me("b", "B"))
            .unwrap()
        else {
            panic!()
        };
        for id in [&a, &b] {
            hub.session(id)
                .unwrap()
                .engine
                .lock()
                .bootstrap(1, &snapshot("x"))
                .unwrap();
            hub.on_event(id, &SyncEvent::Online(true));
        }
        assert_eq!(hub.tray().len(), 2, "the menu bar sums both");
        assert!(hub.on_event(&a, &SyncEvent::Unauthorized));
        let (sa, sb) = (hub.session(&a).unwrap(), hub.session(&b).unwrap());
        assert!(sa.expired && !sa.syncing() && !sa.online);
        assert!(!sb.expired && sb.syncing() && sb.online);
        assert!(
            sa.engine.lock().view().get("issues", "i").is_some(),
            "the data stays"
        );
        assert_eq!(
            hub.tray().len(),
            1,
            "a workspace that needs a sign-in is not counted"
        );
        assert!(!hub.on_event("gone", &SyncEvent::Unauthorized));
        hub.stop_all();
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn the_menu_bar_sums_every_workspace_and_names_them() {
        let dir = temp_dir("tray");
        let (mut hub, _) = open_hub(&dir, Arc::new(Memory::default()));
        let SignedIn::Added(a) = hub.sign_in(NOWHERE, "ta", &me("a", "업무")).unwrap() else {
            panic!()
        };
        hub.session(&a)
            .unwrap()
            .engine
            .lock()
            .bootstrap(1, &snapshot("하나"))
            .unwrap();
        // One workspace: notifications carry no name.
        assert!(
            hub.notes(&a).is_empty(),
            "open at the first sync is not news"
        );
        let mut two = snapshot("하나");
        two["notices"].as_array_mut().unwrap().push(json!({"id": "n2", "type": "failed", "issue_id": "i", "created_at": "2026-12-04T01:00:00Z"}));
        hub.session(&a)
            .unwrap()
            .engine
            .lock()
            .bootstrap(2, &two)
            .unwrap();
        assert_eq!(hub.notes(&a)[0].title, "실패 · WEB-3");

        let SignedIn::Added(b) = hub.sign_in(NOWHERE, "tb", &me("b", "개인")).unwrap() else {
            panic!()
        };
        let mut other = snapshot("둘");
        other["notices"][0]["created_at"] = json!("2026-12-04T02:00:00Z");
        hub.session(&b)
            .unwrap()
            .engine
            .lock()
            .bootstrap(1, &json!({}))
            .unwrap();
        assert!(hub.notes(&b).is_empty());
        hub.session(&b)
            .unwrap()
            .engine
            .lock()
            .bootstrap(2, &other)
            .unwrap();
        let notes = hub.notes(&b);
        assert_eq!(
            notes[0].title, "개인 · 리뷰 요청 · WEB-3",
            "named once there are two"
        );
        assert_eq!(notes[0].issue_id, "i");

        let tray = hub.tray();
        assert_eq!(tray.len(), 3);
        assert_eq!(
            tray.iter()
                .map(|t| (t.title.as_str(), t.item.id()))
                .collect::<Vec<_>>(),
            [("개인", "n1"), ("업무", "n2"), ("업무", "n1")]
        );
        assert_eq!(tray[0].workspace, b);
        hub.stop_all();
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn signing_out_removes_only_that_workspace() {
        let dir = temp_dir("out");
        let secrets: Arc<dyn Secrets> = Arc::new(Memory::default());
        let (mut hub, _) = open_hub(&dir, secrets.clone());
        let SignedIn::Added(a) = hub.sign_in(NOWHERE, "ta", &me("a", "A")).unwrap() else {
            panic!()
        };
        let SignedIn::Added(b) = hub.sign_in(NOWHERE, "tb", &me("b", "B")).unwrap() else {
            panic!()
        };
        for id in [&a, &b] {
            hub.session(id)
                .unwrap()
                .engine
                .lock()
                .bootstrap(1, &snapshot("x"))
                .unwrap();
        }
        hub.select(&a).unwrap();
        let (wa, wb) = (
            hub.workspace(&a).unwrap().clone(),
            hub.workspace(&b).unwrap().clone(),
        );

        // Waiting requests keep it signed in.
        hub.session(&b)
            .unwrap()
            .engine
            .lock()
            .request("issue.update", json!({"id": "i", "patch": {"title": "y"}}))
            .unwrap();
        assert!(matches!(hub.sign_out(&b), Err(SignOut::Pending(1))));
        assert!(hub.session(&b).is_some());

        hub.sign_out(&a).unwrap();
        assert!(hub.session(&a).is_none());
        assert!(!dir.join(&wa.db).exists());
        assert_eq!(secrets.get(&wa.secret).unwrap(), None);
        // The other one is untouched, and is current now.
        assert_eq!(hub.current().unwrap().workspace.id, b);
        assert!(dir.join(&wb.db).exists());
        assert_eq!(secrets.get(&wb.secret).unwrap().as_deref(), Some("tb"));
        assert_eq!(hub.session(&b).unwrap().engine.lock().pending(), 1);
        hub.stop_all();
        drop(hub);
        let (hub, _) = open_hub(&dir, secrets);
        assert_eq!(
            hub.workspaces()
                .iter()
                .map(|w| w.id.clone())
                .collect::<Vec<_>>(),
            [b]
        );
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn names_and_colors() {
        let dir = temp_dir("names");
        let (mut hub, _) = open_hub(&dir, Arc::new(Memory::default()));
        let SignedIn::Added(a) = hub.sign_in(NOWHERE, "ta", &me("a", "민지")).unwrap() else {
            panic!()
        };
        assert_eq!(hub.workspace(&a).unwrap().color, "mint");
        hub.rename(&a, " 업무용 ", "rose").unwrap();
        let w = hub.workspace(&a).unwrap();
        assert_eq!((w.title(), w.color.as_str()), ("업무용".into(), "rose"));
        hub.rename(&a, "", "nope").unwrap();
        let w = hub.workspace(&a).unwrap();
        assert_eq!((w.title(), w.color.as_str()), ("민지".into(), "rose"));
        let SignedIn::Added(b) = hub.sign_in(NOWHERE, "tb", &me("b", "B")).unwrap() else {
            panic!()
        };
        assert_eq!(hub.workspace(&b).unwrap().color, "mint", "the first unused");
        hub.stop_all();
        let _ = std::fs::remove_dir_all(dir);
    }

    #[test]
    fn env_sign_in_is_one_workspace() {
        let dir = temp_dir("env");
        let secrets: Arc<dyn Secrets> = Arc::new(Memory::default());
        let (mut hub, _) = open_hub(&dir, secrets.clone());
        let id = hub.only(NOWHERE, "t-env").unwrap();
        hub.start_all();
        assert_eq!(hub.sessions().len(), 1);
        assert!(!hub.current().unwrap().expired);
        hub.stop_all();
        drop(hub);
        let (mut hub, _) = open_hub(&dir, Arc::new(Memory::default()));
        assert_eq!(
            hub.only(NOWHERE, "t-env").unwrap(),
            id,
            "the same store next time"
        );
        hub.stop_all();
        let _ = std::fs::remove_dir_all(dir);
    }
}
