//! The embedded runner (SPEC §12): the app starts `mt runner start` as a child,
//! starts it again when it dies, and ends it when the app quits. Terminals the
//! runner started live in the execution tool and stay when it ends.
//!
//! The launchd job `mt runner install` makes is the other way to run it; the
//! two must not run together, so a loaded job keeps the embedded one off.

use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

pub const LAUNCHD_LABEL: &str = "my-ticket.runner";

#[derive(Clone, Debug, PartialEq)]
pub enum Status {
    /// The child is running.
    Running {
        pid: u32,
    },
    /// A launchd job with the runner's label is loaded; the app leaves it alone.
    Launchd,
    /// No runner.toml: `mt runner register` has not been run.
    NotRegistered,
    /// No `mt` binary was found.
    NoBinary,
    /// The child exited; it starts again after the wait.
    Waiting {
        exit: String,
        retry_in: Duration,
    },
    Stopped,
}

/// Where the runner reads its settings and keeps its state, the same rules as `mt` (dirs.go).
#[derive(Clone, Debug, PartialEq)]
pub struct Dirs {
    pub config: PathBuf,
    pub state: PathBuf,
}

impl Dirs {
    pub fn from_env(get: &dyn Fn(&str) -> Option<String>, home: &Path) -> Dirs {
        let pick = |own: &str, xdg: &str, fallback: &str| -> PathBuf {
            if let Some(dir) = get(own).filter(|d| Path::new(d).is_absolute()) {
                return PathBuf::from(dir);
            }
            if let Some(dir) = get(xdg).filter(|d| Path::new(d).is_absolute()) {
                return Path::new(&dir).join("my-ticket");
            }
            home.join(fallback).join("my-ticket")
        };
        Dirs {
            config: pick("MT_CONFIG_DIR", "XDG_CONFIG_HOME", ".config"),
            state: pick("MT_STATE_DIR", "XDG_STATE_HOME", ".local/state"),
        }
    }

    pub fn registered(&self) -> bool {
        self.config.join("runner.toml").is_file()
    }
}

/// What the app starts: the `mt` binary, folders, PATH and the log file.
#[derive(Clone, Debug)]
pub struct Plan {
    pub mt: Option<PathBuf>,
    pub dirs: Dirs,
    pub path: String,
    pub log: PathBuf,
    pub pid_file: PathBuf,
    pub launchd_label: String,
    /// How often launchd and runner.toml are looked at again.
    pub recheck: Duration,
}

impl Plan {
    /// The child's command. Folders travel under mt's own names and XDG_* is
    /// dropped, as `mt runner install` does: hc reads XDG_* too and would find
    /// another Herdr core.
    pub fn command(&self, mt: &Path) -> Command {
        let mut cmd = Command::new(mt);
        cmd.args(["runner", "start"])
            .env("PATH", &self.path)
            .env("MT_CONFIG_DIR", &self.dirs.config)
            .env("MT_STATE_DIR", &self.dirs.state)
            .env_remove("XDG_CONFIG_HOME")
            .env_remove("XDG_STATE_HOME")
            .stdin(Stdio::null());
        cmd
    }
}

/// Finds `mt`: `MT_BIN`, next to the app's binary (inside the .app), then PATH.
/// System folders are skipped: macOS ships an unrelated `/usr/bin/mt` (tape control).
pub fn find_mt(env_bin: Option<&str>, exe: Option<&Path>, path: &str) -> Option<PathBuf> {
    if let Some(bin) = env_bin.map(PathBuf::from).filter(|p| p.is_file()) {
        return Some(bin);
    }
    if let Some(sibling) = exe.and_then(Path::parent).map(|d| d.join("mt")) {
        if sibling.is_file() {
            return Some(sibling);
        }
    }
    path.split(':')
        .filter(|d| !d.is_empty() && !matches!(*d, "/usr/bin" | "/bin" | "/usr/sbin" | "/sbin"))
        .map(|d| Path::new(d).join("mt"))
        .find(|p| p.is_file())
}

/// A process the app started earlier and could not end (the app crashed).
pub fn is_our_runner(command_line: &str) -> bool {
    let mut words = command_line.split_whitespace();
    let program = words.next().unwrap_or("");
    (program == "mt" || program.ends_with("/mt"))
        && words.next() == Some("runner")
        && words.next() == Some("start")
}

/// Whether launchd has the runner job loaded. Read only: `launchctl print`.
pub fn launchd_loaded(label: &str) -> bool {
    let target = format!("gui/{}/{label}", unsafe { libc::getuid() });
    Command::new("launchctl")
        .args(["print", &target])
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .status()
        .is_ok_and(|s| s.success())
}

/// Wait before starting again: doubles up to a minute, back to 1s after a long run.
pub fn next_wait(previous: Duration, ran: Duration) -> Duration {
    if ran >= Duration::from_secs(60) {
        Duration::from_secs(1)
    } else {
        (previous * 2).clamp(Duration::from_secs(1), Duration::from_secs(60))
    }
}

pub struct Supervisor {
    stop: Arc<AtomicBool>,
    thread: Option<JoinHandle<()>>,
}

impl Supervisor {
    /// Starts watching. `status` is called from the supervisor thread.
    pub fn start(
        plan: Plan,
        launchd: impl Fn(&str) -> bool + Send + 'static,
        status: impl Fn(Status) + Send + 'static,
    ) -> Supervisor {
        let stop = Arc::new(AtomicBool::new(false));
        let flag = stop.clone();
        let thread = thread::spawn(move || supervise(plan, &flag, &launchd, &status));
        Supervisor {
            stop,
            thread: Some(thread),
        }
    }

    /// Ends the child (SIGTERM, then SIGKILL after 5s) and waits for it.
    pub fn stop(&mut self) {
        self.stop.store(true, Ordering::SeqCst);
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}

impl Drop for Supervisor {
    fn drop(&mut self) {
        self.stop();
    }
}

fn sleep_unless(stop: &AtomicBool, total: Duration) {
    let until = Instant::now() + total;
    while !stop.load(Ordering::SeqCst) && Instant::now() < until {
        thread::sleep(Duration::from_millis(100));
    }
}

fn supervise(
    plan: Plan,
    stop: &AtomicBool,
    launchd: &dyn Fn(&str) -> bool,
    status: &dyn Fn(Status),
) {
    end_leftover(&plan.pid_file);
    let mut wait = Duration::from_secs(1);
    let mut last = None;
    let mut report = |s: Status| {
        if last.as_ref() != Some(&s) {
            status(s.clone());
            last = Some(s);
        }
    };
    while !stop.load(Ordering::SeqCst) {
        if launchd(&plan.launchd_label) {
            report(Status::Launchd);
            sleep_unless(stop, plan.recheck);
            continue;
        }
        let Some(mt) = plan.mt.as_deref() else {
            report(Status::NoBinary);
            sleep_unless(stop, plan.recheck);
            continue;
        };
        if !plan.dirs.registered() {
            report(Status::NotRegistered);
            sleep_unless(stop, plan.recheck);
            continue;
        }
        let started = Instant::now();
        let exit = match spawn(&plan, mt) {
            Ok(mut child) => {
                report(Status::Running { pid: child.id() });
                let exit = watch(&mut child, stop, launchd, &plan);
                let _ = fs::remove_file(&plan.pid_file);
                match exit {
                    // Ended on purpose: the app quits, or launchd took over.
                    None => continue,
                    Some(exit) => exit,
                }
            }
            Err(err) => err.to_string(),
        };
        wait = next_wait(wait, started.elapsed());
        report(Status::Waiting {
            exit,
            retry_in: wait,
        });
        sleep_unless(stop, wait);
    }
    report(Status::Stopped);
}

fn spawn(plan: &Plan, mt: &Path) -> std::io::Result<Child> {
    if let Some(dir) = plan.log.parent() {
        fs::create_dir_all(dir)?;
    }
    let mut log = fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(&plan.log)?;
    let _ = writeln!(log, "--- {} start", crate::time::now_iso());
    let child = plan
        .command(mt)
        .stdout(log.try_clone()?)
        .stderr(log)
        .spawn()?;
    let _ = fs::write(&plan.pid_file, child.id().to_string());
    Ok(child)
}

/// Waits for the child to exit (its status), or ends it when the app quits or
/// a launchd job appears (None).
fn watch(
    child: &mut Child,
    stop: &AtomicBool,
    launchd: &dyn Fn(&str) -> bool,
    plan: &Plan,
) -> Option<String> {
    let mut checked = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(status)) => return Some(status.to_string()),
            Ok(None) => {}
            Err(err) => return Some(err.to_string()),
        }
        if stop.load(Ordering::SeqCst)
            || (checked.elapsed() > plan.recheck && {
                checked = Instant::now();
                launchd(&plan.launchd_label)
            })
        {
            terminate(child);
            return None;
        }
        thread::sleep(Duration::from_millis(200));
    }
}

fn terminate(child: &mut Child) {
    let pid = child.id() as libc::pid_t;
    unsafe {
        libc::kill(pid, libc::SIGTERM);
    }
    let until = Instant::now() + Duration::from_secs(5);
    while Instant::now() < until {
        if let Ok(Some(_)) = child.try_wait() {
            return;
        }
        thread::sleep(Duration::from_millis(100));
    }
    let _ = child.kill();
    let _ = child.wait();
}

/// Ends a runner the app started before and left behind (the app was killed).
fn end_leftover(pid_file: &Path) {
    end_leftover_with(pid_file, &|pid| {
        Command::new("ps")
            .args(["-o", "command=", "-p", &pid.to_string()])
            .output()
            .map(|o| String::from_utf8_lossy(&o.stdout).trim().to_string())
            .unwrap_or_default()
    });
}

fn end_leftover_with(pid_file: &Path, command_of: &dyn Fn(libc::pid_t) -> String) {
    let Some(pid) = fs::read_to_string(pid_file)
        .ok()
        .and_then(|s| s.trim().parse::<libc::pid_t>().ok())
    else {
        return;
    };
    let _ = fs::remove_file(pid_file);
    if is_our_runner(&command_of(pid)) {
        eprintln!("[mt] ending leftover runner pid={pid}");
        unsafe {
            libc::kill(pid, libc::SIGTERM);
        }
    }
}

/// PATH for the child. An app opened from Finder gets launchd's short PATH,
/// where hc, claude and gh are missing, so it asks the login shell once.
pub fn login_path(shell: &str, fallback: &str) -> String {
    const MARK: &str = "__MT_PATH__";
    let child = Command::new(shell)
        .args(["-ilc", &format!("printf '{MARK}%s{MARK}' \"$PATH\"")])
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn();
    let Ok(mut child) = child else {
        return fallback.to_string();
    };
    let until = Instant::now() + Duration::from_secs(5);
    loop {
        match child.try_wait() {
            Ok(Some(_)) => break,
            Ok(None) if Instant::now() < until => thread::sleep(Duration::from_millis(50)),
            _ => {
                let _ = child.kill();
                let _ = child.wait();
                return fallback.to_string();
            }
        }
    }
    let mut out = String::new();
    if let Some(mut stdout) = child.stdout.take() {
        let _ = std::io::Read::read_to_string(&mut stdout, &mut out);
    }
    out.split(MARK)
        .nth(1)
        .filter(|p| !p.is_empty())
        .unwrap_or(fallback)
        .to_string()
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;
    use std::sync::Mutex;

    fn temp_dir(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!("mt-runner-{name}-{}", crate::model::uuid7()));
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    #[test]
    fn dirs_follow_mt_rules() {
        let home = Path::new("/h");
        let env = |pairs: &'static [(&'static str, &'static str)]| {
            move |k: &str| {
                pairs
                    .iter()
                    .find(|(n, _)| *n == k)
                    .map(|(_, v)| v.to_string())
            }
        };
        assert_eq!(
            Dirs::from_env(&env(&[]), home),
            Dirs {
                config: "/h/.config/my-ticket".into(),
                state: "/h/.local/state/my-ticket".into()
            }
        );
        assert_eq!(
            Dirs::from_env(
                &env(&[
                    ("XDG_CONFIG_HOME", "/x"),
                    ("MT_STATE_DIR", "/s"),
                    ("XDG_STATE_HOME", "relative")
                ]),
                home
            ),
            Dirs {
                config: "/x/my-ticket".into(),
                state: "/s".into()
            }
        );
    }

    #[test]
    fn child_gets_mt_folders_and_no_xdg() {
        let plan = Plan {
            mt: None,
            dirs: Dirs {
                config: "/c".into(),
                state: "/s".into(),
            },
            path: "/p".into(),
            log: "/l".into(),
            pid_file: "/pid".into(),
            launchd_label: LAUNCHD_LABEL.into(),
            recheck: Duration::from_secs(10),
        };
        let cmd = plan.command(Path::new("/bin/mt"));
        let envs: Vec<(String, Option<String>)> = cmd
            .get_envs()
            .map(|(k, v)| {
                (
                    k.to_string_lossy().into(),
                    v.map(|v| v.to_string_lossy().into()),
                )
            })
            .collect();
        for want in [
            ("PATH".to_string(), Some("/p".to_string())),
            ("MT_CONFIG_DIR".into(), Some("/c".into())),
            ("MT_STATE_DIR".into(), Some("/s".into())),
            ("XDG_CONFIG_HOME".into(), None),
            ("XDG_STATE_HOME".into(), None),
        ] {
            assert!(envs.contains(&want), "{want:?} in {envs:?}");
        }
        assert_eq!(cmd.get_args().collect::<Vec<_>>(), ["runner", "start"]);
    }

    #[test]
    fn finds_mt_but_not_the_tape_tool() {
        let dir = temp_dir("find");
        let bin = dir.join("mt");
        fs::write(&bin, "").unwrap();
        assert_eq!(find_mt(None, None, "/usr/bin:/bin"), None);
        assert_eq!(
            find_mt(None, None, &format!("/usr/bin:{}", dir.display())),
            Some(bin.clone())
        );
        assert_eq!(
            find_mt(None, Some(&dir.join("my-ticket-mac")), "/usr/bin"),
            Some(bin.clone())
        );
        assert_eq!(find_mt(Some(bin.to_str().unwrap()), None, ""), Some(bin));
        assert!(is_our_runner("/opt/x/mt runner start"));
        assert!(is_our_runner("mt runner start"));
        assert!(!is_our_runner("/usr/bin/mt status"));
        assert!(!is_our_runner("/x/mt runner status"));
        let _ = fs::remove_dir_all(dir);
    }

    #[test]
    fn waits_grow_and_reset() {
        let s = Duration::from_secs;
        assert_eq!(next_wait(s(1), s(2)), s(2));
        assert_eq!(next_wait(s(40), s(2)), s(60));
        assert_eq!(next_wait(s(60), s(120)), s(1));
    }

    fn fake_plan(dir: &Path, script: &str) -> Plan {
        let mt = dir.join("mt");
        fs::write(&mt, script).unwrap();
        fs::set_permissions(&mt, fs::Permissions::from_mode(0o755)).unwrap();
        let config = dir.join("config");
        fs::create_dir_all(&config).unwrap();
        fs::write(config.join("runner.toml"), "").unwrap();
        Plan {
            mt: Some(mt),
            dirs: Dirs {
                config,
                state: dir.join("state"),
            },
            path: "/usr/bin:/bin".into(),
            log: dir.join("runner.log"),
            pid_file: dir.join("runner.pid"),
            launchd_label: "test.none".into(),
            recheck: Duration::from_millis(200),
        }
    }

    fn wait_for(statuses: &Mutex<Vec<Status>>, what: impl Fn(&Status) -> bool) -> Status {
        let until = Instant::now() + Duration::from_secs(10);
        while Instant::now() < until {
            if let Some(s) = statuses.lock().unwrap().iter().rev().find(|s| what(s)) {
                return s.clone();
            }
            thread::sleep(Duration::from_millis(50));
        }
        panic!("status not reached: {:?}", statuses.lock().unwrap());
    }

    fn alive(pid: u32) -> bool {
        unsafe { libc::kill(pid as libc::pid_t, 0) == 0 }
    }

    #[test]
    fn restarts_a_dead_child_and_ends_it_on_stop() {
        let dir = temp_dir("supervise");
        // A stand-in for `mt runner start` that records its environment and sleeps.
        let plan = fake_plan(
            &dir,
            "#!/bin/sh\necho \"$MT_CONFIG_DIR $1 $2\" >> \"$MT_STATE_DIR.args\"\nexec sleep 30\n",
        );
        let statuses = Arc::new(Mutex::new(Vec::new()));
        let log = statuses.clone();
        let mut sup = Supervisor::start(
            plan.clone(),
            |_| false,
            move |s| log.lock().unwrap().push(s),
        );

        let Status::Running { pid } = wait_for(&statuses, |s| matches!(s, Status::Running { .. }))
        else {
            unreachable!()
        };
        assert!(alive(pid));
        assert_eq!(fs::read_to_string(&plan.pid_file).unwrap(), pid.to_string());
        unsafe { libc::kill(pid as libc::pid_t, libc::SIGKILL) };
        wait_for(&statuses, |s| matches!(s, Status::Waiting { .. }));
        let Status::Running { pid: second } = wait_for(
            &statuses,
            |s| matches!(s, Status::Running { pid: p } if *p != pid),
        ) else {
            unreachable!()
        };

        sup.stop();
        assert!(!alive(second), "the child ends with the app");
        assert_eq!(statuses.lock().unwrap().last(), Some(&Status::Stopped));
        assert!(!plan.pid_file.exists());
        let args = fs::read_to_string(dir.join("state.args")).unwrap();
        assert_eq!(
            args.lines().next().unwrap(),
            format!("{} runner start", plan.dirs.config.display())
        );
        let _ = fs::remove_dir_all(dir);
    }

    #[test]
    fn a_launchd_job_keeps_the_embedded_runner_off() {
        let dir = temp_dir("launchd");
        let plan = fake_plan(&dir, "#!/bin/sh\nexec sleep 30\n");
        let loaded = Arc::new(AtomicBool::new(true));
        let statuses = Arc::new(Mutex::new(Vec::new()));
        let (flag, log) = (loaded.clone(), statuses.clone());
        let mut sup = Supervisor::start(
            plan.clone(),
            move |_| flag.load(Ordering::SeqCst),
            move |s| log.lock().unwrap().push(s),
        );
        wait_for(&statuses, |s| *s == Status::Launchd);
        assert!(!plan.pid_file.exists(), "nothing started");

        // The job is turned off: the app's runner starts. It is turned on again: it ends.
        loaded.store(false, Ordering::SeqCst);
        let Status::Running { pid } = wait_for(&statuses, |s| matches!(s, Status::Running { .. }))
        else {
            unreachable!()
        };
        loaded.store(true, Ordering::SeqCst);
        let until = Instant::now() + Duration::from_secs(10);
        while alive(pid) && Instant::now() < until {
            thread::sleep(Duration::from_millis(50));
        }
        assert!(!alive(pid), "never two runners");
        let until = Instant::now() + Duration::from_secs(5);
        while statuses.lock().unwrap().last() != Some(&Status::Launchd) && Instant::now() < until {
            thread::sleep(Duration::from_millis(50));
        }
        assert_eq!(statuses.lock().unwrap().last(), Some(&Status::Launchd));
        assert!(!statuses
            .lock()
            .unwrap()
            .iter()
            .any(|s| matches!(s, Status::Waiting { .. })));
        sup.stop();

        // Not registered: nothing starts either.
        fs::remove_file(plan.dirs.config.join("runner.toml")).unwrap();
        let statuses = Arc::new(Mutex::new(Vec::new()));
        let log = statuses.clone();
        let mut sup = Supervisor::start(
            plan.clone(),
            |_| false,
            move |s| log.lock().unwrap().push(s),
        );
        wait_for(&statuses, |s| *s == Status::NotRegistered);
        sup.stop();
        let _ = fs::remove_dir_all(dir);
    }

    #[test]
    fn a_leftover_runner_is_ended_on_start() {
        let dir = temp_dir("leftover");
        let pid_file = dir.join("runner.pid");
        for (command, ended) in [
            ("/opt/x/mt runner start", true),
            ("/usr/bin/vim notes", false),
        ] {
            let mut old = Command::new("/bin/sleep").arg("30").spawn().unwrap();
            fs::write(&pid_file, old.id().to_string()).unwrap();
            end_leftover_with(&pid_file, &|_| command.to_string());
            thread::sleep(Duration::from_millis(200));
            assert_eq!(matches!(old.try_wait(), Ok(Some(_))), ended, "{command}");
            assert!(!pid_file.exists());
            let _ = old.kill();
            let _ = old.wait();
        }
        let _ = fs::remove_dir_all(dir);
    }
}
