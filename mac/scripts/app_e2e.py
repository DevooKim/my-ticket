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
from server_test import ADDR2, ROOT, SERVER, SERVER2, call, invite, setup, start_server  # noqa: E402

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


def workspaces(app_dir):
    """The app's workspace list, most recently used first."""
    path = os.path.join(app_dir, "workspaces.db")
    if not os.path.exists(path):
        return []
    db = sqlite3.connect(path)
    db.row_factory = sqlite3.Row
    return [dict(r) for r in db.execute("SELECT * FROM workspaces ORDER BY last_used_at DESC")]


def workspace_db(app_dir):
    """The current workspace's store."""
    return os.path.join(app_dir, workspaces(app_dir)[0]["db"])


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


def wait_log(log, pattern, limit=60):
    return wait(pattern, lambda: log_has(log, pattern), limit)[0]


def workspace_scenario(tmp, cookie, token, mt_env, app_env, apps):
    report = []
    servers = []
    try:
        server2, cookie2 = start_server(tmp, ADDR2)
        servers.append(server2)
        token2, project2, _ = setup(cookie2, server=SERVER2, n=3, key="TWO")
        cookie_b = invite(cookie, "second")
        token_b, _, _ = setup(cookie_b, n=2, key="SEC")
        host1, host2 = SERVER.split("//")[1], SERVER2.split("//")[1]

        # A workspace runner for the other server, registered beside the default one.
        _, runner = call("POST", "/api/runners", {"name": "mac-two"}, cookie=cookie2, server=SERVER2)
        subprocess.run([MT, "runner", "register", "--workspace", "two", "--url", SERVER2, "--token", runner["token"],
                        "--tool", "fake"], env=mt_env, check=True, capture_output=True)
        with open(os.path.join(mt_env["MT_CONFIG_DIR"], "runners", "two.toml"), "a") as f:
            f.write('ades = ["claude"]\n')
        runner_id = call("GET", "/api/runner", token=runner["token"], server=SERVER2)[1]["id"]
        repo = os.path.join(tmp, "repo2")
        git = ["git", "-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid"]
        subprocess.run(["git", "init", "-q", "-b", "main", repo], check=True)
        subprocess.run(git + ["-C", repo, "commit", "-q", "--allow-empty", "-m", "init"], check=True)
        call("POST", "/api/mutations", {"mutations": [{"id": uuid7(), "name": "project.repo.set", "args": {
            "id": uuid7(), "project_id": project2, "runner_id": runner_id, "path": repo}}]}, cookie=cookie2, server=SERVER2)

        app_dir = os.path.join(tmp, "appws")
        env = {k: v for k, v in app_env.items() if k not in ("MT_SERVER", "MT_TOKEN")}
        env.update(MT_MAC_DIR=app_dir, MT_SECRETS="memory",
                   MT_DEBUG_SIGN_IN=f"{SERVER} {token};{SERVER} {token_b};{SERVER2} {token2}",
                   MT_DEBUG_STEPS=";".join([
                       "wait:1500",
                       "issue:다른 서버 이슈", "status:다른 서버 이슈:todo",
                       f"select:{host1}/second", "issue:둘째 계정 이슈", "status:둘째 계정 이슈:in_progress",
                       f"select:{host1}/-", "issue:첫 계정 이슈", "status:첫 계정 이슈:in_progress",
                       "count:+1",
                       "quick:3:빠른 등록 다른 서버",
                       "open:리뷰 받을 이슈",
                       f"select:{host1}/-",
                       "wait:2000",
                       "logout",
                       "wait:500",
                       "rename:업무용:rose",
                       "wait:500",
                   ]))
        app, log = launch(tmp, "appws", env)
        apps.append(app)
        wait_log(log, r"runner two Running \{ pid: \d+ \}")
        report.append("workspace runner: default and `--workspace two` both running")
        before = int(wait_log(log, rf"step status:첫 계정 이슈:in_progress ok=true current={re.escape(host1)}/- workspaces=3 count=(\d+)").group(1))
        listed = workspaces(app_dir)
        assert len(listed) == 3 and len({w["secret"] for w in listed}) == 3 and len({w["db"] for w in listed}) == 3, listed
        ids = {(w["server"], w["login"]): w["id"] for w in listed}

        # A review request in the other server's workspace while the first one is shown.
        issue = uuid7()
        call("POST", "/api/mutations", {"mutations": [{"id": uuid7(), "name": "issue.create", "args": {
            "id": issue, "title": "리뷰 받을 이슈", "project_id": project2, "status": "todo", "assignee_id": BOT}}]},
            cookie=cookie2, server=SERVER2)
        rows2 = lambda: call("GET", "/api/sync/bootstrap", cookie=cookie2, server=SERVER2)[1]["rows"]  # noqa: E731
        run, _ = wait("run on the workspace runner", lambda: next((r for r in rows2()["runs"] if r["issue_id"] == issue and r["state"] == "running"), None), 60)
        status = json.loads(subprocess.run([MT, "runner", "status", "--workspace", "two", "--json"], env=mt_env, check=True,
                                           capture_output=True, text=True).stdout)
        worktree = next(r["worktree"] for r in status["runs"] if r["run"] == run["id"])
        subprocess.run([MT, "done", "--summary", "다른 서버에서 끝냄"], cwd=worktree, env=mt_env, check=True, capture_output=True)
        note = wait_log(log, r"notification not posted outside the app bundle: (.*) workspace=(\S+) issue=(\S+)")
        assert note.group(2) == ids[(SERVER2, None)] and note.group(3) == issue, note.group(0)
        assert re.fullmatch(r".+ · 리뷰 요청 · TWO-\d+", note.group(1)), note.group(1)
        wait_log(log, rf"step count:\+1 ok=true .* count={before + 1} ")
        wait_log(log, rf"menu bar count={before + 1}\b")
        report.append(f"review request in another workspace: menu bar {before} -> {before + 1} (sum of all three), notification {note.group(1)!r} opens workspace {note.group(2)[:8]}… issue {issue[:8]}…")

        quick = wait_log(log, r"quick entry chose (\S*)")
        assert quick.group(1) == f"{host2}/-", quick.group(0)
        wait("quick entry issue on the other server", lambda: any(i["title"] == "빠른 등록 다른 서버" for i in rows2()["issues"]))
        rows1 = lambda c: call("GET", "/api/sync/bootstrap", cookie=c)[1]["rows"]  # noqa: E731
        assert not any(i["title"] == "빠른 등록 다른 서버" for i in rows1(cookie)["issues"])
        report.append(f"quick entry: ⌘3 chose {quick.group(1)}, the issue went to that server only")
        opened = wait_log(log, r"step open:리뷰 받을 이슈 ok=true current=(\S+)")
        assert opened.group(1) == f"{host2}/-", opened.group(0)
        shown = log_has(log, r"opened (section=\S+ issue=.*)").group(1)
        assert shown == 'section=issues issue="리뷰 받을 이슈"', shown
        report.append(f"a notification click from another workspace switches to {opened.group(1)} and shows {shown}")

        # Each workspace's issue and status reached its own server only.
        mine = {i["title"]: i["status"] for i in rows1(cookie)["issues"]}
        second = {i["title"]: i["status"] for i in rows1(cookie_b)["issues"]}
        other = {i["title"]: i["status"] for i in rows2()["issues"]}
        assert mine.get("첫 계정 이슈") == "in_progress" and "둘째 계정 이슈" not in mine, mine
        assert second.get("둘째 계정 이슈") == "in_progress" and "첫 계정 이슈" not in second, second
        assert other.get("다른 서버 이슈") == "todo", other
        report.append("issue and status per workspace reached its own server and account only")

        out = wait_log(log, r"step logout ok=true current=(\S+) workspaces=(\d+)")
        assert out.group(2) == "2", out.group(0)
        wait_log(log, r"steps done")
        left = workspaces(app_dir)
        assert {(w["server"], w["login"]) for w in left} == {(SERVER, "second"), (SERVER2, None)}, left
        gone = [w for w in listed if w["login"] is None and w["server"] == SERVER][0]
        assert not os.path.exists(os.path.join(app_dir, gone["db"]))
        assert all(os.path.exists(os.path.join(app_dir, w["db"])) for w in left)
        report.append(f"logout: only {host1}/- went with its store, now {out.group(1)} with 2 left")
        # The most recently used one is current now (the other server's, opened by the click).
        assert out.group(1) == f"{host2}/-", out.group(0)
        renamed = [w for w in left if w["server"] == SERVER2][0]
        assert (renamed["label"], renamed["color"]) == ("업무용", "rose"), renamed
        report.append("rename: the name and color are kept on this Mac")
        assert log_has(log, r"drew main window")
        two_pid = int(log_has(log, r"runner two Running \{ pid: (\d+) \}").group(1))
        quit_app(tmp, app)
        wait("workspace runner ended", lambda: not alive(two_pid), 10)
    finally:
        for server in servers:
            server.terminate()
            server.wait(10)
    return report


def carry_over(tmp, cookie, token, app_env, apps):
    """An app folder as 0.4.0 left it: rows, last_seq, an outbox entry and the server in meta."""
    app_dir = os.path.join(tmp, "app-old")
    os.makedirs(app_dir)
    _, snapshot = call("GET", "/api/sync/bootstrap", cookie=cookie)
    db = sqlite3.connect(os.path.join(app_dir, "my-ticket.db"))
    db.executescript("""
        CREATE TABLE rows(entity TEXT NOT NULL, id TEXT NOT NULL, row TEXT NOT NULL, PRIMARY KEY(entity, id));
        CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
        CREATE TABLE outbox(n INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE,
                            name TEXT NOT NULL, args TEXT NOT NULL, at TEXT NOT NULL);""")
    for table, list_ in snapshot["rows"].items():
        for row in list_:
            key = row.get("actor_id") if table == "bots" else row.get("id")
            if key:
                db.execute("INSERT INTO rows VALUES(?,?,?)", (table, key, json.dumps(row)))
    db.execute("INSERT INTO meta VALUES('server', ?)", (SERVER,))
    db.execute("INSERT INTO meta VALUES('last_seq', ?)", (str(snapshot["seq"]),))
    project = next(p["id"] for p in snapshot["rows"]["projects"] if p["key"] == "MAC")
    issue = uuid7()
    db.execute("INSERT INTO outbox(id, name, args, at) VALUES(?,?,?,?)", (uuid7(), "issue.create", json.dumps(
        {"id": issue, "project_id": project, "title": "올리기 전에 쓴 이슈", "status": "backlog"}), "2026-12-04T00:00:00Z"))
    db.commit()
    db.close()
    env = dict(app_env, MT_MAC_DIR=app_dir, MT_NO_RUNNER="1", MT_DEBUG_EXIT_SECS="6")
    app, log = launch(tmp, "app-old", env)
    apps.append(app)
    wait("carried-over outbox on the server", lambda: any(i["id"] == issue for i in rows(cookie)["issues"]))
    app.wait(20)
    listed = workspaces(app_dir)
    assert [(w["db"], w["server"], w["secret"]) for w in listed] == [("my-ticket.db", SERVER, SERVER)], listed
    seq = dict(sqlite3.connect(os.path.join(app_dir, "my-ticket.db")).execute("SELECT key, value FROM meta"))["last_seq"]
    assert int(seq) >= snapshot["seq"], seq
    assert not [f for f in os.listdir(app_dir) if f.startswith("workspace-")], os.listdir(app_dir)
    return ["carry-over: the 0.4.0 store became the first workspace in place, its outbox issue reached the server"]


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
            assert log_has(log, r"drew main window"), open(log).read()
            listed = workspaces(os.path.join(tmp, "app0"))
            if attempt == "bad":
                assert listed == [], listed
            else:
                assert [w["server"] for w in listed] == [SERVER], listed
                meta = dict(sqlite3.connect(workspace_db(os.path.join(tmp, "app0"))).execute("SELECT key, value FROM meta"))
                assert int(meta["last_seq"]) > 0, meta
        report.append("first run: wrong token refused, right token made a workspace and synced")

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
        # Not asserted: macOS 14+ may refuse to activate an app on a timer (no key was
        # pressed), and nothing comes forward while the screen is locked. A person checks it.
        if screen_locked():
            report.append("screen locked: loginwindow is in front, activation not meaningful")
        keys = log_has(log, r"quick entry keys (.*)").group(1)
        assert keys == ('alt-backspace="목록 " cmd-z="목록 이미지" alt-left="목록 이미지" cmd-backspace="이미지" '
                        'cmd-z="목록 이미지" ctrl-e="목록 이미지" alt-shift-left="목록 이미지" backspace="목록 "'), keys
        report.append(f"hotkey over another app (informational): {before.group(0)} -> {shown.group(0)}; {after.group(0)}")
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
        db = sqlite3.connect(workspace_db(os.path.join(tmp, "app")))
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

        # 6. Workspaces (MY-104): two accounts on this server and one on another server,
        #    with a workspace runner for the other server next to the default one.
        report.extend(workspace_scenario(tmp, cookie, token, mt_env, app_env, apps))
        os.remove(os.path.join(mt_env["MT_CONFIG_DIR"], "runners", "two.toml"))

        # 7. An app dir from before workspaces: the sign-in carries over with its rows and outbox.
        report.extend(carry_over(tmp, cookie, token, app_env, apps))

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
