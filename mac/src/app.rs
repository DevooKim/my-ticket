//! The app's state on the main thread: every workspace (SPEC §12) with the
//! current one's rows as the screens read them, the embedded runners and the
//! sign-in.

use std::sync::Arc;

use gpui::Context;
use mtcore::api::{self, Client};
use mtcore::model::Rows;
use mtcore::notify::Note;
use mtcore::runner;
use mtcore::sync::SyncEvent;
use mtcore::view::{self, InboxItem};
use mtcore::workspace::{Hub, SignOut, Workspace};
use mtcore::Error;
use serde_json::Value;

/// Things other threads tell the main thread. Workspaces are named by their id.
pub enum AppEvent {
    Sync(String, SyncEvent),
    /// An embedded runner by its name (`default` or a workspace runner).
    Runner(String, runner::Status),
    Hotkey,
    /// The menu bar list: open the inbox at this workspace's item, or just the window.
    OpenInbox(Option<(String, String)>),
    /// A notification was clicked: open this workspace's issue.
    OpenIssue(String, String),
    Quit,
}

#[derive(Clone, Debug, PartialEq)]
pub enum Target {
    Inbox(Option<String>),
    Issue(String),
}

/// What the sign-in screen shows.
#[derive(Clone, Debug, PartialEq)]
pub struct Login {
    /// The address to fill in.
    pub server: Option<String>,
    /// The account to sign in again ("<아이디>로 로그인하세요").
    pub login: Option<String>,
    /// Another workspace can be shown instead: "취소".
    pub cancel: bool,
}

pub struct Model {
    pub hub: Hub,
    /// The current workspace's rows and their reading, for the screens.
    pub rows: Arc<Rows>,
    pub inbox: Vec<InboxItem>,
    pub online: bool,
    pub pending: usize,
    pub toast: Option<String>,
    /// The embedded runners by name, `default` first.
    pub runners: Vec<(String, runner::Status)>,
    /// "워크스페이스 추가" opened the sign-in screen.
    pub adding: bool,
    pub login_failed: bool,
    pub signing_in: bool,
    /// Grows each time the sign-in screen opens for another workspace, so the
    /// window fills its fields again.
    pub login_epoch: u64,
    pub launchd_label: String,
}

const STORAGE_ERROR: &str = "기기 저장소를 사용할 수 없습니다";

impl Model {
    pub fn new(hub: Hub, launchd_label: String) -> Self {
        let mut model = Self {
            hub,
            rows: Arc::new(Rows::default()),
            inbox: Vec::new(),
            online: false,
            pending: 0,
            toast: None,
            runners: Vec::new(),
            adding: false,
            login_failed: false,
            signing_in: false,
            login_epoch: 0,
            launchd_label,
        };
        model.reload();
        model
    }

    /// Starts every workspace with a token and asks each server who the token is.
    pub fn start(&mut self, cx: &mut Context<Self>) {
        self.hub.start_all();
        for w in self.hub.workspaces() {
            self.refresh_me(&w.id, cx);
        }
        self.reload();
    }

    pub fn current(&self) -> Option<&Workspace> {
        self.hub.current().map(|s| &s.workspace)
    }

    pub fn current_id(&self) -> Option<String> {
        self.current().map(|w| w.id.clone())
    }

    /// Reads the current workspace again after a change.
    pub fn reload(&mut self) {
        match self.hub.current() {
            Some(session) => {
                let engine = session.engine.lock();
                self.rows = engine.view();
                self.pending = engine.pending();
                drop(engine);
                self.online = session.online;
            }
            None => {
                self.rows = Arc::new(Rows::default());
                self.pending = 0;
                self.online = false;
            }
        }
        self.inbox = view::inbox_items(&self.rows);
    }

    /// The sign-in screen, when it is up: adding a workspace, none yet, or the
    /// current one's token was refused.
    pub fn login(&self) -> Option<Login> {
        let current = self.hub.current();
        let others = self
            .hub
            .sessions()
            .iter()
            .any(|s| !s.expired && Some(&s.workspace.id) != current.map(|c| &c.workspace.id));
        match current {
            None => Some(Login {
                server: None,
                login: None,
                cancel: false,
            }),
            Some(s) if self.adding => Some(Login {
                server: Some(s.workspace.server.clone()),
                login: None,
                cancel: true,
            }),
            Some(s) if s.expired => Some(Login {
                server: Some(s.workspace.server.clone()),
                login: s.workspace.login.clone(),
                cancel: others,
            }),
            Some(_) => None,
        }
    }

    pub fn needs_login(&self) -> bool {
        self.login().is_some()
    }

    /// Shows another workspace. One whose token was refused opens its sign-in.
    pub fn select(&mut self, id: &str, cx: &mut Context<Self>) {
        if self.current_id().as_deref() != Some(id) {
            if let Err(err) = self.hub.select(id) {
                eprintln!("[mt] select workspace: {err}");
                return;
            }
            self.login_epoch += 1;
        }
        self.adding = false;
        self.login_failed = false;
        self.reload();
        cx.notify();
    }

    pub fn add_workspace(&mut self, cx: &mut Context<Self>) {
        self.adding = true;
        self.login_failed = false;
        self.login_epoch += 1;
        cx.notify();
    }

    /// "취소" on the sign-in screen: back to the workspace shown before, or
    /// for a refused one, the latest one that still syncs.
    pub fn cancel_login(&mut self, cx: &mut Context<Self>) {
        if self.adding {
            self.adding = false;
        } else if let Some(next) = self
            .hub
            .sessions()
            .iter()
            .filter(|s| !s.expired)
            .max_by_key(|s| s.workspace.last_used_at)
            .map(|s| s.workspace.id.clone())
        {
            let _ = self.hub.select(&next);
        }
        self.login_failed = false;
        self.login_epoch += 1;
        self.reload();
        cx.notify();
    }

    /// A sync event of one workspace. Returns the notifications it brought.
    pub fn on_sync(&mut self, id: &str, event: SyncEvent, cx: &mut Context<Self>) -> Vec<Note> {
        if !self.hub.on_event(id, &event) {
            return Vec::new();
        }
        let current = self.current_id().as_deref() == Some(id);
        let notes = match &event {
            SyncEvent::Changed => self.hub.notes(id),
            SyncEvent::Rejected(reasons) if current => {
                self.toast = Some(reasons.join("\n"));
                Vec::new()
            }
            SyncEvent::Unauthorized if current => {
                self.login_failed = true;
                self.login_epoch += 1;
                Vec::new()
            }
            _ => Vec::new(),
        };
        if current {
            self.reload();
        }
        cx.notify();
        notes
    }

    /// Queues a request in the current workspace.
    pub fn request(&mut self, request: (&str, Value), cx: &mut Context<Self>) -> bool {
        match self.current_id() {
            Some(id) => self.request_in(&id, request, cx),
            None => false,
        }
    }

    /// Queues a request in a workspace, shows it at once and asks its sender
    /// to push it. False when the device store refused it; the caller keeps
    /// what was typed.
    pub fn request_in(
        &mut self,
        id: &str,
        (name, args): (&str, Value),
        cx: &mut Context<Self>,
    ) -> bool {
        let Some(session) = self.hub.session(id) else {
            return false;
        };
        let result = session.engine.lock().request(name, args);
        let kept = result.is_ok();
        match result {
            Ok(_) => {
                session.flush();
                self.reload();
            }
            Err(err) => {
                eprintln!("[mt] request {name}: {err}");
                self.toast = Some(STORAGE_ERROR.into());
            }
        }
        cx.notify();
        kept
    }

    /// The rows of a workspace (the quick entry may show another one).
    pub fn rows_of(&self, id: &str) -> Arc<Rows> {
        self.hub
            .session(id)
            .map(|s| s.engine.lock().view())
            .unwrap_or_default()
    }

    pub fn dismiss_toast(&mut self, cx: &mut Context<Self>) {
        self.toast = None;
        cx.notify();
    }

    pub fn set_runner(&mut self, name: String, status: runner::Status, cx: &mut Context<Self>) {
        match self.runners.iter_mut().find(|(n, _)| *n == name) {
            Some(slot) => slot.1 = status,
            None => {
                self.runners.push((name, status));
                self.runners
                    .sort_by_key(|(n, _)| (n != "default", n.clone()));
            }
        }
        cx.notify();
    }

    /// Checks the address and token with `GET /api/me`, then keeps the token
    /// in the Keychain: a new workspace, or the account's own with a new token.
    pub fn sign_in(&mut self, server_input: &str, token_input: &str, cx: &mut Context<Self>) {
        let (Some(server), token) = (
            api::normalize_server(server_input),
            token_input.trim().to_string(),
        ) else {
            self.login_failed = true;
            cx.notify();
            return;
        };
        if token.is_empty() || self.signing_in {
            self.login_failed = token.is_empty();
            cx.notify();
            return;
        }
        self.signing_in = true;
        self.login_failed = false;
        cx.notify();
        let client = Client::new(&server, &token);
        let fetched = off_main(move || client.me());
        cx.spawn(async move |this, cx| {
            let fetched = fetched.await;
            let _ = this.update(cx, |model, cx| {
                model.signing_in = false;
                match fetched.and_then(|me| model.hub.sign_in(&server, &token, &me)) {
                    Ok(signed) => {
                        eprintln!("[mt] signed in {signed:?}");
                        model.adding = false;
                        model.login_epoch += 1;
                        model.reload();
                    }
                    Err(err) => {
                        eprintln!("[mt] sign in: {err}");
                        model.login_failed = true;
                    }
                }
                cx.notify();
            });
        })
        .detach();
    }

    /// Signs the current workspace out, unless requests still wait to be
    /// sent; then the latest other workspace, or the sign-in screen.
    pub fn sign_out(&mut self, cx: &mut Context<Self>) {
        let Some(id) = self.current_id() else {
            return;
        };
        match self.hub.sign_out(&id) {
            Ok(()) => {
                eprintln!("[mt] signed out workspace {id}");
                self.adding = false;
                self.login_failed = false;
                self.login_epoch += 1;
            }
            Err(SignOut::Pending(n)) => self.toast = Some(format!("전송 대기 {n}개")),
            Err(SignOut::Failed(err)) => {
                eprintln!("[mt] sign out: {err}");
                self.toast = Some(STORAGE_ERROR.into());
            }
        }
        self.reload();
        cx.notify();
    }

    pub fn rename(&mut self, id: &str, label: &str, color: &str, cx: &mut Context<Self>) {
        if let Err(err) = self.hub.rename(id, label, color) {
            eprintln!("[mt] rename workspace: {err}");
            self.toast = Some(STORAGE_ERROR.into());
        }
        cx.notify();
    }

    /// Fills a workspace's account, login and name from its server.
    fn refresh_me(&mut self, id: &str, cx: &mut Context<Self>) {
        let Some(client) = self.hub.client(id) else {
            return;
        };
        let id = id.to_string();
        let fetched = off_main(move || client.me());
        cx.spawn(async move |this, cx| {
            let me = fetched.await;
            let _ = this.update(cx, |model, cx| match me {
                Ok(me) => {
                    if let Err(err) = model.hub.update_me(&id, &me) {
                        eprintln!("[mt] update workspace: {err}");
                    }
                    cx.notify();
                }
                // A refused token shows through the sync; offline keeps the last names.
                Err(err) => eprintln!("[mt] me {id}: {err}"),
            });
        })
        .detach();
    }

    pub fn stop_sync(&mut self) {
        self.hub.stop_all();
    }
}

/// Runs blocking work (HTTP) on its own thread and awaits the answer.
pub fn off_main<R: Send + 'static>(
    work: impl FnOnce() -> mtcore::Result<R> + Send + 'static,
) -> impl std::future::Future<Output = mtcore::Result<R>> {
    let (tx, rx) = async_channel::bounded(1);
    std::thread::spawn(move || {
        let _ = tx.send_blocking(work());
    });
    async move {
        rx.recv()
            .await
            .unwrap_or_else(|_| Err(Error::Other("worker ended".into())))
    }
}
