#!/usr/bin/env python3
"""Runs the Mac app's server tests (mac/tests/server.rs) against a throwaway server.

Starts bin/my-ticket on 127.0.0.1:18048 (or MT_TEST_ADDR) with a temporary database, signs in,
mints an API token for the person and makes a project, then runs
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


def call(method, path, body=None, cookie=None, token=None):
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(SERVER + path, data=data, method=method)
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


def start_server(tmp):
    password = secrets.token_urlsafe(16)
    hashed = subprocess.run(
        [os.path.join(ROOT, "bin", "mt"), "password-hash"],
        input=password + "\n", capture_output=True, text=True, check=True,
    ).stdout.strip()
    env = dict(os.environ, MT_DATA_DIR=os.path.join(tmp, "data"), MT_ADDR=ADDR,
               MT_PASSWORD_HASH=hashed, MT_SESSION_KEY=secrets.token_hex(32))
    log = open(os.path.join(tmp, "server.log"), "w")
    server = subprocess.Popen([os.path.join(ROOT, "bin", "my-ticket")], env=env, stdout=log, stderr=log)
    for _ in range(100):
        try:
            call("GET", "/api/health")
            break
        except OSError:
            time.sleep(0.1)
    else:
        server.kill()
        sys.exit("server did not start; see " + log.name)
    response, _ = call("POST", "/api/login", {"password": password})
    cookie = response.headers["Set-Cookie"].split(";")[0]
    return server, cookie


def setup(cookie):
    _, snapshot = call("GET", "/api/sync/bootstrap", cookie=cookie)
    human = next(a["id"] for a in snapshot["rows"]["actors"] if a["kind"] == "human")
    _, created = call("POST", "/api/tokens", {"actor_id": human}, cookie=cookie)
    project = "0193a000-0000-7000-8000-00000000a001"
    call("POST", "/api/mutations", {"mutations": [{
        "id": "0193a000-0000-7000-8000-00000000b001", "name": "project.create",
        "args": {"id": project, "name": "mac", "key": "MAC", "color": "oklch(0.74 0.1 166)", "finish": "review"},
    }]}, cookie=cookie)
    return created["token"], project, human


def main():
    tmp = tempfile.mkdtemp(prefix="mt-mac-server-")
    server = None
    try:
        server, cookie = start_server(tmp)
        token, project, human = setup(cookie)
        env = dict(os.environ, MT_TEST_SERVER=SERVER, MT_TEST_TOKEN=token, MT_TEST_COOKIE=cookie,
                   MT_TEST_PROJECT=project, MT_TEST_HUMAN=human)
        code = subprocess.run(["cargo", "test", "--test", "server", "--", "--test-threads=1", *sys.argv[1:]],
                              cwd=os.path.join(ROOT, "mac"), env=env).returncode
        sys.exit(code)
    finally:
        if server:
            server.terminate()
            server.wait(10)
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    main()
