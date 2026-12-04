//! Menu bar item, global hotkey and system notifications. GPUI 0.2.2 has none
//! of these, so they come from crates that talk to AppKit and Carbon (MY-31).

use std::sync::Arc;

use global_hotkey::hotkey::{Code, HotKey, Modifiers};
use global_hotkey::{GlobalHotKeyEvent, GlobalHotKeyManager, HotKeyState};
use mtcore::model::text;
use mtcore::notify::Note;
use mtcore::view::kind_label;
use mtcore::workspace::{Hub, TrayItem};
use tray_icon::menu::{IconMenuItem, Menu, MenuEvent, MenuItem, PredefinedMenuItem};
use tray_icon::{Icon, TrayIcon, TrayIconBuilder};

use crate::app::AppEvent;

/// The bundle id `make mac-app` writes into Info.plist. Notifications are only
/// posted from inside that bundle: a bare binary would borrow another app's
/// id (MY-31 did, and the Terminal's permission request was left behind).
pub const BUNDLE_ID: &str = "local.my-ticket.mac";

const MENU_ITEMS: usize = 10;

/// Both handles must stay alive on the main thread or the OS drops them.
pub struct Shell {
    tray: Option<TrayIcon>,
    _hotkeys: Option<GlobalHotKeyManager>,
    shown: Vec<String>,
}

impl Shell {
    /// Call on the main thread after AppKit has started (inside GPUI's run closure).
    pub fn new(events: async_channel::Sender<AppEvent>) -> Self {
        let hotkeys = register_hotkey(events.clone());
        let tray = build_tray(events);
        Self {
            tray,
            _hotkeys: hotkeys,
            shown: vec!["-".into()],
        }
    }

    /// The count beside the icon, the sum over every signed-in workspace, and
    /// the inbox list under it (SPEC §12). With two workspaces or more an item
    /// carries its workspace's color and name.
    pub fn update(&mut self, hub: &Hub) {
        let Some(tray) = &self.tray else {
            return;
        };
        let items = hub.tray();
        let several = hub.sessions().len() > 1;
        let lines: Vec<String> = items
            .iter()
            .take(MENU_ITEMS)
            .map(|t| format!("{} {}", t.color, item_label(t, several)))
            .chain(std::iter::once(items.len().to_string()))
            .collect();
        if lines == self.shown {
            return;
        }
        self.shown = lines;
        eprintln!("[mt] menu bar count={}", items.len());
        tray.set_title(if items.is_empty() {
            None
        } else {
            Some(items.len().to_string())
        });
        tray.set_menu(Some(Box::new(inbox_menu(&items, several))));
    }
}

fn item_label(t: &TrayItem, several: bool) -> String {
    let item = &t.item;
    let line = format!(
        "{} · {}  {}",
        kind_label(item.kind()),
        item.key,
        text(&item.issue, "title")
    );
    if several {
        format!("{} · {line}", t.title)
    } else {
        line
    }
}

/// A 12px dot in the workspace's color for the menu row.
fn dot(color: &str) -> Option<tray_icon::menu::Icon> {
    let rgb = crate::theme::workspace_color(color);
    let (r, g, b) = ((rgb >> 16) as u8, (rgb >> 8) as u8, rgb as u8);
    let size = 12u32;
    let mut rgba = Vec::with_capacity((size * size * 4) as usize);
    for y in 0..size {
        for x in 0..size {
            let (dx, dy) = (x as f32 - 5.5, y as f32 - 5.5);
            let alpha = if (dx * dx + dy * dy).sqrt() <= 4.0 {
                255
            } else {
                0
            };
            rgba.extend_from_slice(&[r, g, b, alpha]);
        }
    }
    tray_icon::menu::Icon::from_rgba(rgba, size, size).ok()
}

fn inbox_menu(items: &[TrayItem], several: bool) -> Menu {
    let menu = Menu::new();
    if items.is_empty() {
        let _ = menu.append(&MenuItem::new("확인할 것이 없습니다", false, None));
    }
    for t in items.iter().take(MENU_ITEMS) {
        let id = format!("notice:{}:{}", t.workspace, t.item.id());
        let label = truncate(&item_label(t, several), 60);
        let _ = if several {
            menu.append(&IconMenuItem::with_id(id, label, true, dot(&t.color), None))
        } else {
            menu.append(&MenuItem::with_id(id, label, true, None))
        };
    }
    let _ = menu.append(&PredefinedMenuItem::separator());
    let _ = menu.append(&MenuItem::with_id("open", "확인함", true, None));
    let _ = menu.append(&MenuItem::with_id("quit", "my-ticket 종료", true, None));
    menu
}

fn truncate(text: &str, max: usize) -> String {
    let chars: Vec<char> = text.chars().collect();
    if chars.len() <= max {
        text.to_string()
    } else {
        chars[..max - 1].iter().collect::<String>() + "…"
    }
}

fn register_hotkey(events: async_channel::Sender<AppEvent>) -> Option<GlobalHotKeyManager> {
    let manager = GlobalHotKeyManager::new()
        .map_err(|err| eprintln!("[mt] hotkey manager failed: {err}"))
        .ok()?;
    // ⌃⌥⌘J: a chord no common app uses, so it does not take a key away.
    let hotkey = HotKey::new(
        Some(Modifiers::CONTROL | Modifiers::ALT | Modifiers::META),
        Code::KeyJ,
    );
    if let Err(err) = manager.register(hotkey) {
        eprintln!("[mt] hotkey register failed: {err}");
        return None;
    }
    eprintln!("[mt] hotkey registered ctrl+opt+cmd+J");
    GlobalHotKeyEvent::set_event_handler(Some(move |event: GlobalHotKeyEvent| {
        if event.state == HotKeyState::Pressed {
            let _ = events.try_send(AppEvent::Hotkey);
        }
    }));
    Some(manager)
}

fn build_tray(events: async_channel::Sender<AppEvent>) -> Option<TrayIcon> {
    // An 18px ring; template mode lets macOS tint it for light and dark bars.
    let size = 18u32;
    let mut rgba = Vec::with_capacity((size * size * 4) as usize);
    for y in 0..size {
        for x in 0..size {
            let (dx, dy) = (x as f32 - 8.5, y as f32 - 8.5);
            let d = (dx * dx + dy * dy).sqrt();
            let alpha = if (4.5..=7.5).contains(&d) || d <= 2.0 {
                255
            } else {
                0
            };
            rgba.extend_from_slice(&[0, 0, 0, alpha]);
        }
    }
    let icon = Icon::from_rgba(rgba, size, size).ok()?;
    let handler: tray_icon::menu::MenuEventHandler = Arc::new(move |event: MenuEvent| {
        let id = event.id.0.as_str();
        let message = match id {
            "open" => AppEvent::OpenInbox(None),
            "quit" => AppEvent::Quit,
            _ => match id.strip_prefix("notice:").and_then(|n| n.split_once(':')) {
                Some((workspace, notice)) => {
                    AppEvent::OpenInbox(Some((workspace.to_string(), notice.to_string())))
                }
                None => return,
            },
        };
        let _ = events.try_send(message);
    });
    MenuEvent::set_event_handler(Some(handler));
    match TrayIconBuilder::new()
        .with_icon_templated(icon)
        .with_tooltip("my-ticket")
        .with_menu(Box::new(inbox_menu(&[], false)))
        .with_menu_on_left_click(true)
        .build()
    {
        Ok(tray) => Some(tray),
        Err(err) => {
            eprintln!("[mt] tray icon failed: {err}");
            None
        }
    }
}

/// The running app's bundle id, from Info.plist. None for a bare binary.
pub fn bundle_id() -> Option<String> {
    use objc2_foundation::NSBundle;
    let bundle = NSBundle::mainBundle();
    bundle.bundleIdentifier().map(|id| id.to_string())
}

/// Whether this process may post notifications: only the packaged app with
/// its own bundle id, and never when `MT_NO_NOTIFY` is set (tests).
pub fn can_notify() -> bool {
    std::env::var_os("MT_NO_NOTIFY").is_none() && bundle_id().as_deref() == Some(BUNDLE_ID)
}

/// Posts one notification; a click opens its issue in its workspace (SPEC §11).
pub fn post(workspace: String, note: Note, events: async_channel::Sender<AppEvent>) {
    if !can_notify() {
        eprintln!(
            "[mt] notification not posted outside the app bundle: {} workspace={workspace} issue={}",
            note.title, note.issue_id
        );
        return;
    }
    // The crate blocks until the notification is clicked or dismissed.
    std::thread::spawn(move || {
        // Without this the crate looks the app up through AppleScript, which can block
        // on a dialog. It may be set once per process; later calls only report that.
        static SET: std::sync::OnceLock<bool> = std::sync::OnceLock::new();
        let set = *SET.get_or_init(|| match mac_notification_sys::set_application(BUNDLE_ID) {
            Ok(()) => true,
            Err(err) => {
                eprintln!("[mt] notification set_application failed: {err}");
                false
            }
        });
        if !set {
            return;
        }
        let response = mac_notification_sys::Notification::new()
            .title(&note.title)
            .message(&note.body)
            .wait_for_click(true)
            .send();
        match response {
            Ok(mac_notification_sys::NotificationResponse::Click) => {
                let _ = events.send_blocking(AppEvent::OpenIssue(workspace, note.issue_id));
            }
            Ok(_) => {}
            Err(err) => eprintln!("[mt] notification failed: {err}"),
        }
    });
}
