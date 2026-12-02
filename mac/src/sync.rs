//! SPEC §7 client in Rust: token login, bootstrap, WebSocket catch-up.
//! Runs on its own thread; the UI only learns that something changed.

use std::path::PathBuf;
use std::thread;
use std::time::Duration;

use serde_json::{json, Value};
use tungstenite::client::IntoClientRequest;
use tungstenite::http::HeaderValue;
use tungstenite::Message;

use crate::store::Store;
use crate::Event;

#[derive(Clone)]
pub struct Config {
    pub server: String,
    pub db_path: PathBuf,
    /// Pre-issued API token (SPEC §13). Preferred.
    pub token: Option<String>,
    /// One-time password used only to mint a token on first run.
    pub password: Option<String>,
}

type Result<T> = std::result::Result<T, Box<dyn std::error::Error>>;

pub fn spawn(config: Config, tx: async_channel::Sender<Event>) {
    thread::spawn(move || {
        let mut backoff = 1;
        loop {
            match run_once(&config, &tx) {
                Ok(()) => backoff = 1,
                Err(err) => {
                    eprintln!("[mt] sync error: {err}");
                    let _ = tx.send_blocking(Event::Status(format!("오프라인: {err}")));
                }
            }
            // 1s, 2s, 4s ... 30s (SPEC §7.4).
            thread::sleep(Duration::from_secs(backoff));
            backoff = (backoff * 2).min(30);
        }
    });
}

fn run_once(config: &Config, tx: &async_channel::Sender<Event>) -> Result<()> {
    let mut store = Store::open(&config.db_path)?;
    let token = ensure_token(config, &store)?;
    let bearer = format!("Bearer {token}");

    if store.last_seq()? == 0 {
        let snapshot: Value = ureq::get(&format!("{}/api/sync/bootstrap", config.server))
            .set("Authorization", &bearer)
            .call()?
            .into_json()?;
        let seq = snapshot["seq"].as_i64().unwrap_or(0);
        store.replace_all(seq, &snapshot["rows"])?;
        eprintln!("[mt] bootstrap seq={seq}");
        let _ = tx.send_blocking(Event::Changed);
    }

    let since = store.last_seq()?;
    let ws_url = format!(
        "{}/api/sync/ws?since={since}",
        config.server.replacen("http", "ws", 1)
    );
    let mut request = ws_url.into_client_request()?;
    request
        .headers_mut()
        .insert("Authorization", HeaderValue::from_str(&bearer)?);
    let (mut socket, _) = tungstenite::connect(request)?;
    eprintln!("[mt] ws connected since={since}");
    let _ = tx.send_blocking(Event::Status("연결됨".into()));

    loop {
        let message = socket.read()?;
        let Message::Text(text) = message else {
            if matches!(message, Message::Close(_)) {
                return Ok(());
            }
            continue;
        };
        let value: Value = serde_json::from_str(text.as_str())?;
        if value["t"] != "change" {
            continue;
        }
        let seq = value["seq"].as_i64().unwrap_or(0);
        store.apply_change(
            seq,
            value["entity"].as_str().unwrap_or_default(),
            value["id"].as_str().unwrap_or_default(),
            value["op"].as_str().unwrap_or_default(),
            &value["row"],
        )?;
        eprintln!("[mt] ws change seq={seq} at={}", crate::now_ms());
        let _ = tx.send_blocking(Event::Changed);
    }
}

/// Uses the configured or stored token; otherwise exchanges the password once.
fn ensure_token(config: &Config, store: &Store) -> Result<String> {
    if let Some(token) = &config.token {
        return Ok(token.clone());
    }
    if let Some(token) = store.meta("token")? {
        return Ok(token);
    }
    let password = config
        .password
        .as_deref()
        .ok_or("MT_TOKEN 또는 MT_PASSWORD가 필요합니다")?;
    let login = ureq::post(&format!("{}/api/login", config.server))
        .send_json(json!({ "password": password }))?;
    let cookie = login
        .header("set-cookie")
        .and_then(|c| c.split(';').next())
        .ok_or("로그인 응답에 세션 쿠키가 없습니다")?
        .to_string();
    // The cookie is Secure, so it is sent by hand over plain http in dev.
    let snapshot: Value = ureq::get(&format!("{}/api/sync/bootstrap", config.server))
        .set("Cookie", &cookie)
        .call()?
        .into_json()?;
    let actor = snapshot["rows"]["actors"]
        .as_array()
        .and_then(|list| list.iter().find(|a| a["kind"] == "human"))
        .and_then(|a| a["id"].as_str())
        .ok_or("사람 계정이 없습니다")?
        .to_string();
    let created: Value = ureq::post(&format!("{}/api/tokens", config.server))
        .set("Cookie", &cookie)
        .send_json(json!({ "actor_id": actor }))?
        .into_json()?;
    let token = created["token"]
        .as_str()
        .ok_or("토큰 응답에 token이 없습니다")?
        .to_string();
    // Spike: kept in SQLite. The real app should use the macOS Keychain.
    store.set_meta("token", &token)?;
    eprintln!("[mt] token issued and stored");
    Ok(token)
}
