//! The app's state on the main thread: the engine's rows as the screens read
//! them, the connection, the embedded runner and the sign-in.

use std::sync::Arc;

use gpui::Context;
use mtcore::api::{self, Client};
use mtcore::engine::Shared;
use mtcore::model::Rows;
use mtcore::runner;
use mtcore::secrets::{self, Secrets};
use mtcore::sync::{self, SyncEvent};
use mtcore::view::{self, InboxItem};
use mtcore::Error;
use serde_json::Value;

/// Things other threads tell the main thread.
pub enum AppEvent {
    Sync(SyncEvent),
    Runner(runner::Status),
    Hotkey,
    /// The menu bar list: open the inbox at this item, or just the window.
    OpenInbox(Option<String>),
    /// A notification was clicked: open this issue.
    OpenIssue(String),
    Quit,
}

#[derive(Clone, Debug, PartialEq)]
pub enum Target {
    Inbox(Option<String>),
    Issue(String),
}

pub struct Model {
    pub engine: Shared,
    pub rows: Arc<Rows>,
    pub inbox: Vec<InboxItem>,
    pub online: bool,
    pub pending: usize,
    pub toast: Option<String>,
    pub runner: runner::Status,
    pub server: Option<String>,
    /// No usable token: the first-run screen is shown.
    pub needs_login: bool,
    pub login_failed: bool,
    pub signing_in: bool,
    sync: Option<sync::Sync>,
    secrets: Arc<dyn Secrets>,
    events: async_channel::Sender<AppEvent>,
    pub launchd_label: String,
}

const STORAGE_ERROR: &str = "기기 저장소를 사용할 수 없습니다";

impl Model {
    pub fn new(
        engine: Shared,
        secrets: Arc<dyn Secrets>,
        events: async_channel::Sender<AppEvent>,
        launchd_label: String,
    ) -> Self {
        let rows = engine.lock().view();
        let mut model = Self {
            rows,
            engine,
            inbox: Vec::new(),
            online: false,
            pending: 0,
            toast: None,
            runner: runner::Status::Stopped,
            server: None,
            needs_login: true,
            login_failed: false,
            signing_in: false,
            sync: None,
            secrets,
            events,
            launchd_label,
        };
        model.reload();
        model
    }

    /// Reads the engine again after a change.
    pub fn reload(&mut self) {
        let engine = self.engine.lock();
        self.rows = engine.view();
        self.pending = engine.pending();
        drop(engine);
        self.inbox = view::inbox_items(&self.rows);
    }

    /// Starts syncing with a known sign-in: `MT_SERVER`/`MT_TOKEN` when given
    /// (tests; the Keychain is not touched), else the stored server and its Keychain token.
    pub fn resume(&mut self, env_server: Option<String>, env_token: Option<String>) {
        let stored = self.engine.lock().meta("server").ok().flatten();
        let (server, token) = match (env_server, env_token) {
            (Some(server), Some(token)) => (Some(server), Some(token)),
            (env_server, _) => {
                let server = env_server.or(stored);
                let token = server.as_deref().and_then(|s| {
                    secrets::load(self.secrets.as_ref(), s)
                        .map_err(|err| eprintln!("[mt] {err}"))
                        .ok()
                        .flatten()
                        .map(|c| c.token)
                });
                (server, token)
            }
        };
        self.server = server.clone();
        match (server, token) {
            (Some(server), Some(token)) => self.start_sync(&server, &token),
            _ => self.needs_login = true,
        }
    }

    fn start_sync(&mut self, server: &str, token: &str) {
        let events = self.events.clone();
        self.sync = Some(sync::start(
            Client::new(server, token),
            self.engine.clone(),
            move |event| {
                let _ = events.send_blocking(AppEvent::Sync(event));
            },
        ));
        self.needs_login = false;
    }

    pub fn on_sync(&mut self, event: SyncEvent, cx: &mut Context<Self>) {
        match event {
            SyncEvent::Changed => self.reload(),
            SyncEvent::Online(online) => self.online = online,
            SyncEvent::Rejected(reasons) => self.toast = Some(reasons.join("\n")),
            SyncEvent::Unauthorized => {
                self.sync = None;
                self.online = false;
                self.needs_login = true;
                self.login_failed = true;
            }
        }
        cx.notify();
    }

    /// Queues a request, shows it at once and asks the sender to push it.
    /// False when the device store refused it; the caller keeps what was typed.
    pub fn request(&mut self, (name, args): (&str, Value), cx: &mut Context<Self>) -> bool {
        let result = self.engine.lock().request(name, args);
        match result {
            Ok(_) => {
                self.reload();
                if let Some(sync) = &self.sync {
                    sync.flush();
                }
            }
            Err(err) => {
                eprintln!("[mt] request {name}: {err}");
                self.toast = Some(STORAGE_ERROR.into());
            }
        }
        cx.notify();
        self.toast.as_deref() != Some(STORAGE_ERROR)
    }

    pub fn dismiss_toast(&mut self, cx: &mut Context<Self>) {
        self.toast = None;
        cx.notify();
    }

    pub fn set_runner(&mut self, status: runner::Status, cx: &mut Context<Self>) {
        self.runner = status;
        cx.notify();
    }

    /// First run: checks the address and token with one bootstrap, then keeps
    /// the token in the Keychain and the address in the local db.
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
        let fetched = off_main(move || client.bootstrap());
        cx.spawn(async move |this, cx| {
            let fetched = fetched.await;
            let _ = this.update(cx, |model, cx| {
                model.signing_in = false;
                match model.finish_sign_in(&server, &token, fetched) {
                    Ok(()) => model.reload(),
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

    fn finish_sign_in(
        &mut self,
        server: &str,
        token: &str,
        fetched: mtcore::Result<(i64, Value)>,
    ) -> mtcore::Result<()> {
        let (seq, rows) = fetched?;
        secrets::save(self.secrets.as_ref(), server, token)?;
        let mut engine = self.engine.lock();
        // Another server's rows and queued requests do not belong to this one.
        if engine.meta("server")?.as_deref() != Some(server) {
            engine.reset()?;
        }
        engine.set_meta("server", server)?;
        engine.bootstrap(seq, &rows)?;
        drop(engine);
        self.server = Some(server.to_string());
        self.login_failed = false;
        self.start_sync(server, token);
        Ok(())
    }

    pub fn stop_sync(&mut self) {
        self.sync = None;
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
