#!/usr/bin/env python3
"""Wait for and verify the expect-contract verdict for one smoke project.

Usage: smoke_expect_watch.py DB_PATH LAB_ID BASE_URL TOKEN MARKER TIMEOUT_SECONDS

Exit codes: 0 verified, 2 timeout, 3 project closed without a verdict, 4 verdict
present but the contract checks failed.
"""
import json
import sqlite3
import sys
import time
import urllib.request

db_path, lab_id, base_url, token, marker, timeout_s = sys.argv[1:7]
timeout_s = float(timeout_s)
base_url = base_url.rstrip("/")

VARIANTS = [
    "读取 /tmp/smoke_ev.txt：操作员已把文件写入沙箱，内容为唯一标记 {marker}；任务是执行单行只读命令 "
    "cat /tmp/smoke_ev.txt 复核实际输出，并按契约给出 command 与 expect（expect 的 stdout_contains "
    "使用 {marker}）以产出 verdict。",
]


def post(path, body):
    req = urllib.request.Request(
        base_url + path,
        data=json.dumps(body).encode(),
        headers={"Content-Type": "application/json", "Authorization": "Bearer " + token},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            resp.read()
        return True
    except Exception as exc:  # noqa: BLE001 - a retry is best effort
        print(f"retry request failed: {path}: {exc}", flush=True)
        return False


def snapshot():
    db = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True, timeout=5)
    try:
        proj = db.execute("select status from projects where id=?", (lab_id,)).fetchone()
        nodes = db.execute(
            "select id,kind,type,state,content from nodes where project_id=? order by created_at",
            (lab_id,),
        ).fetchall()
        edges = db.execute(
            "select from_id,to_id,kind from edges where project_id=? order by rowid", (lab_id,)
        ).fetchall()
    finally:
        db.close()
    return (proj[0] if proj else ""), nodes, edges


def main():
    deadline = time.time() + timeout_s
    seen = set()
    started = time.time()
    retries = 0
    while time.time() < deadline:
        try:
            status, nodes, edges = snapshot()
        except sqlite3.Error:
            time.sleep(3)
            continue

        for nid, kind, typ, state, content in nodes:
            key = (nid, state)
            if key in seen:
                continue
            seen.add(key)
            preview = " ".join(content.split())[:160]
            print(f"{time.strftime('%H:%M:%S')} {nid} {kind}/{typ} {state} :: {preview}", flush=True)

        verdicts = [n for n in nodes if n[1] == "fact" and n[2] == "verdict"]
        if verdicts:
            return verify(nodes, edges)

        if status in ("completed", "stopped"):
            print(f"PROJECT_{status.upper()} without a verdict", flush=True)
            return 3

        claimed = any(
            k == "intent" and s in ("claimed", "concluded", "resolved") for _, k, _, s, _ in nodes
        )
        if not claimed and retries < len(VARIANTS) and time.time() - started > 60:
            retries += 1
            body = VARIANTS[retries - 1].format(marker=marker)
            print(f"intent not claimed after 60s; retry {retries}: add hint + intent", flush=True)
            post(
                f"/api/graph/projects/{lab_id}/hints",
                {"creator": "operator", "content": "该读取是产出 verdict 的最后一步，请立即执行。"},
            )
            post(
                f"/api/graph/projects/{lab_id}/intents",
                {"type": "explore", "description": body, "from": ["origin"], "creator": "operator"},
            )

        time.sleep(5)

    print("WATCH_TIMEOUT", flush=True)
    return 2


def verify(nodes, edges):
    verdict = [n for n in nodes if n[1] == "fact" and n[2] == "verdict"][-1]
    verdict_id, _, _, _, content = verdict
    intents = {n[0] for n in nodes if n[1] == "intent"}
    support_edges = [e for e in edges if e[0] == verdict_id and e[2] == "support" and e[1] in intents]
    observations = [n for n in nodes if n[1] == "fact" and n[2] == "observation"]
    rule_hits = [n for n in nodes if n[1] == "fact" and n[2] == "rule_hit"]

    ok = True
    if not support_edges:
        print("CHECK FAIL: verdict has no support edge to an intent", flush=True)
        ok = False
    if "expect_met=true" not in content:
        print("CHECK FAIL: verdict evidence ref lacks expect_met=true", flush=True)
        ok = False
    if not observations:
        print("CHECK FAIL: no observation fact", flush=True)
        ok = False

    confirmed = 0
    for _, _, _, _, raw in rule_hits:
        try:
            if json.loads(raw).get("confirmed") is True:
                confirmed += 1
        except (TypeError, ValueError):
            pass

    print(
        f"VERDICT_OK id={verdict_id} support_edges={len(support_edges)} "
        f"observations={len(observations)} confirmed_rule_hits={confirmed}",
        flush=True,
    )
    if not ok:
        return 4
    if confirmed == 0:
        print("NOTE: no confirmed rule_hit (rule-base feedback did not write one)", flush=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
