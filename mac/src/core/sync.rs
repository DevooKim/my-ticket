//! SPEC §7 sync on two threads: one reads the WebSocket (bootstrap first when
//! the device has no copy, or again after a resync), one sends the outbox.
//! The UI only hears events.

use std::net::TcpStream;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::{self, RecvTimeoutError, Sender};
use std::sync::Arc;
use std::thread;
use std::time::{Duration, Instant};

use tungstenite::client::IntoClientRequest;
use tungstenite::http::HeaderValue;
use tungstenite::stream::MaybeTlsStream;
use tungstenite::Message;

use crate::api::{self, Client, Incoming};
use crate::engine::Shared;
use crate::model::{rejection_text, Change};
use crate::{Error, Result};

#[derive(Clone, Debug, PartialEq)]
pub enum SyncEvent {
    /// Rows or the outbox changed; read the engine again.
    Changed,
    Online(bool),
    /// Refused requests, already in screen words.
    Rejected(Vec<String>),
    /// The token is no longer accepted.
    Unauthorized,
}

/// The server sends a ping every 20s; this long without any message means the
/// connection is dead even if the socket has not noticed (same as the web).
const SILENCE: Duration = Duration::from_secs(45);
const MAX_BACKOFF: Duration = Duration::from_secs(30);

pub struct Sync {
    wake: Sender<()>,
    stop: Arc<AtomicBool>,
}

impl Sync {
    /// Asks the sender to push the outbox now.
    pub fn flush(&self) {
        let _ = self.wake.send(());
    }

    pub fn stop(&self) {
        self.stop.store(true, Ordering::SeqCst);
        let _ = self.wake.send(());
    }
}

impl Drop for Sync {
    fn drop(&mut self) {
        self.stop();
    }
}

pub fn start(
    client: Client,
    engine: Shared,
    events: impl Fn(SyncEvent) + Send + std::marker::Sync + 'static,
) -> Sync {
    let (wake, woken) = mpsc::channel::<()>();
    let stop = Arc::new(AtomicBool::new(false));
    let online = Arc::new(AtomicBool::new(false));
    let events = Arc::new(events);

    {
        let (client, engine, stop, online, events, wake) = (
            client.clone(),
            engine.clone(),
            stop.clone(),
            online.clone(),
            events.clone(),
            wake.clone(),
        );
        thread::spawn(move || {
            let mut backoff = Duration::from_secs(1);
            while !stop.load(Ordering::SeqCst) {
                let result = read_loop(
                    &client,
                    &engine,
                    &stop,
                    &mut backoff,
                    &|connected| {
                        online.store(connected, Ordering::SeqCst);
                        events(SyncEvent::Online(connected));
                        if connected {
                            // Reconnected: the outbox goes first (SPEC §7.4).
                            let _ = wake.send(());
                        }
                    },
                    &*events,
                );
                if online.swap(false, Ordering::SeqCst) {
                    events(SyncEvent::Online(false));
                }
                match result {
                    Err(Error::Unauthorized) => {
                        events(SyncEvent::Unauthorized);
                        return;
                    }
                    Err(err) => eprintln!("[mt] sync: {err}"),
                    Ok(()) => {}
                }
                sleep_unless(&stop, backoff);
                backoff = (backoff * 2).min(MAX_BACKOFF);
            }
        });
    }

    {
        let (stop, events) = (stop.clone(), events.clone());
        thread::spawn(move || loop {
            match woken.recv_timeout(Duration::from_secs(10)) {
                Ok(()) | Err(RecvTimeoutError::Timeout) => {}
                Err(RecvTimeoutError::Disconnected) => return,
            }
            while woken.try_recv().is_ok() {}
            if stop.load(Ordering::SeqCst) {
                return;
            }
            if !online.load(Ordering::SeqCst) {
                continue;
            }
            match send_outbox(&client, &engine, &*events) {
                Err(Error::Unauthorized) => events(SyncEvent::Unauthorized),
                Err(err) => eprintln!("[mt] send: {err}"),
                Ok(()) => {}
            }
        });
    }

    Sync { wake, stop }
}

fn sleep_unless(stop: &AtomicBool, total: Duration) {
    let until = Instant::now() + total;
    while !stop.load(Ordering::SeqCst) && Instant::now() < until {
        thread::sleep(Duration::from_millis(100));
    }
}

/// Sends unsent requests in batches of 100 until none are left.
pub fn send_outbox(client: &Client, engine: &Shared, events: &dyn Fn(SyncEvent)) -> Result<()> {
    loop {
        let batch = engine.lock().unsent(100);
        if batch.is_empty() {
            return Ok(());
        }
        let results = client.mutate(&batch)?;
        let reasons = engine.lock().results(&results)?;
        events(SyncEvent::Changed);
        if !reasons.is_empty() {
            events(SyncEvent::Rejected(
                reasons.iter().map(|r| rejection_text(r)).collect(),
            ));
        }
    }
}

fn set_timeout(socket: &mut tungstenite::WebSocket<MaybeTlsStream<TcpStream>>, timeout: Duration) {
    let stream = match socket.get_mut() {
        MaybeTlsStream::Plain(stream) => stream,
        MaybeTlsStream::Rustls(stream) => stream.get_mut(),
        _ => return,
    };
    let _ = stream.set_read_timeout(Some(timeout));
}

fn read_loop(
    client: &Client,
    engine: &Shared,
    stop: &AtomicBool,
    backoff: &mut Duration,
    connected: &dyn Fn(bool),
    events: &dyn Fn(SyncEvent),
) -> Result<()> {
    'connect: loop {
        if !engine.lock().ready() {
            let (seq, rows) = client.bootstrap()?;
            engine.lock().bootstrap(seq, &rows)?;
            events(SyncEvent::Changed);
        }
        let since = engine.lock().last_seq().unwrap_or(0);
        let mut request = api::ws_url(&client.server, since).into_client_request()?;
        request.headers_mut().insert(
            "Authorization",
            HeaderValue::from_str(&client.bearer()).map_err(|_| Error::Invalid("token"))?,
        );
        let (mut socket, _) = tungstenite::connect(request)?;
        *backoff = Duration::from_secs(1);
        connected(true);

        let mut last = Instant::now();
        let mut batch: Vec<Change> = Vec::new();
        loop {
            if stop.load(Ordering::SeqCst) {
                let _ = socket.close(None);
                return Ok(());
            }
            // Idle: wake once a second to check `stop` and the silence limit.
            // Mid-batch: a short wait gathers a burst into one write (as the web's 16ms).
            set_timeout(
                &mut socket,
                if batch.is_empty() {
                    Duration::from_secs(1)
                } else {
                    Duration::from_millis(16)
                },
            );
            match socket.read() {
                Ok(Message::Text(text)) => {
                    last = Instant::now();
                    match api::parse_message(text.as_str())? {
                        Some(Incoming::Change(change)) => {
                            batch.push(change);
                            if batch.len() >= 500 {
                                apply(engine, &mut batch, events)?;
                            }
                        }
                        Some(Incoming::Cursor(seq)) => {
                            // The changes before the ping come first.
                            apply(engine, &mut batch, events)?;
                            if engine.lock().advance(seq)? {
                                events(SyncEvent::Changed);
                            }
                        }
                        Some(Incoming::Resync) => {
                            // Changes still in the batch are part of the view being dropped.
                            batch.clear();
                            engine.lock().resync()?;
                            let _ = socket.close(None);
                            continue 'connect;
                        }
                        None => {}
                    }
                }
                Ok(Message::Close(_)) => return Ok(()),
                Ok(_) => last = Instant::now(),
                Err(tungstenite::Error::Io(err))
                    if matches!(
                        err.kind(),
                        std::io::ErrorKind::WouldBlock | std::io::ErrorKind::TimedOut
                    ) =>
                {
                    apply(engine, &mut batch, events)?;
                    if last.elapsed() > SILENCE {
                        return Err(Error::Network("no message for 45s".into()));
                    }
                }
                Err(err) => return Err(err.into()),
            }
        }
    }
}

fn apply(engine: &Shared, batch: &mut Vec<Change>, events: &dyn Fn(SyncEvent)) -> Result<()> {
    if batch.is_empty() {
        return Ok(());
    }
    let changed = engine.lock().receive(batch)?;
    batch.clear();
    if changed {
        events(SyncEvent::Changed);
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    // The production server is HTTPS (Tailscale). Building the TLS client must not
    // panic for want of a crypto provider; a peer that is not TLS just fails the handshake.
    #[test]
    fn wss_builds_a_tls_client() {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let port = listener.local_addr().unwrap().port();
        let peer = thread::spawn(move || {
            if let Ok((mut stream, _)) = listener.accept() {
                let _ = std::io::Write::write_all(&mut stream, b"not tls\r\n\r\n");
            }
        });
        let result = tungstenite::connect(format!("wss://127.0.0.1:{port}/api/sync/ws?since=0"));
        assert!(result.is_err());
        let _ = peer.join();
    }
}
