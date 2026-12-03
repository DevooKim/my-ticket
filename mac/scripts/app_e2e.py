#!/usr/bin/env python3
"""Drives the built Mac app against a throwaway server and runner.

Checks the ticket's conditions that can run without a person at the screen:
an issue thrown from another device runs on the embedded runner and the menu
bar count goes up; quitting ends the runner; starting again catches up; the
hotkey's quick entry creates an issue; a loaded launchd job keeps the
embedded runner off. Everything lives in a temporary folder: the runner uses
MT_CONFIG_DIR/MT_STATE_DIR and tool=fake, the Keychain is not used (MT_TOKEN),
and no notification is posted (MT_NO_NOTIFY).

    make build && (cd mac && cargo build) && python3 mac/scripts/app_e2e.py
"""

import json
import os
import plistlib
import re
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from server_test import ROOT, SERVER, call, setup, start_server  # noqa: E402

BOT = "01938240-6c00-7000-8000-000000000002"  # claude-opus, seeded by the server
APP = os.path.join(ROOT, "mac", "target", "debug", "my-ticket-mac")
MT = os.path.join(ROOT, "bin", "mt")


def uuid7():
    ms = int(time.time() * 1000)
    rand = os.urandom(10).hex()
    return f"{ms:012x}"[:8] + "-" + f"{ms:012x}"[8:] + "-7" + rand[:3] + "-" + "89ab"[int(rand[3], 16) & 3] + rand[4:7] + "-" + rand[7:19]


def wait(what, check, limit=20):
    start = time.time()
    while time.time() - start < limit:
        value = check()
        if value:
            return value, time.time() - start
        time.sleep(0.1)
    raise SystemExit(f"timed out: {what}")


def phone(cookie, name, args):
    _, result = call("POST", "/api/mutations", {"mutations": [{"id": uuid7(), "name": name, "args": args}]}, cookie=cookie)
    assert result["results"][0]["ok"], result
    return result["results"][0]


def rows(cookie):
    return call("GET", "/api/sync/bootstrap", cookie=cookie)[1]["rows"]


def log_has(path, pattern):
    with open(path) as f:
        return re.search(pattern, f.read())


def launch(tmp, name, env, extra=None):
    log = os.path.join(tmp, f"{name}.log")
    proc = subprocess.Popen([APP], env=dict(env, **(extra or {})), stdout=open(log, "w"), stderr=subprocess.STDOUT)
    return proc, log


def quit_app(tmp, proc):
    quit_file = os.path.join(tmp, "quit")
    open(quit_file, "w").close()
    try:
        proc.wait(20)
    finally:
        os.remove(quit_file)


def screen_locked():
    """macOS lets no app come forward while the login window is in front."""
    out = subprocess.run(["ioreg", "-n", "Root", "-d1", "-a"], capture_output=True).stdout
    root = plistlib.loads(out)
    return bool((root[0] if isinstance(root, list) else root).get("IOConsoleLocked"))


def alive(pid):
    try:
        os.kill(pid, 0)
        return True
    except ProcessLookupError:
        return False


def main():
    tmp = tempfile.mkdtemp(prefix="mt-mac-e2e-")
    server = None
    apps = []
    report = []
    try:
        server, cookie = start_server(tmp)
        token, project, _ = setup(cookie)
        dirs = {k: os.path.join(tmp, v) for k, v in
                [("MT_CONFIG_DIR", "config"), ("MT_STATE_DIR", "state"), ("CLAUDE_CONFIG_DIR", "claude"), ("CODEX_HOME", "codex")]}
        for d in dirs.values():
            os.makedirs(d)
        mt_env = dict(os.environ, **dirs)
        mt_env.pop("XDG_CONFIG_HOME", None)
        mt_env.pop("XDG_STATE_HOME", None)

        # A runner of its own, registered into the temporary config folder.
        _, runner = call("POST", "/api/runners", {"name": "mac-e2e"}, cookie=cookie)
        subprocess.run([MT, "runner", "register", "--url", SERVER, "--token", runner["token"], "--tool", "fake"],
                       env=mt_env, check=True, capture_output=True)
        with open(os.path.join(dirs["MT_CONFIG_DIR"], "runner.toml"), "a") as f:
            f.write('ades = ["claude"]\n')
        runner_id = call("GET", "/api/runner", token=runner["token"])[1]["id"]
        repo = os.path.join(tmp, "repo")
        git = ["git", "-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid"]
        subprocess.run(["git", "init", "-q", "-b", "main", repo], check=True)
        subprocess.run(git + ["-C", repo, "commit", "-q", "--allow-empty", "-m", "init"], check=True)
        phone(cookie, "project.repo.set", {"id": uuid7(), "project_id": project, "runner_id": runner_id, "path": repo})

        app_env = dict(mt_env, MT_MAC_DIR=os.path.join(tmp, "app"), MT_SERVER=SERVER, MT_TOKEN=token, MT_BIN=MT,
                       MT_LAUNCHD_LABEL="my-ticket.e2e-none", MT_NO_NOTIFY="1", MT_DEBUG_DRAW="1",
                       MT_DEBUG_QUIT_FILE=os.path.join(tmp, "quit"))
        assert app_env["MT_CONFIG_DIR"].startswith(tmp) and app_env["MT_STATE_DIR"].startswith(tmp)

        # 0. First run: no sign-in yet. A wrong token is refused; the right one syncs.
        #    MT_SECRETS=memory keeps the token out of the Keychain.
        first = {k: v for k, v in app_env.items() if k not in ("MT_SERVER", "MT_TOKEN")}
        first.update(MT_MAC_DIR=os.path.join(tmp, "app0"), MT_SECRETS="memory", MT_NO_RUNNER="1", MT_DEBUG_EXIT_SECS="4")
        for attempt, given in [("bad", "wrong-token"), ("good", token)]:
            app, log = launch(tmp, f"app0-{attempt}", first, {"MT_DEBUG_SIGN_IN": f"{SERVER} {given}"})
            apps.append(app)
            app.wait(20)
            meta = dict(sqlite3.connect(os.path.join(tmp, "app0", "my-ticket.db")).execute("SELECT key, value FROM meta"))
            assert log_has(log, r"drew main window"), open(log).read()
            if attempt == "bad":
                assert "server" not in meta and "last_seq" not in meta, meta
            else:
                assert meta.get("server") == SERVER and int(meta["last_seq"]) > 0, meta
        report.append("first run: wrong token refused, right token stored the server and synced")

        # 1. The app starts the runner; an issue thrown from the phone runs; the count goes up.
        app, log = launch(tmp, "app1", app_env)
        apps.append(app)
        pid = int(wait("runner running", lambda: log_has(log, r"runner Running \{ pid: (\d+) \}"))[0].group(1))
        wait("count 0", lambda: log_has(log, r"menu bar count=0"))
        issue = uuid7()
        phone(cookie, "issue.create", {"id": issue, "title": "알림 시간 설정", "project_id": project, "status": "todo", "assignee_id": BOT})
        thrown = time.time()
        run, took = wait("run running", lambda: next((r for r in rows(cookie)["runs"] if r["issue_id"] == issue and r["state"] == "running"), None))
        report.append(f"phone issue -> run running on the embedded runner: {took:.1f}s")
        status = json.loads(subprocess.run([MT, "runner", "status", "--json"], env=mt_env, check=True, capture_output=True, text=True).stdout)
        worktree = next(r["worktree"] for r in status["runs"] if r["run"] == run["id"])
        subprocess.run([MT, "done", "--summary", "설정 화면 추가"], cwd=worktree, env=mt_env, check=True, capture_output=True)
        wait("count 1", lambda: log_has(log, r"menu bar count=1"))
        report.append(f"agent done -> menu bar count 1: {time.time() - thrown:.1f}s after the phone threw it")
        assert log_has(log, r"drew main window"), "the forced draw ran"

        # 2. Quitting ends the runner.
        quit_app(tmp, app)
        wait("runner ended", lambda: not alive(pid), 10)
        report.append(f"quit: app exit code {app.returncode}, runner pid {pid} ended")

        # 3. While the app is down: another issue for the bot, a comment on the first one.
        second = uuid7()
        phone(cookie, "issue.create", {"id": second, "title": "목록 정렬", "project_id": project, "status": "todo", "assignee_id": BOT})
        comment = uuid7()
        phone(cookie, "comment.create", {"id": comment, "issue_id": issue, "body": "폰에서 남김"})

        # 4. Start again: catches up, the runner comes back and starts the waiting run,
        #    and the quick entry (the hotkey's window) creates an issue.
        app, log = launch(tmp, "app2", app_env, {"MT_DEBUG_QUICK": "목록 이미지 늦게 뜸", "MT_DEBUG_KEYS": "1"})
        apps.append(app)
        pid2 = int(wait("runner running again", lambda: log_has(log, r"runner Running \{ pid: (\d+) \}"))[0].group(1))
        wait("count 1 after restart", lambda: log_has(log, r"menu bar count=1"))
        created, took = wait("quick entry issue on the server",
                             lambda: next((i for i in rows(cookie)["issues"] if i["title"] == "목록 이미지 늦게 뜸"), None))
        report.append(f"quick entry typed {log_has(log, r'quick entry typed (.*)').group(1)} -> {created['title']} numbered {created['number']}")
        # The hotkey with another app in front: the app comes forward, the panel is key,
        # the title has the focus, and closing gives the focus back (MY-75).
        before = log_has(log, r"quick entry before active=(\w+) frontmost=(.*) self=(\d+)")
        after = wait("quick entry closed", lambda: log_has(log, r"quick entry after close active=(\w+) frontmost=(.*)"))[0]
        shown = wait("quick entry state", lambda: log_has(log, r"quick entry shown active=(\w+) key=(\w+) focused=(\w+)"))[0]
        assert shown.group(3) == "true", shown.group(0)
        if screen_locked():
            report.append("screen locked: activation and key window not checked (loginwindow is in front)")
        else:
            assert shown.groups() == ("true", "true", "true"), shown.group(0)
            assert after.group(1) == "false" and after.group(2) == before.group(2), (before.group(0), after.group(0))
        keys = log_has(log, r"quick entry keys (.*)").group(1)
        assert keys == ('alt-backspace="목록 " cmd-z="목록 이미지" alt-left="목록 이미지" cmd-backspace="이미지" '
                        'cmd-z="목록 이미지" ctrl-e="목록 이미지" alt-shift-left="목록 이미지" backspace="목록 "'), keys
        report.append(f"hotkey over another app: {before.group(0)} -> {shown.group(0)}; {after.group(0)}")
        report.append(f"editing keys in the quick entry: {keys}")
        # Letter keys work in the window and are typed in a field (MY-75).
        main_keys = log_has(log, r"main keys (.*)").group(1)
        assert main_keys == ('j: issue=0 picker=none comment="", j: issue=1 picker=none comment="", '
                             'k: issue=0 picker=none comment="", s: issue=0 picker=status comment="", '
                             'escape: issue=0 picker=none comment="", escape: issue=- picker=none comment="", '
                             'j: issue=0 picker=none comment="", c: issue=0 picker=none comment="c" (field), '
                             'j: issue=0 picker=none comment="cj" (field), escape: issue=0 picker=none comment="cj", '
                             'j: issue=1 picker=none comment="" | quick windows=0'), main_keys
        report.append(f"main window keys: {main_keys}")
        wait("second run running", lambda: any(r["issue_id"] == second and r["state"] == "running" for r in rows(cookie)["runs"]))
        time.sleep(1.5)
        server_rows = rows(cookie)
        db = sqlite3.connect(os.path.join(tmp, "app", "my-ticket.db"))
        for table, fields in [("runs", ["state"]), ("notices", ["resolved_at"]), ("issues", ["status", "number"]), ("comments", ["body"])]:
            local = {i: json.loads(r) for i, r in db.execute("SELECT id, row FROM rows WHERE entity=?", (table,))}
            remote = {r["id"]: r for r in server_rows[table]}
            assert set(local) == set(remote), (table, set(local) ^ set(remote))
            for key, row in remote.items():
                for field in fields:
                    assert local[key].get(field) == row.get(field), (table, key, field, local[key].get(field), row.get(field))
        report.append("after restart the device rows match the server (runs, notices, issues, comments)")
        quit_app(tmp, app)
        wait("runner ended again", lambda: not alive(pid2), 10)

        # 5. With launchd's job loaded (the real label, read only), the app starts no runner.
        if subprocess.run(["launchctl", "print", f"gui/{os.getuid()}/my-ticket.runner"], capture_output=True).returncode == 0:
            env3 = dict(app_env, MT_DEBUG_EXIT_SECS="6")
            env3.pop("MT_LAUNCHD_LABEL")
            app, log = launch(tmp, "app3", env3)
            apps.append(app)
            app.wait(20)
            assert log_has(log, r"runner Launchd") and not log_has(log, r"runner Running"), open(log).read()
            report.append("launchd job loaded: no embedded runner, guidance shown")
        else:
            report.append("launchd job not loaded on this machine: skipped")
        print("\n".join(report))
    finally:
        for app in apps:
            if app.poll() is None:
                app.terminate()
                app.wait(10)
        # A killed app cannot end its runner; the pid file names it.
        try:
            os.kill(int(open(os.path.join(tmp, "app", "runner.pid")).read()), 15)
        except (OSError, ValueError):
            pass
        if server:
            server.terminate()
            server.wait(10)
        if os.environ.get("MT_E2E_KEEP"):
            print("kept", tmp)
        else:
            shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    main()
