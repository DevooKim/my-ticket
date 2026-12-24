//! The embedded runner (SPEC §12): the app starts `mt runner start` as a child,
//! starts it again when it dies, and ends it when the app quits. Terminals the
//! runner started live in the execution tool and stay when it ends.
//!
//! The launchd job `mt runner install` makes is the other way to run it; the
//! two must not run together, so a loaded job keeps the embedded one off.
//!
//! Every runner registered on this Mac runs (SPEC §8.4): `default`
//! (`runner.toml`) and each workspace runner (`runners/NAME.toml`), each
//! watched on its own, each kept off by its own launchd job.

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

    /// The registered workspace runners besides `default`, by name (the
    /// names `mt` accepts: lowercase letters, digits and `-`).
    pub fn workspaces(&self) -> Vec<String> {
        let mut names: Vec<String> = fs::read_dir(self.config.join("runners"))
            .into_iter()
            .flatten()
            .flatten()
            .filter_map(|entry| {
                let name = entry
                    .file_name()
                    .to_string_lossy()
                    .strip_suffix(".toml")?
                    .to_string();
                let valid = !name.is_empty()
                    && name != "default"
                    && name
                        .bytes()
                        .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-');
                (valid && entry.path().is_file()).then_some(name)
            })
            .collect();
        names.sort();
        names
    }
}

/// What the app starts: the `mt` binary, folders, PATH and the log file.
#[derive(Clone, Debug)]
pub struct Plan {
    /// The workspace runner; None for `default`.
    pub workspace: Option<String>,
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
    /// The same plan for a workspace runner: its own settings file, launchd
    /// label (§8.4 table), log and pid file.
    pub fn for_workspace(&self, name: &str) -> Plan {
        let beside = |path: &Path| {
            let stem = path.file_stem().unwrap_or_default().to_string_lossy();
            let ext = path
                .extension()
                .map(|e| format!(".{}", e.to_string_lossy()))
                .unwrap_or_default();
            path.with_file_name(format!("{stem}-{name}{ext}"))
        };
        Plan {
            workspace: Some(name.to_string()),
            log: beside(&self.log),
            pid_file: beside(&self.pid_file),
            launchd_label: format!("{}.{name}", self.launchd_label),
            ..self.clone()
        }
    }

    pub fn name(&self) -> &str {
        self.workspace.as_deref().unwrap_or("default")
    }

    pub fn config_file(&self) -> PathBuf {
        match &self.workspace {
            Some(name) => self
                .dirs
                .config
                .join("runners")
                .join(format!("{name}.toml")),
            None => self.dirs.config.join("runner.toml"),
        }
    }

    pub fn registered(&self) -> bool {
        self.config_file().is_file()
    }

    /// The child's command. Folders travel under mt's own names and XDG_* is
    /// dropped, as `mt runner install` does: the agents' tool reads XDG_* too
    /// and would find another set of its own files.
    pub fn command(&self, mt: &Path) -> Command {
        let mut cmd = Command::new(mt);
        cmd.args(["runner", "start"]);
        if let Some(name) = &self.workspace {
            cmd.args(["--workspace", name]);
        }
        cmd.env("PATH", &self.path)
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

/// Every registered runner, each under its own supervisor. Runners
/// registered while the app runs are picked up at the next look.
pub struct Fleet {
    stop: Arc<AtomicBool>,
    thread: Option<JoinHandle<()>>,
}

pub type Launchd = Arc<dyn Fn(&str) -> bool + Send + Sync>;
pub type Report = Arc<dyn Fn(&str, Status) + Send + Sync>;

impl Fleet {
    /// `plan` is the `default` runner's; `status` hears each runner by name.
    pub fn start(plan: Plan, launchd: Launchd, status: Report) -> Fleet {
        let stop = Arc::new(AtomicBool::new(false));
        let flag = stop.clone();
        let thread = thread::spawn(move || {
            let mut running: Vec<(String, Supervisor)> = Vec::new();
            while !flag.load(Ordering::SeqCst) {
                let names =
                    std::iter::once(None).chain(plan.dirs.workspaces().into_iter().map(Some));
                for name in names {
                    let plan = match &name {
                        Some(name) => plan.for_workspace(name),
                        None => plan.clone(),
                    };
                    if running.iter().any(|(n, _)| n == plan.name()) {
                        continue;
                    }
                    let (launchd, status, tag) =
                        (launchd.clone(), status.clone(), plan.name().to_string());
                    let supervisor = Supervisor::start(
                        plan.clone(),
                        move |label| launchd(label),
                        move |s| status(&tag, s),
                    );
                    running.push((plan.name().to_string(), supervisor));
                }
                sleep_unless(&flag, plan.recheck);
            }
            // Supervisors end their children as they drop, all at once.
            for (_, supervisor) in &running {
                supervisor.stop.store(true, Ordering::SeqCst);
            }
            drop(running);
        });
        Fleet {
            stop,
            thread: Some(thread),
        }
    }

    pub fn stop(&mut self) {
        self.stop.store(true, Ordering::SeqCst);
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}

impl Drop for Fleet {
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
        if !plan.registered() {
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
/// where tern, claude and gh are missing, so it asks the login shell once.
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
            workspace: None,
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

        let work = plan.for_workspace("work");
        assert_eq!(
            work.command(Path::new("/bin/mt"))
                .get_args()
                .collect::<Vec<_>>(),
            ["runner", "start", "--workspace", "work"]
        );
        assert_eq!(work.launchd_label, "my-ticket.runner.work");
        assert_eq!(work.config_file(), Path::new("/c/runners/work.toml"));
        assert_eq!(work.pid_file, Path::new("/pid-work"));
        assert_eq!(work.log, Path::new("/l-work"));
        assert_eq!(plan.config_file(), Path::new("/c/runner.toml"));
        assert!(is_our_runner("/x/mt runner start --workspace work"));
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
            workspace: None,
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
    fn every_registered_runner_runs_and_one_dying_leaves_the_rest() {
        let dir = temp_dir("fleet");
        let plan = fake_plan(
            &dir,
            "#!/bin/sh\necho \"$3 $4\" >> \"$MT_STATE_DIR.args\"\nexec sleep 30\n",
        );
        let runners = plan.dirs.config.join("runners");
        fs::create_dir_all(&runners).unwrap();
        fs::write(runners.join("work.toml"), "").unwrap();
        fs::write(runners.join("Bad_Name.toml"), "").unwrap();
        fs::write(runners.join("notes.txt"), "").unwrap();
        assert_eq!(plan.dirs.workspaces(), ["work"]);

        let statuses = Arc::new(Mutex::new(Vec::<(String, Status)>::new()));
        let log = statuses.clone();
        // launchd runs `home`'s job: that one stays off.
        let mut fleet = Fleet::start(
            plan.clone(),
            Arc::new(|label: &str| label == "test.none.home"),
            Arc::new(move |name: &str, s| log.lock().unwrap().push((name.into(), s))),
        );
        let pid_of = |name: &str| {
            let until = Instant::now() + Duration::from_secs(10);
            loop {
                let found = statuses
                    .lock()
                    .unwrap()
                    .iter()
                    .rev()
                    .find_map(|(n, s)| match s {
                        Status::Running { pid } if n == name => Some(*pid),
                        _ => None,
                    });
                if let Some(pid) = found {
                    return pid;
                }
                assert!(
                    Instant::now() < until,
                    "{name} not running: {:?}",
                    statuses.lock().unwrap()
                );
                thread::sleep(Duration::from_millis(50));
            }
        };
        let (default, work) = (pid_of("default"), pid_of("work"));
        assert!(dir.join("runner-work.pid").exists());

        // Registered while the app runs: picked up at the next look.
        fs::write(runners.join("late.toml"), "").unwrap();
        fs::write(runners.join("home.toml"), "").unwrap();
        let late = pid_of("late");
        let until = Instant::now() + Duration::from_secs(10);
        while !statuses
            .lock()
            .unwrap()
            .contains(&("home".into(), Status::Launchd))
        {
            assert!(Instant::now() < until, "home not left to launchd");
            thread::sleep(Duration::from_millis(50));
        }

        // One dies: it starts again, the others keep running.
        unsafe { libc::kill(work as libc::pid_t, libc::SIGKILL) };
        let until = Instant::now() + Duration::from_secs(10);
        while pid_of("work") == work {
            assert!(Instant::now() < until, "work not restarted");
            thread::sleep(Duration::from_millis(50));
        }
        assert!(alive(default) && alive(late));
        let second = pid_of("work");

        fleet.stop();
        for pid in [default, late, second] {
            assert!(!alive(pid), "every runner ends with the app");
        }
        let args = fs::read_to_string(dir.join("state.args")).unwrap();
        assert!(args.lines().any(|l| l == "--workspace work"), "{args}");
        assert!(
            args.lines().any(|l| l.trim().is_empty()),
            "default has no flag: {args}"
        );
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
