mod shell;
mod store;
mod sync;
mod ui;

use std::path::PathBuf;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use gpui::{
    px, size, App, AppContext, Application, Bounds, WindowBounds, WindowKind, WindowOptions,
};

pub enum Event {
    Status(String),
    Changed,
    Hotkey,
    TrayClick,
    Probe,
}

pub fn now_ms() -> u128 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis())
        .unwrap_or(0)
}

fn env(name: &str) -> Option<String> {
    std::env::var(name).ok().filter(|v| !v.is_empty())
}

fn main() {
    let config = sync::Config {
        server: env("MT_SERVER").unwrap_or_else(|| "http://127.0.0.1:8080".into()),
        db_path: PathBuf::from(env("MT_MAC_DB").unwrap_or_else(|| "my-ticket-mac.db".into())),
        token: env("MT_TOKEN"),
        password: env("MT_PASSWORD"),
    };
    let (tx, rx) = async_channel::unbounded::<Event>();
    sync::spawn(config.clone(), tx.clone());

    // Spike hooks: let a test run shut the app down and exercise the hotkey/notification paths.
    let exit_after = env("MT_SPIKE_EXIT_SECS").and_then(|v| v.parse::<u64>().ok());
    let auto_quick = env("MT_SPIKE_AUTO_QUICK_MS").and_then(|v| v.parse::<u64>().ok());
    let notify_test = env("MT_SPIKE_NOTIFY").is_some();
    // With the display asleep macOS stops GPUI's display link, so no frame is drawn.
    // This builds the frame (layout + paint) by hand to time everything but the GPU present.
    let force_draw = env("MT_SPIKE_FORCE_DRAW").is_some();

    Application::new().run(move |cx: &mut App| {
        let store = match store::Store::open(&config.db_path) {
            Ok(store) => store,
            Err(err) => {
                eprintln!("[mt] open local db failed: {err}");
                cx.quit();
                return;
            }
        };
        let bounds = Bounds::centered(None, size(px(720.), px(520.)), cx);
        let window = cx
            .open_window(
                WindowOptions {
                    window_bounds: Some(WindowBounds::Windowed(bounds)),
                    ..Default::default()
                },
                |_, cx| cx.new(|_| ui::IssueList::new(store)),
            )
            .expect("open main window");
        let initial = window
            .read_with(cx, |list, _| list.pending())
            .unwrap_or_default();
        let shell = shell::Shell::new(tx.clone(), initial);
        eprintln!("[mt] window opened at={}", now_ms());

        if notify_test {
            shell::notify("my-ticket", "확인할 것이 있습니다 (스파이크 알림 시험)");
        }
        {
            let tx = tx.clone();
            std::thread::spawn(move || {
                std::thread::sleep(Duration::from_millis(1500));
                let _ = tx.send_blocking(Event::Probe);
            });
        }
        if let Some(ms) = auto_quick {
            let tx = tx.clone();
            std::thread::spawn(move || {
                std::thread::sleep(Duration::from_millis(ms));
                let _ = tx.send_blocking(Event::Hotkey);
            });
        }
        if let Some(secs) = exit_after {
            cx.spawn(async move |cx| {
                cx.background_executor()
                    .timer(Duration::from_secs(secs))
                    .await;
                let _ = cx.update(|cx| cx.quit());
            })
            .detach();
        }

        cx.spawn(async move |cx| {
            let mut notified = initial;
            while let Ok(event) = rx.recv().await {
                match event {
                    Event::Status(text) => {
                        let _ = window.update(cx, |list, _, cx| {
                            list.set_status(text);
                            cx.notify();
                        });
                    }
                    Event::Changed => {
                        let pending = window
                            .update(cx, |list, _, cx| {
                                list.reload();
                                cx.notify();
                                list.pending()
                            })
                            .unwrap_or_default();
                        if force_draw {
                            let _ = cx.update_window(window.into(), |_, window, cx| {
                                window.draw(cx).clear();
                            });
                        }
                        shell.set_count(pending);
                        shell.log_rect(&format!("after set_count({pending})"));
                        if pending > notified {
                            shell::notify("my-ticket", &format!("확인할 것 {pending}개"));
                        }
                        notified = pending;
                    }
                    Event::Hotkey => {
                        let _ = cx.update(open_quick_entry);
                    }
                    Event::Probe => shell.log_rect("startup"),
                    Event::TrayClick => {
                        let _ = window.update(cx, |_, window, _| window.activate_window());
                    }
                }
            }
        })
        .detach();
    });
}

fn open_quick_entry(cx: &mut App) {
    let bounds = Bounds::centered(None, size(px(480.), px(68.)), cx);
    let result = cx.open_window(
        WindowOptions {
            window_bounds: Some(WindowBounds::Windowed(bounds)),
            kind: WindowKind::PopUp,
            is_resizable: false,
            is_minimizable: false,
            ..Default::default()
        },
        |_, cx| cx.new(ui::QuickEntry::new),
    );
    match result {
        Ok(_) => {
            eprintln!("[mt] quick entry window opened at={}", now_ms());
            cx.activate(true);
        }
        Err(err) => eprintln!("[mt] quick entry failed: {err}"),
    }
}
