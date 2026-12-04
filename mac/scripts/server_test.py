#!/usr/bin/env python3
"""Runs the Mac app's server tests (mac/tests/server.rs) against throwaway servers.

Starts bin/my-ticket on 127.0.0.1:18048 (or MT_TEST_ADDR) with a temporary database, signs in,
mints an API token for the person and makes a project. For the workspace tests (MY-104) it
also invites a second account on that server and starts a second server on 127.0.0.1:18049
(or MT_TEST_ADDR2), each with its own token and project. Then it runs
`cargo test --test server` with MT_TEST_* set. Everything is removed afterwards.

    make build && python3 mac/scripts/server_test.py
"""

import json
import os
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.request

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
ADDR = os.environ.get("MT_TEST_ADDR", "127.0.0.1:18048")
SERVER = f"http://{ADDR}"
ADDR2 = os.environ.get("MT_TEST_ADDR2", "127.0.0.1:18049")
SERVER2 = f"http://{ADDR2}"


def call(method, path, body=None, cookie=None, token=None, server=SERVER):
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(server + path, data=data, method=method)
    if data is not None:
        request.add_header("Content-Type", "application/json")
    if cookie:
        # The session cookie is Secure, so it is sent by hand over plain http.
        request.add_header("Cookie", cookie)
    if token:
        request.add_header("Authorization", f"Bearer {token}")
    with urllib.request.urlopen(request, timeout=10) as response:
        text = response.read().decode()
        return response, (json.loads(text) if text else None)


def start_server(tmp, addr=ADDR):
    server_url = f"http://{addr}"
    password = secrets.token_urlsafe(16)
    hashed = subprocess.run(
        [os.path.join(ROOT, "bin", "mt"), "password-hash"],
        input=password + "\n", capture_output=True, text=True, check=True,
    ).stdout.strip()
    env = dict(os.environ, MT_DATA_DIR=os.path.join(tmp, "data-" + addr), MT_ADDR=addr,
               MT_PASSWORD_HASH=hashed, MT_SESSION_KEY=secrets.token_hex(32))
    log = open(os.path.join(tmp, f"server-{addr}.log"), "w")
    server = subprocess.Popen([os.path.join(ROOT, "bin", "my-ticket")], env=env, stdout=log, stderr=log)
    for _ in range(100):
        try:
            call("GET", "/api/health", server=server_url)
            break
        except OSError:
            time.sleep(0.1)
    else:
        server.kill()
        sys.exit("server did not start; see " + log.name)
    response, _ = call("POST", "/api/login", {"password": password}, server=server_url)
    cookie = response.headers["Set-Cookie"].split(";")[0]
    return server, cookie


def setup(cookie, server=SERVER, n=1, key="MAC"):
    """A token for the signed-in person and a project of theirs."""
    _, me = call("GET", "/api/me", cookie=cookie, server=server)
    _, created = call("POST", "/api/tokens", {"actor_id": me["id"]}, cookie=cookie, server=server)
    project = f"0193a000-0000-7000-8000-00000000a00{n}"
    call("POST", "/api/mutations", {"mutations": [{
        "id": f"0193a000-0000-7000-8000-00000000b00{n}", "name": "project.create",
        "args": {"id": project, "name": key.lower(), "key": key, "color": "oklch(0.74 0.1 166)"},
    }]}, cookie=cookie, server=server)
    return created["token"], project, me["id"]


def invite(admin_cookie, login, server=SERVER):
    """A second account on the same server, through an invite link (SPEC §13.1)."""
    _, made = call("POST", "/api/accounts/invites", {}, cookie=admin_cookie, server=server)
    secret = made["url"].split("#", 1)[1]
    response, _ = call("POST", "/api/join", {"token": secret, "login": login, "name": login,
                                             "password": secrets.token_urlsafe(16)}, server=server)
    return response.headers["Set-Cookie"].split(";")[0]


def main():
    tmp = tempfile.mkdtemp(prefix="mt-mac-server-")
    servers = []
    try:
        server, cookie = start_server(tmp)
        servers.append(server)
        token, project, human = setup(cookie)
        # Same server, another account; and another server.
        cookie_b = invite(cookie, "second")
        token_b, project_b, _ = setup(cookie_b, n=2, key="SEC")
        server2, cookie2 = start_server(tmp, ADDR2)
        servers.append(server2)
        token2, project2, _ = setup(cookie2, server=SERVER2, n=3, key="TWO")
        env = dict(os.environ, MT_TEST_SERVER=SERVER, MT_TEST_TOKEN=token, MT_TEST_COOKIE=cookie,
                   MT_TEST_PROJECT=project, MT_TEST_HUMAN=human,
                   MT_TEST_TOKEN_B=token_b, MT_TEST_COOKIE_B=cookie_b, MT_TEST_PROJECT_B=project_b,
                   MT_TEST_SERVER2=SERVER2, MT_TEST_TOKEN2=token2, MT_TEST_COOKIE2=cookie2,
                   MT_TEST_PROJECT2=project2)
        code = subprocess.run(["cargo", "test", "--test", "server", "--", "--test-threads=1", *sys.argv[1:]],
                              cwd=os.path.join(ROOT, "mac"), env=env).returncode
        sys.exit(code)
    finally:
        for server in servers:
            server.terminate()
            server.wait(10)
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    main()
