//! Menu bar item, global hotkey and system notifications.
//! GPUI 0.2.2 has none of these, so they come from crates that talk to AppKit/Carbon.

use global_hotkey::hotkey::{Code, HotKey, Modifiers};
use global_hotkey::{GlobalHotKeyEvent, GlobalHotKeyManager, HotKeyState};
use tray_icon::{Icon, TrayIcon, TrayIconBuilder, TrayIconEvent};

use crate::Event;

/// Both handles must stay alive on the main thread or the OS drops them.
pub struct Shell {
    tray: Option<TrayIcon>,
    _hotkeys: Option<GlobalHotKeyManager>,
}

impl Shell {
    /// Call on the main thread after AppKit has started (inside GPUI's run closure).
    pub fn new(tx: async_channel::Sender<Event>, initial_count: i64) -> Self {
        let hotkeys = register_hotkey(tx.clone());
        let tray = build_tray(tx, initial_count);
        Self {
            tray,
            _hotkeys: hotkeys,
        }
    }

    pub fn set_count(&self, count: i64) {
        if let Some(tray) = &self.tray {
            tray.set_title(Some(count.to_string()));
        }
    }

    /// Reads the status item's on-screen frame back from AppKit (proof it exists).
    pub fn log_rect(&self, label: &str) {
        match self.tray.as_ref().map(|t| t.rect()) {
            Some(Some(rect)) => eprintln!(
                "[mt] tray rect {label}: x={} y={} w={} h={}",
                rect.position.x, rect.position.y, rect.size.width, rect.size.height
            ),
            _ => eprintln!("[mt] tray rect {label}: unavailable"),
        }
    }
}

fn register_hotkey(tx: async_channel::Sender<Event>) -> Option<GlobalHotKeyManager> {
    let manager = match GlobalHotKeyManager::new() {
        Ok(manager) => manager,
        Err(err) => {
            eprintln!("[mt] hotkey manager failed: {err}");
            return None;
        }
    };
    // Rare chord so the spike does not steal a key the user already uses.
    let hotkey = HotKey::new(
        Some(Modifiers::CONTROL | Modifiers::ALT | Modifiers::META),
        Code::KeyJ,
    );
    match manager.register(hotkey) {
        Ok(()) => eprintln!("[mt] hotkey registered ctrl+opt+cmd+J id={}", hotkey.id()),
        Err(err) => {
            eprintln!("[mt] hotkey register failed: {err}");
            return None;
        }
    }
    GlobalHotKeyEvent::set_event_handler(Some(move |event: GlobalHotKeyEvent| {
        if event.state == HotKeyState::Pressed {
            eprintln!("[mt] hotkey pressed at={}", crate::now_ms());
            let _ = tx.try_send(Event::Hotkey);
        }
    }));
    Some(manager)
}

fn build_tray(tx: async_channel::Sender<Event>, count: i64) -> Option<TrayIcon> {
    // 18x18 filled dot; template mode lets macOS tint it for light/dark bars.
    let size = 18u32;
    let mut rgba = Vec::with_capacity((size * size * 4) as usize);
    for y in 0..size {
        for x in 0..size {
            let (dx, dy) = (x as f32 - 8.5, y as f32 - 8.5);
            let alpha = if dx * dx + dy * dy <= 7.0 * 7.0 {
                255
            } else {
                0
            };
            rgba.extend_from_slice(&[0, 0, 0, alpha]);
        }
    }
    let icon = Icon::from_rgba(rgba, size, size).ok()?;
    TrayIconEvent::set_event_handler(Some(move |event: TrayIconEvent| {
        if matches!(event, TrayIconEvent::Click { .. }) {
            let _ = tx.try_send(Event::TrayClick);
        }
    }));
    match TrayIconBuilder::new()
        .with_icon_templated(icon)
        .with_title(count.to_string())
        .with_tooltip("my-ticket")
        .build()
    {
        Ok(tray) => {
            eprintln!("[mt] tray icon created title={count}");
            Some(tray)
        }
        Err(err) => {
            eprintln!("[mt] tray icon failed: {err}");
            None
        }
    }
}

/// Posts a system notification off the main thread; the crate can block on AppKit.
/// Needs the bundle id of the app that owns the notification. A bare binary has none,
/// and borrowing another app's id changes that app's notification settings, so without
/// `MT_NOTIFY_BUNDLE` (set by the packaged .app) nothing is sent.
pub fn notify(title: &str, body: &str) {
    let Ok(bundle) = std::env::var("MT_NOTIFY_BUNDLE") else {
        eprintln!("[mt] notification skipped: MT_NOTIFY_BUNDLE is not set");
        return;
    };
    let (title, body) = (title.to_string(), body.to_string());
    std::thread::spawn(move || {
        // Without this the crate looks the app up through AppleScript, which can block on a dialog.
        if let Err(err) = mac_notification_sys::set_application(&bundle) {
            eprintln!("[mt] notification set_application failed: {err}");
        }
        match mac_notification_sys::send_notification(&title, None, &body, None) {
            Ok(response) => eprintln!("[mt] notification sent: {response:?}"),
            Err(err) => eprintln!("[mt] notification failed: {err}"),
        }
    });
}
