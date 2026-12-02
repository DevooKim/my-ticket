#!/usr/bin/env python3
"""Seed a throwaway server through POST /api/mutations. Usage: seed.py COUNT (env MT_SERVER, MT_COOKIE)."""
import json, os, sys, time, urllib.request, uuid

server = os.environ.get("MT_SERVER", "http://127.0.0.1:8080")
headers = {"content-type": "application/json"}
if os.environ.get("MT_COOKIE"):
    headers["Cookie"] = os.environ["MT_COOKIE"]
if os.environ.get("MT_TOKEN"):
    headers["Authorization"] = "Bearer " + os.environ["MT_TOKEN"]


def post(mutations):
    req = urllib.request.Request(server + "/api/mutations", json.dumps({"mutations": mutations}).encode(), headers)
    with urllib.request.urlopen(req) as res:
        return json.load(res)["results"]


def mutation(name, args):
    return {"id": uuid7(), "name": name, "args": args}


def uuid7():
    # Server wants lowercase UUIDv7: 48-bit ms timestamp + version/variant bits.
    ms = int(time.time() * 1000)
    rand = int.from_bytes(os.urandom(10), "big")
    value = (ms << 80) | (0x7 << 76) | ((rand >> 68) << 64) | (0x2 << 62) | (rand & ((1 << 62) - 1))
    return str(uuid.UUID(int=value))


if __name__ == "__main__":
    count = int(sys.argv[1])
    project = uuid7()
    first = post([mutation("project.create", {"id": project, "name": "Spike", "key": "SPK", "color": "blue"})])
    print(first)
    statuses = ["backlog", "todo", "in_progress", "in_review", "done", "canceled"]
    for start in range(0, count, 100):
        batch = []
        for n in range(start, min(count, start + 100)):
            batch.append({"id": uuid7(), "name": "issue.create", "args": {
                "id": uuid7(), "project_id": project, "title": f"샘플 이슈 {n + 1}",
                "status": statuses[n % 6], "priority": n % 5}})
        for result in post(batch):
            if not result["ok"]:
                sys.exit(f"rejected: {result}")
    print("seeded", count)
