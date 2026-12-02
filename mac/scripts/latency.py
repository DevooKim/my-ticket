#!/usr/bin/env python3
"""Measures mutation POST -> GPUI row drawn. Usage: latency.py APP_LOG [ROUNDS].
Env as in seed.py. Needs the app running with its stderr in APP_LOG."""
import os, sys, time, urllib.request, json
sys.path.insert(0, os.path.dirname(__file__))
from seed import mutation, post, uuid7, server, headers

log, rounds = sys.argv[1], int(sys.argv[2]) if len(sys.argv) > 2 else 10
req = urllib.request.Request(server + "/api/sync/bootstrap", headers=headers)
projects = json.load(urllib.request.urlopen(req))["rows"]["projects"]
issue = uuid7()
now = int(time.time() * 1000)
post([mutation("issue.create", {"id": issue, "project_id": projects[0]["id"], "title": f"LAT-{now}"})])
time.sleep(1)


def drawn_at(marker):
    deadline = time.time() + 5
    while time.time() < deadline:
        with open(log) as f:
            for line in f:
                if f"ui row drawn title={marker} " in line:
                    return int(line.rsplit("at=", 1)[1])
        time.sleep(0.005)
    return None


results = []
for _ in range(rounds):
    t0 = int(time.time() * 1000)
    marker = f"LAT-{t0}"
    post([mutation("issue.update", {"id": issue, "patch": {"title": marker}})])
    t_post = int(time.time() * 1000)
    drawn = drawn_at(marker)
    results.append(None if drawn is None else drawn - t0)
    print(f"{marker}: POST returned +{t_post - t0}ms, row drawn +{results[-1]}ms")
    time.sleep(0.5)
ok = [r for r in results if r is not None]
print(f"ok {len(ok)}/{rounds} min={min(ok)} max={max(ok)} avg={sum(ok) // len(ok)} (ms)" if ok else "no row was drawn")
