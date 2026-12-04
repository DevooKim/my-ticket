//! Sync against a real server. Skipped unless MT_TEST_SERVER is set; run them
//! with `python3 mac/scripts/server_test.py`, which starts a throwaway server.

use std::sync::mpsc;
use std::time::{Duration, Instant};

use mtcore::api::Client;
use mtcore::engine::{Engine, Shared};
use mtcore::model::{text, uuid7, Pending};
use mtcore::sync::{self, SyncEvent};
use mtcore::view;
use serde_json::{json, Value};

struct Env {
    server: String,
    token: String,
    cookie: String,
    project: String,
}

fn env() -> Option<Env> {
    let get = |k: &str| std::env::var(k).ok().filter(|v| !v.is_empty());
    Some(Env {
        server: get("MT_TEST_SERVER")?,
        token: get("MT_TEST_TOKEN")?,
        cookie: get("MT_TEST_COOKIE")?,
        project: get("MT_TEST_PROJECT")?,
    })
}

macro_rules! need_server {
    () => {
        match env() {
            Some(env) => env,
            None => {
                eprintln!("skipped: MT_TEST_SERVER is not set");
                return;
            }
        }
    };
}

fn temp_db(name: &str) -> std::path::PathBuf {
    std::env::temp_dir().join(format!("mt-mac-it-{name}-{}.db", uuid7()))
}

/// Another device (the phone's web app): its own session, the same request endpoint.
fn phone(env: &Env, name: &str, args: Value) -> Value {
    ureq::post(&format!("{}/api/mutations", env.server))
        .set("Cookie", &env.cookie)
        .send_json(json!({"mutations": [{"id": uuid7(), "name": name, "args": args}]}))
        .expect("phone request")
        .into_json::<Value>()
        .expect("json")["results"][0]
        .clone()
}

fn server_rows(env: &Env) -> Value {
    Client::new(&env.server, &env.token)
        .bootstrap()
        .expect("bootstrap")
        .1
}

fn find<'a>(rows: &'a Value, table: &str, id: &str) -> Option<&'a Value> {
    rows[table].as_array()?.iter().find(|r| r["id"] == id)
}

fn wait_until(what: &str, limit: Duration, mut done: impl FnMut() -> bool) -> Duration {
    let start = Instant::now();
    while start.elapsed() < limit {
        if done() {
            return start.elapsed();
        }
        std::thread::sleep(Duration::from_millis(10));
    }
    panic!("timed out: {what}");
}

fn start(env: &Env, engine: &Shared) -> (sync::Sync, mpsc::Receiver<SyncEvent>) {
    let (tx, rx) = mpsc::channel();
    let sync = sync::start(
        Client::new(&env.server, &env.token),
        engine.clone(),
        move |e| {
            let _ = tx.send(e);
        },
    );
    (sync, rx)
}

fn wait_event(rx: &mpsc::Receiver<SyncEvent>, want: impl Fn(&SyncEvent) -> bool) -> SyncEvent {
    let until = Instant::now() + Duration::from_secs(10);
    while let Some(left) = until.checked_duration_since(Instant::now()) {
        match rx.recv_timeout(left) {
            Ok(e) if want(&e) => return e,
            Ok(_) => {}
            Err(_) => break,
        }
    }
    panic!("event not received");
}

#[test]
fn creates_and_sees_other_devices_changes() {
    let env = need_server!();
    let path = temp_db("live");
    let engine = Shared::new(Engine::open(&path).unwrap());
    let (sync, rx) = start(&env, &engine);
    wait_event(&rx, |e| *e == SyncEvent::Online(true));
    assert!(engine.lock().ready(), "bootstrapped before going online");

    // Created on the Mac: shown at once without a number, numbered once the server has it.
    let (name, args) =
        view::req::create_issue("목록 이미지 늦게 뜸", &env.project, "backlog", None).unwrap();
    let id = args["id"].as_str().unwrap().to_string();
    engine.lock().request(name, args).unwrap();
    sync.flush();
    let shown = engine.lock().view().get("issues", &id).cloned().unwrap();
    assert_eq!(shown["number"], Value::Null);
    wait_until("numbered", Duration::from_secs(5), || {
        engine
            .lock()
            .view()
            .get("issues", &id)
            .is_some_and(|i| i["number"].is_i64())
    });
    wait_until("outbox empty", Duration::from_secs(5), || {
        engine.lock().pending() == 0
    });
    assert_eq!(
        find(&server_rows(&env), "issues", &id).unwrap()["title"],
        "목록 이미지 늦게 뜸"
    );

    // Changed on the phone: reaches the Mac's rows within a second (SPEC §7).
    let mut worst = Duration::ZERO;
    for n in 0..5 {
        let title = format!("알림 시간 설정 {n}");
        let result = phone(
            &env,
            "issue.update",
            json!({"id": id, "patch": {"title": title}}),
        );
        assert_eq!(result["ok"], true);
        let took = wait_until("phone change", Duration::from_secs(3), || {
            engine
                .lock()
                .view()
                .get("issues", &id)
                .is_some_and(|i| text(i, "title") == title)
        });
        worst = worst.max(took);
    }
    eprintln!("phone to Mac rows, worst of 5: {worst:?}");
    assert!(worst < Duration::from_secs(1));
    drop(sync);
    let _ = std::fs::remove_file(path);
}

#[test]
fn queues_offline_and_sends_after_restart() {
    let env = need_server!();
    let path = temp_db("offline");
    {
        // A device that synced once, then went offline: nothing is sent.
        let mut engine = Engine::open(&path).unwrap();
        let (seq, rows) = Client::new(&env.server, &env.token).bootstrap().unwrap();
        engine.bootstrap(seq, &rows).unwrap();
    }
    let issue;
    let comment;
    {
        let mut engine = Engine::open(&path).unwrap();
        let (name, args) =
            view::req::create_issue("오프라인 등록", &env.project, "todo", None).unwrap();
        issue = args["id"].as_str().unwrap().to_string();
        engine.request(name, args).unwrap();
        let (name, args) = view::req::comment(&issue, "비행기 안에서 씀").unwrap();
        comment = args["id"].as_str().unwrap().to_string();
        engine.request(name, args).unwrap();
        let (name, args) = view::req::set_status(&issue, "in_progress");
        engine.request(name, args).unwrap();
        assert_eq!(engine.pending(), 3);
        assert_eq!(
            engine.view().get("issues", &issue).unwrap()["status"],
            "in_progress"
        );
        assert!(
            find(&server_rows(&env), "issues", &issue).is_none(),
            "not sent while offline"
        );
    }
    // The app starts again with the network back: the outbox goes first.
    let engine = Shared::new(Engine::open(&path).unwrap());
    assert_eq!(engine.lock().pending(), 3);
    let (sync, _rx) = start(&env, &engine);
    wait_until("sent", Duration::from_secs(10), || {
        engine.lock().pending() == 0
    });
    let rows = server_rows(&env);
    assert_eq!(
        find(&rows, "issues", &issue).unwrap()["status"],
        "in_progress"
    );
    assert_eq!(
        find(&rows, "comments", &comment).unwrap()["body"],
        "비행기 안에서 씀"
    );
    drop(sync);
    let _ = std::fs::remove_file(path);
}

#[test]
fn a_refused_request_rolls_back_with_a_reason() {
    let env = need_server!();
    let path = temp_db("reject");
    let engine = Shared::new(Engine::open(&path).unwrap());
    let (sync, rx) = start(&env, &engine);
    wait_event(&rx, |e| *e == SyncEvent::Online(true));
    let (name, args) =
        view::req::create_issue("승인할 것 없음", &env.project, "backlog", None).unwrap();
    let id = args["id"].as_str().unwrap().to_string();
    engine.lock().request(name, args).unwrap();
    let (name, args) = view::req::approve(&id);
    engine.lock().request(name, args).unwrap();
    sync.flush();
    let SyncEvent::Rejected(reasons) = wait_event(&rx, |e| matches!(e, SyncEvent::Rejected(_)))
    else {
        unreachable!()
    };
    assert_eq!(reasons, ["실행이 없습니다"]);
    wait_until("outbox empty", Duration::from_secs(5), || {
        engine.lock().pending() == 0
    });
    drop(sync);
    let _ = std::fs::remove_file(path);
}

#[test]
fn the_same_request_twice_applies_once() {
    let env = need_server!();
    let client = Client::new(&env.server, &env.token);
    let (_, args) = view::req::create_issue("두 번 보냄", &env.project, "backlog", None).unwrap();
    let issue = args["id"].as_str().unwrap().to_string();
    let create = Pending {
        id: uuid7(),
        name: "issue.create".into(),
        args,
        at: String::new(),
    };
    let (_, args) = view::req::comment(&issue, "한 번만").unwrap();
    let comment = Pending {
        id: uuid7(),
        name: "comment.create".into(),
        args,
        at: String::new(),
    };
    let first = client.mutate(&[create.clone(), comment.clone()]).unwrap();
    let again = client.mutate(&[create, comment]).unwrap();
    assert_eq!(first, again, "the stored result comes back");
    let rows = server_rows(&env);
    let comments = rows["comments"]
        .as_array()
        .unwrap()
        .iter()
        .filter(|c| c["issue_id"] == issue.as_str())
        .count();
    assert_eq!(comments, 1);
}

#[test]
fn a_bad_token_is_reported() {
    let env = need_server!();
    let path = temp_db("unauthorized");
    let engine = Shared::new(Engine::open(&path).unwrap());
    let (tx, rx) = mpsc::channel();
    let _sync = sync::start(
        Client::new(&env.server, "not-a-token"),
        engine.clone(),
        move |e| {
            let _ = tx.send(e);
        },
    );
    wait_event(&rx, |e| *e == SyncEvent::Unauthorized);
    assert!(!engine.lock().ready());
    let _ = std::fs::remove_file(path);
}

#[test]
fn a_deleted_project_leaves_the_mac() {
    let env = need_server!();
    let path = temp_db("resync");
    let engine = Shared::new(Engine::open(&path).unwrap());
    let (sync, rx) = start(&env, &engine);
    wait_event(&rx, |e| *e == SyncEvent::Online(true));

    // A project of its own, so the other tests keep theirs.
    let key: String = uuid7()
        .bytes()
        .filter(u8::is_ascii_hexdigit)
        .rev()
        .take(4)
        .map(|b| (b'A' + b % 26) as char)
        .collect();
    let (project, issue) = (uuid7(), uuid7());
    let made = phone(
        &env,
        "project.create",
        json!({"id": project, "name": "지울 프로젝트", "key": key, "color": "blue"}),
    );
    assert_eq!(made["ok"], true, "{made}");
    let made = phone(
        &env,
        "issue.create",
        json!({"id": issue, "project_id": project, "title": "지울 이슈"}),
    );
    assert_eq!(made["ok"], true, "{made}");
    wait_until("the issue reaches the Mac", Duration::from_secs(3), || {
        engine.lock().view().get("issues", &issue).is_some()
    });

    // Deleting it changes what the account sees: the Mac starts over and the rows are gone (SPEC §7.7).
    let deleted = phone(&env, "project.delete", json!({"id": project}));
    assert_eq!(deleted["ok"], true, "{deleted}");
    wait_until("the project leaves the Mac", Duration::from_secs(5), || {
        let view = engine.lock().view();
        view.get("projects", &project).is_none() && view.get("issues", &issue).is_none()
    });
    assert!(engine.lock().ready());
    drop(sync);
    let _ = std::fs::remove_file(path);
}

/// The finish steps a phone sets reach the Mac's run settings row (SPEC §6.4
/// 0.4.0): approve, no finish, and an old device's finish mode as it reads now.
#[test]
fn run_settings_reach_the_mac_as_finish_steps() {
    let env = need_server!();
    let path = temp_db("steps");
    let engine = Shared::new(Engine::open(&path).unwrap());
    let (sync, rx) = start(&env, &engine);
    wait_event(&rx, |e| *e == SyncEvent::Online(true));
    let row = |engine: &Shared| {
        engine
            .lock()
            .view()
            .live("run_settings")
            .find(|r| text(r, "project_id") == env.project)
            .cloned()
    };
    for (patch, approve, deploy) in [
        (
            json!({"approve": false, "deploy_cmd": "make deploy"}),
            false,
            Value::from("make deploy"),
        ),
        (json!({"finish": "review"}), true, Value::Null),
    ] {
        let result = phone(
            &env,
            "run_setting.set",
            json!({"project_id": env.project, "patch": patch}),
        );
        assert_eq!(result["ok"], true, "{result}");
        wait_until("run settings on the Mac", Duration::from_secs(5), || {
            row(&engine).is_some_and(|r| r["approve"] == approve && r["deploy_cmd"] == deploy)
        });
        assert!(row(&engine).unwrap().get("finish").is_none());
    }
    drop(sync);
    let _ = std::fs::remove_file(path);
}

struct Workspaces {
    a: Env,
    /// Another account on the first server.
    b: (String, String, String),
    /// Another server.
    two: (String, String, String),
}

fn workspaces_env() -> Option<Workspaces> {
    let get = |k: &str| std::env::var(k).ok().filter(|v| !v.is_empty());
    Some(Workspaces {
        a: env()?,
        b: (
            get("MT_TEST_TOKEN_B")?,
            get("MT_TEST_COOKIE_B")?,
            get("MT_TEST_PROJECT_B")?,
        ),
        two: (
            get("MT_TEST_SERVER2")?,
            get("MT_TEST_TOKEN2")?,
            get("MT_TEST_PROJECT2")?,
        ),
    })
}

fn call_as(server: &str, cookie: &str, method: &str, path: &str) -> Value {
    ureq::request(method, &format!("{server}{path}"))
        .set("Cookie", cookie)
        .call()
        .expect("call")
        .into_json::<Value>()
        .unwrap_or(Value::Null)
}

/// Three workspaces on one Mac (MY-104): two accounts on one server and one on
/// another. Each syncs on its own; what one creates never shows in the others;
/// a token refused for one leaves the other two syncing.
#[test]
fn workspaces_sync_apart_and_one_refused_token_stops_only_itself() {
    use mtcore::secrets::{Memory, Secrets};
    use mtcore::workspace::{Events, Hub, SignedIn};
    use std::sync::{Arc, Mutex};

    let Some(w) = workspaces_env() else {
        eprintln!("skipped: the workspace servers are not set");
        return;
    };
    let dir = std::env::temp_dir().join(format!("mt-mac-it-ws-{}", uuid7()));
    std::fs::create_dir_all(&dir).unwrap();
    let secrets: Arc<dyn Secrets> = Arc::new(Memory::default());
    let seen: Arc<Mutex<Vec<(String, SyncEvent)>>> = Arc::default();
    let log = seen.clone();
    let events: Events = Arc::new(move |id: &str, e| log.lock().unwrap().push((id.into(), e)));
    let mut hub = Hub::open(&dir, secrets.clone(), events).unwrap();

    let sign_in = |hub: &mut Hub, server: &str, token: &str| {
        let me = Client::new(server, token).me().expect("me");
        match hub.sign_in(server, token, &me).unwrap() {
            SignedIn::Added(id) => id,
            other => panic!("{other:?}"),
        }
    };
    let a = sign_in(&mut hub, &w.a.server, &w.a.token);
    let b = sign_in(&mut hub, &w.a.server, &w.b.0);
    let two = sign_in(&mut hub, &w.two.0, &w.two.1);
    let secret = |id: &str| hub.workspace(id).unwrap().secret.clone();
    assert_ne!(secret(&a), secret(&b), "one Keychain item per account");
    assert_eq!(
        secrets.get(&secret(&b)).unwrap().as_deref(),
        Some(w.b.0.as_str())
    );

    let engine = |hub: &Hub, id: &str| hub.session(id).unwrap().engine.clone();
    for id in [&a, &b, &two] {
        let e = engine(&hub, id);
        wait_until("bootstrapped", Duration::from_secs(10), || e.lock().ready());
    }
    // An issue in each workspace's own project.
    let mut made = Vec::new();
    for (id, project, title) in [
        (&a, &w.a.project, "업무 서버 첫 계정"),
        (&b, &w.b.2, "업무 서버 둘째 계정"),
        (&two, &w.two.2, "다른 서버"),
    ] {
        let (name, args) = view::req::create_issue(title, project, "backlog", None).unwrap();
        let issue = args["id"].as_str().unwrap().to_string();
        engine(&hub, id).lock().request(name, args).unwrap();
        hub.session(id).unwrap().flush();
        made.push((id.clone(), issue));
    }
    for (id, issue) in &made {
        let e = engine(&hub, id);
        wait_until("numbered", Duration::from_secs(10), || {
            e.lock()
                .view()
                .get("issues", issue)
                .is_some_and(|i| i["number"].is_i64())
        });
        // Changing its status goes to its own server too.
        let (name, args) = view::req::set_status(issue, "todo");
        e.lock().request(name, args).unwrap();
        hub.session(id).unwrap().flush();
        wait_until("sent", Duration::from_secs(10), || e.lock().pending() == 0);
    }
    // Never mixed: no workspace sees another's issue, on the device or on its server.
    for (id, _) in &made {
        let rows = engine(&hub, id).lock().view();
        for (other, issue) in &made {
            assert_eq!(
                rows.get("issues", issue).is_some(),
                other == id,
                "{id} sees {issue}"
            );
        }
    }
    assert!(find(&server_rows(&w.a), "issues", &made[1].1).is_none());
    assert!(find(&server_rows(&w.a), "issues", &made[2].1).is_none());

    // The second account's token is taken away: only that workspace stops.
    let tokens = call_as(&w.a.server, &w.b.1, "GET", "/api/tokens");
    for t in tokens.as_array().into_iter().flatten() {
        let id = text(t, "id");
        let _ = ureq::delete(&format!("{}/api/tokens/{id}", w.a.server))
            .set("Cookie", &w.b.1)
            .call();
    }
    let reached = |id: &str, want: &SyncEvent| {
        seen.lock()
            .unwrap()
            .iter()
            .any(|(i, e)| i == id && e == want)
    };
    // The open connection notices at its next request; make one.
    let (name, args) = view::req::set_status(&made[1].1, "backlog");
    engine(&hub, &b).lock().request(name, args).unwrap();
    hub.session(&b).unwrap().flush();
    wait_until("refused", Duration::from_secs(20), || {
        reached(&b, &SyncEvent::Unauthorized)
    });
    hub.on_event(&b, &SyncEvent::Unauthorized);
    assert!(hub.session(&b).unwrap().expired);
    assert!(
        engine(&hub, &b)
            .lock()
            .view()
            .get("issues", &made[1].1)
            .is_some(),
        "data kept"
    );

    // The others still sync: a change on their servers reaches them.
    for (id, env_server, cookie, issue) in [(
        &a,
        w.a.server.clone(),
        w.a.cookie.clone(),
        made[0].1.clone(),
    )] {
        let result = ureq::post(&format!("{env_server}/api/mutations"))
            .set("Cookie", &cookie)
            .send_json(json!({"mutations": [{"id": uuid7(), "name": "issue.update", "args": {"id": issue, "patch": {"title": "여전히 동기화"}}}]}))
            .unwrap()
            .into_json::<Value>()
            .unwrap();
        assert_eq!(result["results"][0]["ok"], true);
        let e = engine(&hub, id);
        wait_until("still syncing", Duration::from_secs(5), || {
            e.lock()
                .view()
                .get("issues", &issue)
                .is_some_and(|i| text(i, "title") == "여전히 동기화")
        });
    }
    assert!(!hub.session(&a).unwrap().expired && !hub.session(&two).unwrap().expired);
    let e = engine(&hub, &two);
    let (name, args) = view::req::set_status(&made[2].1, "in_progress");
    e.lock().request(name, args).unwrap();
    hub.session(&two).unwrap().flush();
    wait_until(
        "the other server still takes requests",
        Duration::from_secs(10),
        || e.lock().pending() == 0,
    );

    // The request it could not send keeps it from being signed out.
    assert_eq!(engine(&hub, &b).lock().pending(), 1);
    assert!(hub.sign_out(&b).is_err());
    hub.stop_all();
    drop(hub);
    let _ = std::fs::remove_dir_all(&dir);
}
