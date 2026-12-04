//! my-ticket for macOS (SPEC §12): inbox, issues and quick entry in GPUI, the
//! count in the menu bar, a global hotkey, notifications, and the runner.

mod app;
mod input;
mod platform;
mod quick;
mod shell;
mod theme;
mod ui;
mod widgets;

use std::cell::RefCell;
use std::path::{Path, PathBuf};
use std::rc::Rc;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use gpui::{
    actions, px, size, App, AppContext, Application, Bounds, KeyBinding, TitlebarOptions,
    WindowBounds, WindowHandle, WindowKind, WindowOptions,
};
use mtcore::runner::{self, Dirs, Fleet, Plan};
use mtcore::secrets::{Keychain, Memory, Secrets};
use mtcore::workspace::{Events, Hub};

use crate::app::{AppEvent, Model, Target};
use crate::quick::QuickEntry;
use crate::shell::Shell;
use crate::ui::Root;

actions!(my_ticket, [Quit, NewIssue]);

fn env(name: &str) -> Option<String> {
    std::env::var(name).ok().filter(|v| !v.is_empty())
}

/// `MT_MAC_DIR`, else ~/Library/Application Support/my-ticket-mac.
fn app_dir() -> PathBuf {
    env("MT_MAC_DIR").map(PathBuf::from).unwrap_or_else(|| {
        let home = env("HOME").unwrap_or_else(|| "/tmp".into());
        Path::new(&home).join("Library/Application Support/my-ticket-mac")
    })
}

fn main() {
    let dir = app_dir();
    if let Err(err) = std::fs::create_dir_all(&dir) {
        eprintln!("[mt] cannot create {}: {err}", dir.display());
        std::process::exit(1);
    }
    // A token given in the environment is used as is; the Keychain is not touched.
    // `MT_SECRETS=memory` keeps a test's sign-in out of the Keychain too.
    let secrets: Arc<dyn Secrets> =
        if env("MT_TOKEN").is_some() || env("MT_SECRETS").as_deref() == Some("memory") {
            Arc::new(Memory::default())
        } else {
            Arc::new(Keychain {
                service: "my-ticket".into(),
            })
        };
    let launchd_label = env("MT_LAUNCHD_LABEL").unwrap_or_else(|| runner::LAUNCHD_LABEL.into());
    let (tx, rx) = async_channel::unbounded::<AppEvent>();
    let sync_tx = tx.clone();
    let events: Events = Arc::new(move |id: &str, event| {
        let _ = sync_tx.send_blocking(AppEvent::Sync(id.to_string(), event));
    });
    let mut hub = match Hub::open(&dir, secrets, events) {
        Ok(hub) => hub,
        Err(err) => {
            eprintln!("[mt] open local db failed: {err}");
            std::process::exit(1);
        }
    };
    // `MT_SERVER`/`MT_TOKEN` (tests, development): that one workspace only.
    if let (Some(server), Some(token)) = (env("MT_SERVER"), env("MT_TOKEN")) {
        if let Err(err) = hub.only(&server, &token) {
            eprintln!("[mt] open workspace failed: {err}");
            std::process::exit(1);
        }
    }

    Application::new().run(move |cx: &mut App| {
        input::bind_keys(cx);
        ui::bind_keys(cx);
        quick::bind_keys(cx);
        cx.bind_keys([
            KeyBinding::new("cmd-q", Quit, None),
            KeyBinding::new("cmd-n", NewIssue, None),
        ]);
        cx.on_action(|_: &Quit, cx| cx.quit());

        let model = cx.new(|_| Model::new(hub, launchd_label.clone()));
        model.update(cx, |m, cx| m.start(cx));
        let main: Rc<RefCell<Option<WindowHandle<Root>>>> = Rc::new(RefCell::new(None));
        show_main(cx, &model, &main, None);
        {
            let model = model.clone();
            cx.on_action(move |_: &NewIssue, cx| open_quick(cx, &model));
        }
        let mut shell = Shell::new(tx.clone());
        shell.update(&model.read(cx).hub);
        force_draw(cx, &main);

        let fleet = start_runners(&dir, &launchd_label, tx.clone());
        {
            let (model, fleet) = (model.clone(), fleet.clone());
            cx.on_app_quit(move |cx| {
                // The runners end with the app; their terminals stay in the execution tool.
                if let Some(mut f) = fleet.lock().unwrap_or_else(|e| e.into_inner()).take() {
                    f.stop();
                }
                model.update(cx, |m, _| m.stop_sync());
                async {}
            })
            .detach();
        }

        debug_hooks(cx, &model, *main.borrow(), tx.clone());
        debug_workspaces(cx, &model, *main.borrow(), tx.clone());

        let events = tx.clone();
        cx.spawn(async move |cx| {
            // What each workspace has open now is not news (Notifier's first look).
            let _ = cx.update(|cx| {
                model.update(cx, |m, _| {
                    for w in m.hub.workspaces() {
                        m.hub.notes(&w.id);
                    }
                })
            });
            while let Ok(event) = rx.recv().await {
                let _ = cx.update(|cx| match event {
                    AppEvent::Sync(id, event) => {
                        let notes = model.update(cx, |m, cx| m.on_sync(&id, event, cx));
                        for note in notes {
                            shell::post(id.clone(), note, events.clone());
                        }
                        force_draw(cx, &main);
                    }
                    AppEvent::Runner(name, status) => {
                        if name == "default" {
                            eprintln!("[mt] runner {status:?}");
                        } else {
                            eprintln!("[mt] runner {name} {status:?}");
                        }
                        model.update(cx, |m, cx| m.set_runner(name, status, cx));
                    }
                    AppEvent::Hotkey => open_quick(cx, &model),
                    AppEvent::OpenInbox(item) => {
                        let notice = item.map(|(id, notice)| {
                            model.update(cx, |m, cx| m.select(&id, cx));
                            notice
                        });
                        show_main(cx, &model, &main, Some(Target::Inbox(notice)))
                    }
                    AppEvent::OpenIssue(id, issue) => {
                        model.update(cx, |m, cx| m.select(&id, cx));
                        show_main(cx, &model, &main, Some(Target::Issue(issue)))
                    }
                    AppEvent::Quit => cx.quit(),
                });
                // Names and colors change outside sync events too.
                let _ = cx.update(|cx| shell.update(&model.read(cx).hub));
            }
        })
        .detach();
    });
}

/// Brings the main window up, opening it again if it was closed.
fn show_main(
    cx: &mut App,
    model: &gpui::Entity<Model>,
    main: &Rc<RefCell<Option<WindowHandle<Root>>>>,
    target: Option<Target>,
) {
    let existing = *main.borrow();
    if let Some(handle) = existing {
        let shown = handle.update(cx, |root, window, cx| {
            if let Some(target) = target.clone() {
                root.show(target, cx);
            }
            window.activate_window();
        });
        if shown.is_ok() {
            cx.activate(true);
            return;
        }
    }
    let bounds = Bounds::centered(None, size(px(1180.), px(760.)), cx);
    let model = model.clone();
    let opened = cx.open_window(
        WindowOptions {
            window_bounds: Some(WindowBounds::Windowed(bounds)),
            titlebar: Some(TitlebarOptions {
                title: Some("my-ticket".into()),
                ..Default::default()
            }),
            window_min_size: Some(size(px(900.), px(520.))),
            ..Default::default()
        },
        move |window, cx| {
            cx.new(|cx| {
                let mut root = Root::new(model, window, cx);
                if let Some(target) = target {
                    root.show(target, cx);
                }
                root
            })
        },
    );
    match opened {
        Ok(handle) => {
            *main.borrow_mut() = Some(handle);
            cx.activate(true);
        }
        Err(err) => eprintln!("[mt] open main window failed: {err}"),
    }
}

/// The small window the global hotkey raises, over whatever app is in front.
/// The window is a non-activating panel, and macOS lets the input method
/// compose (Korean) only in the active app, so the app is activated too and
/// the app that was in front is remembered to get the focus back on close.
fn open_quick(cx: &mut App, model: &gpui::Entity<Model>) {
    if model.read(cx).needs_login() {
        return;
    }
    let previous = platform::Previous::frontmost();
    // Pressing the hotkey again brings the open one forward instead of a second window.
    let open = cx
        .windows()
        .into_iter()
        .find_map(|w| w.downcast::<QuickEntry>());
    if let Some(handle) = open {
        let raised = handle.update(cx, |quick, window, cx| {
            quick.raise(previous.clone(), window, cx);
        });
        if raised.is_ok() {
            cx.activate(true);
            return;
        }
    }
    let bounds = Bounds::centered(None, size(px(560.), px(320.)), cx);
    let model = model.clone();
    let result = cx.open_window(
        WindowOptions {
            window_bounds: Some(WindowBounds::Windowed(bounds)),
            titlebar: None,
            kind: WindowKind::PopUp,
            is_resizable: false,
            is_minimizable: false,
            focus: true,
            ..Default::default()
        },
        move |window, cx| cx.new(|cx| QuickEntry::new(model, previous, window, cx)),
    );
    match result {
        Ok(handle) => {
            cx.activate(true);
            // Activation lands on the next turn of the event loop; make the panel key after it.
            let _ = handle.update(cx, |_, window, _| window.activate_window());
            eprintln!("[mt] quick entry opened at={}", mtcore::time::now_ms());
        }
        Err(err) => eprintln!("[mt] quick entry failed: {err}"),
    }
}

/// Starts the embedded runners off the main thread: finding PATH can take a moment.
fn start_runners(
    dir: &Path,
    label: &str,
    tx: async_channel::Sender<AppEvent>,
) -> Arc<Mutex<Option<Fleet>>> {
    let slot = Arc::new(Mutex::new(None));
    if env("MT_NO_RUNNER").is_some() {
        return slot;
    }
    let (dir, label, filled) = (dir.to_path_buf(), label.to_string(), slot.clone());
    std::thread::spawn(move || {
        let home = PathBuf::from(env("HOME").unwrap_or_else(|| "/".into()));
        let dirs = Dirs::from_env(&env, &home);
        let exe = std::env::current_exe().ok();
        let inherited = env("PATH").unwrap_or_else(|| "/usr/bin:/bin".into());
        let in_bundle = exe
            .as_ref()
            .is_some_and(|e| e.to_string_lossy().contains(".app/Contents/MacOS/"));
        let path = if in_bundle {
            runner::login_path(
                &env("SHELL").unwrap_or_else(|| "/bin/zsh".into()),
                &inherited,
            )
        } else {
            inherited
        };
        let plan = Plan {
            workspace: None,
            mt: runner::find_mt(env("MT_BIN").as_deref(), exe.as_deref(), &path),
            dirs,
            path,
            log: dir.join("runner.log"),
            pid_file: dir.join("runner.pid"),
            launchd_label: label,
            recheck: Duration::from_secs(10),
        };
        eprintln!(
            "[mt] runner plan mt={:?} config={} state={} workspaces={:?}",
            plan.mt,
            plan.dirs.config.display(),
            plan.dirs.state.display(),
            plan.dirs.workspaces()
        );
        let mut slot = filled.lock().unwrap_or_else(|e| e.into_inner());
        *slot = Some(Fleet::start(
            plan,
            Arc::new(runner::launchd_loaded),
            Arc::new(move |name: &str, status| {
                let _ = tx.send_blocking(AppEvent::Runner(name.to_string(), status));
            }),
        ));
    });
    slot
}

/// With the display asleep macOS stops the frame clock and nothing is drawn;
/// `MT_DEBUG_DRAW` builds the frame (layout and paint) by hand so a locked
/// machine can still check that the screens render (MY-31).
fn force_draw(cx: &mut App, main: &Rc<RefCell<Option<WindowHandle<Root>>>>) {
    if env("MT_DEBUG_DRAW").is_none() {
        return;
    }
    let Some(handle) = *main.borrow() else {
        return;
    };
    // Every state with its own drawing code: the issue detail with each picker
    // open, the inbox with the rework field, then back to the inbox.
    for step in [Some(0), Some(1), Some(2), Some(3), None] {
        let _ = handle.update(cx, |root, _, cx| root.debug_state(step, cx));
        let _ = cx.update_window(handle.into(), |_, window, cx| {
            window.draw(cx).clear();
        });
    }
    eprintln!("[mt] drew main window at={}", mtcore::time::now_ms());
}

/// Test hooks, all off unless set:
/// - `MT_DEBUG_QUICK=<title>`: once synced, steps the app out of the front,
///   opens the quick entry as the hotkey does, logs whether the app is active
///   and the panel key, tries the editing keys, then feeds the title through
///   the window's input handler, one composed character at a time, and presses
///   Enter in the app (no system keys).
/// - `MT_DEBUG_KEYS=1` (with `MT_DEBUG_QUICK`): first presses the main
///   window's letter keys, in the list and then in the comment field, and logs
///   what each did.
/// - `MT_DEBUG_EXIT_SECS=<n>`: quits after n seconds, as Cmd+Q does.
/// - `MT_DEBUG_QUIT_FILE=<path>`: quits as Cmd+Q does once the file exists.
/// - `MT_DEBUG_SIGN_IN="<server> <token>[;<server> <token>…]"`: see `debug_workspaces`.
fn debug_hooks(
    cx: &mut App,
    model: &gpui::Entity<Model>,
    main: Option<WindowHandle<Root>>,
    tx: async_channel::Sender<AppEvent>,
) {
    if let Some(secs) = env("MT_DEBUG_EXIT_SECS").and_then(|v| v.parse::<u64>().ok()) {
        cx.spawn(async move |cx| {
            cx.background_executor()
                .timer(Duration::from_secs(secs))
                .await;
            let _ = cx.update(|cx| cx.quit());
        })
        .detach();
    }
    if let Some(path) = env("MT_DEBUG_QUIT_FILE") {
        cx.spawn(async move |cx| loop {
            cx.background_executor()
                .timer(Duration::from_millis(300))
                .await;
            if Path::new(&path).exists() {
                let _ = cx.update(|cx| cx.quit());
                return;
            }
        })
        .detach();
    }
    let Some(title) = env("MT_DEBUG_QUICK") else {
        return;
    };
    let model = model.clone();
    cx.spawn(async move |cx| {
        for _ in 0..100 {
            cx.background_executor()
                .timer(Duration::from_millis(100))
                .await;
            if cx.update(|cx| model.read(cx).online).unwrap_or(false) {
                break;
            }
        }
        if let Some(main) = main.filter(|_| env("MT_DEBUG_KEYS").is_some()) {
            let mut steps = Vec::new();
            for key in [
                "issues", "j", "j", "k", "s", "escape", "escape", "j", "comment", "c", "j",
                "escape", "j",
            ] {
                let pressed = cx
                    .update(|cx| debug_main_key(cx, main, key))
                    .unwrap_or_default();
                if pressed.is_empty() {
                    continue;
                }
                let state = cx
                    .update(|cx| {
                        main.update(cx, |root, window, cx| root.debug_keys_state(window, cx))
                    })
                    .ok()
                    .and_then(Result::ok)
                    .unwrap_or_default();
                steps.push(format!("{pressed}{state}"));
            }
            let quick = cx
                .update(|cx| {
                    cx.windows()
                        .iter()
                        .filter(|w| w.downcast::<QuickEntry>().is_some())
                        .count()
                })
                .unwrap_or_default();
            eprintln!(
                "[mt] main keys {} | quick windows={quick}",
                steps.join(", ")
            );
        }
        // As if another app were in front when the hotkey is pressed.
        let _ = cx.update(|_| platform::deactivate());
        cx.background_executor()
            .timer(Duration::from_millis(500))
            .await;
        eprintln!(
            "[mt] quick entry before active={} frontmost={:?} self={}",
            platform::is_active(),
            platform::frontmost_pid(),
            std::process::id()
        );
        let _ = tx.send(AppEvent::Hotkey).await;
        cx.background_executor()
            .timer(Duration::from_millis(800))
            .await;
        let _ = cx.update(|cx| {
            for window in cx.windows() {
                if let Some(handle) = window.downcast::<QuickEntry>() {
                    debug_keys(cx, handle);
                    let _ =
                        handle.update(cx, |quick, window, cx| quick.debug_type(&title, window, cx));
                }
            }
        });
        cx.background_executor()
            .timer(Duration::from_millis(800))
            .await;
        eprintln!(
            "[mt] quick entry after close active={} frontmost={:?}",
            platform::is_active(),
            platform::frontmost_pid()
        );
    })
    .detach();
}

/// Workspace test hooks (MY-104), with `MT_SECRETS=memory` so tokens stay
/// out of the Keychain:
/// - `MT_DEBUG_SIGN_IN="<server> <token>[;<server> <token>…]"`: fills the
///   sign-in screen and signs in, then for each next pair opens
///   "워크스페이스 추가" and signs in again.
/// - `MT_DEBUG_STEPS="<step>;<step>…"`: then runs these, each through the same
///   model calls as the screen, and logs the state after each: `select:<host>/<login>` (`-` for none),
///   `issue:<title>` (first project, backlog), `status:<title>:<status>`,
///   `quick:<n>:<title>` (quick entry, ⌘n, the title, Enter), `rename:<name>:<color>`,
///   `count:<n>` or `count:+<n>` (waits for the menu bar sum), `wait:<ms>`, `logout`,
///   `open:<title>` (an issue of another workspace, opened as a notification click does).
fn debug_workspaces(
    cx: &mut App,
    model: &gpui::Entity<Model>,
    main: Option<WindowHandle<Root>>,
    tx: async_channel::Sender<AppEvent>,
) {
    let sign_ins: Vec<(String, String)> = env("MT_DEBUG_SIGN_IN")
        .unwrap_or_default()
        .split(';')
        .filter_map(|pair| pair.trim().split_once(' '))
        .map(|(s, t)| (s.to_string(), t.to_string()))
        .collect();
    let steps: Vec<String> = env("MT_DEBUG_STEPS")
        .unwrap_or_default()
        .split(';')
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .collect();
    let (Some(main), false) = (main, sign_ins.is_empty() && steps.is_empty()) else {
        return;
    };
    let model = model.clone();
    cx.spawn(async move |cx| {
        let executor = cx.background_executor().clone();
        let pause = |ms: u64| executor.timer(Duration::from_millis(ms));
        for (n, (server, token)) in sign_ins.iter().enumerate() {
            if n > 0 {
                let _ = cx.update(|cx| model.update(cx, |m, cx| m.add_workspace(cx)));
                pause(200).await;
            }
            let _ = main.update(cx, |root, _, cx| root.debug_sign_in(server, token, cx));
            for _ in 0..100 {
                pause(100).await;
                if !cx.update(|cx| model.read(cx).signing_in).unwrap_or(false) {
                    break;
                }
            }
        }
        for step in steps {
            let (verb, rest) = step.split_once(':').unwrap_or((step.as_str(), ""));
            let ok = match verb {
                "wait" => {
                    pause(rest.parse().unwrap_or(500)).await;
                    true
                }
                "select" => {
                    let mut found = false;
                    for _ in 0..100 {
                        found = cx
                            .update(|cx| {
                                let (host, login) = rest.split_once('/').unwrap_or((rest, ""));
                                let id = model
                                    .read(cx)
                                    .hub
                                    .workspaces()
                                    .into_iter()
                                    .find(|w| {
                                        w.host() == host
                                            && match login {
                                                "" => true,
                                                "-" => w.login.is_none(),
                                                l => w.login.as_deref() == Some(l),
                                            }
                                    })
                                    .map(|w| w.id);
                                id.map(|id| model.update(cx, |m, cx| m.select(&id, cx)))
                                    .is_some()
                            })
                            .unwrap_or(false);
                        if found {
                            break;
                        }
                        pause(100).await;
                    }
                    found
                }
                "issue" => cx
                    .update(|cx| {
                        model.update(cx, |m, cx| {
                            let project = mtcore::view::projects(&m.rows)
                                .first()
                                .map(|p| mtcore::model::text(p, "id").to_string());
                            project
                                .and_then(|p| {
                                    mtcore::view::req::create_issue(rest, &p, "backlog", None)
                                })
                                .is_some_and(|r| m.request(r, cx))
                        })
                    })
                    .unwrap_or(false),
                "status" => cx
                    .update(|cx| {
                        model.update(cx, |m, cx| {
                            let Some((title, status)) = rest.rsplit_once(':') else {
                                return false;
                            };
                            let issue = mtcore::view::issue_list(&m.rows)
                                .into_iter()
                                .find(|i| mtcore::model::text(i, "title") == title)
                                .map(|i| mtcore::model::text(&i, "id").to_string());
                            issue.is_some_and(|id| {
                                m.request(mtcore::view::req::set_status(&id, status), cx)
                            })
                        })
                    })
                    .unwrap_or(false),
                "rename" => cx
                    .update(|cx| {
                        model.update(cx, |m, cx| {
                            let (label, color) = rest.split_once(':').unwrap_or((rest, ""));
                            m.current_id()
                                .map(|id| m.rename(&id, label, color, cx))
                                .is_some()
                        })
                    })
                    .unwrap_or(false),
                "open" => {
                    let found = cx
                        .update(|cx| {
                            let m = model.read(cx);
                            let current = m.current_id();
                            m.hub.sessions().iter().find_map(|s| {
                                if Some(&s.workspace.id) == current.as_ref() {
                                    return None;
                                }
                                let rows = s.engine.lock().view();
                                mtcore::view::issue_list(&rows)
                                    .into_iter()
                                    .find(|i| mtcore::model::text(i, "title") == rest)
                                    .map(|i| {
                                        (
                                            s.workspace.id.clone(),
                                            mtcore::model::text(&i, "id").to_string(),
                                        )
                                    })
                            })
                        })
                        .ok()
                        .flatten();
                    match found {
                        Some((ws, issue)) => {
                            let _ = tx.send(AppEvent::OpenIssue(ws, issue)).await;
                            pause(800).await;
                            let shown = cx
                                .update(|cx| main.update(cx, |root, _, cx| root.debug_view(cx)))
                                .ok()
                                .and_then(Result::ok)
                                .unwrap_or_default();
                            eprintln!("[mt] opened {shown}");
                            true
                        }
                        None => false,
                    }
                }
                "logout" => cx
                    .update(|cx| model.update(cx, |m, cx| m.sign_out(cx)))
                    .is_ok(),
                "count" => {
                    // `+n`: n more than when the step starts.
                    let now = cx.update(|cx| model.read(cx).hub.tray().len()).unwrap_or(0);
                    let want: usize = match rest.strip_prefix('+') {
                        Some(more) => now + more.parse().unwrap_or(0),
                        None => rest.parse().unwrap_or(0),
                    };
                    let mut reached = false;
                    for _ in 0..600 {
                        reached = cx
                            .update(|cx| model.read(cx).hub.tray().len() == want)
                            .unwrap_or(false);
                        if reached {
                            break;
                        }
                        pause(100).await;
                    }
                    reached
                }
                "quick" => {
                    let (key, title) = rest.split_once(':').unwrap_or(("1", rest));
                    let _ = cx.update(|cx| open_quick(cx, &model));
                    pause(500).await;
                    cx.update(|cx| {
                        let Some(handle) = cx
                            .windows()
                            .into_iter()
                            .find_map(|w| w.downcast::<QuickEntry>())
                        else {
                            return false;
                        };
                        if let Ok(keystroke) = gpui::Keystroke::parse(&format!("cmd-{key}")) {
                            let _ = cx.update_window(handle.into(), |_, window, cx| {
                                window.draw(cx).clear();
                                window.dispatch_keystroke(keystroke, cx)
                            });
                        }
                        let chosen = handle
                            .update(cx, |quick, _, _| quick.debug_workspace())
                            .ok()
                            .flatten();
                        let chosen = chosen.and_then(|id| {
                            model.read(cx).hub.workspace(&id).map(|w| {
                                format!("{}/{}", w.host(), w.login.as_deref().unwrap_or("-"))
                            })
                        });
                        eprintln!("[mt] quick entry chose {}", chosen.unwrap_or_default());
                        handle
                            .update(cx, |quick, window, cx| quick.debug_type(title, window, cx))
                            .is_ok()
                    })
                    .unwrap_or(false)
                }
                _ => false,
            };
            let _ = cx.update(|cx| {
                let m = model.read(cx);
                eprintln!(
                    "[mt] step {step} ok={ok} current={} workspaces={} count={} pending={}",
                    m.current()
                        .map(|w| format!("{}/{}", w.host(), w.login.as_deref().unwrap_or("-")))
                        .unwrap_or_default(),
                    m.hub.sessions().len(),
                    m.hub.tray().len(),
                    m.pending
                );
            });
        }
        eprintln!("[mt] steps done");
    })
    .detach();
}

/// Logs the quick entry's state, then runs editing keys through the keymap
/// (outside the panel's own update: a key may notify it) and logs the title
/// after each one.
fn debug_keys(cx: &mut App, handle: WindowHandle<QuickEntry>) {
    let state = handle.update(cx, |quick, window, cx| quick.debug_state(window, cx));
    eprintln!("[mt] quick entry shown {}", state.unwrap_or_default());
    let Ok(title) = handle.update(cx, |quick, _, _| quick.debug_title()) else {
        return;
    };
    title.update(cx, |input, cx| input.set_text("목록 이미지", cx));
    let mut keys = Vec::new();
    for key in [
        "alt-backspace",
        "cmd-z",
        "alt-left",
        "cmd-backspace",
        "cmd-z",
        "ctrl-e",
        "alt-shift-left",
        "backspace",
    ] {
        if let Ok(keystroke) = gpui::Keystroke::parse(key) {
            let _ = cx.update_window(handle.into(), |_, window, cx| {
                window.dispatch_keystroke(keystroke, cx)
            });
        }
        keys.push(format!("{key}={:?}", title.read(cx).text()));
    }
    eprintln!("[mt] quick entry keys {}", keys.join(" "));
}

/// Presses one key in the main window (drawn first, so a focused field has
/// its input handler) and returns the window's state after it. Each key is
/// its own update, as a real key press is, so the events it emits are handled
/// before the next one.
fn debug_main_key(cx: &mut App, handle: WindowHandle<Root>, key: &str) -> String {
    match key {
        "issues" => {
            let _ = handle.update(cx, |root, window, cx| root.debug_show_issues(window, cx));
            return String::new();
        }
        "comment" => {
            let _ = handle.update(cx, |root, window, cx| root.debug_focus_comment(window, cx));
            return String::new();
        }
        _ => {}
    }
    let _ = cx.update_window(handle.into(), |_, window, cx| {
        window.draw(cx).clear();
        if let Ok(keystroke) = gpui::Keystroke::parse(key) {
            window.dispatch_keystroke(keystroke, cx);
        }
    });
    format!("{key}: ")
}
