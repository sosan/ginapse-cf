#!/usr/bin/env python3
"""Smoke tests for migrations/other-engines/clickhouse.sql on chDB.

    pip install chdb --break-system-packages
    python3 scripts/test_clickhouse_chdb.py [path/to/clickhouse.sql]

chDB allows ONE path per process, so every scenario runs in its own
subprocess. Scenarios: fresh install, idempotent re-run, and each guard
(wrong ORDER BY, wrong engine, legacy embedding_queue key, old MV on
CH >= 26, stale CHECK repair + DEFAULT 0 fix on an old install).
"""
import re
import shutil
import subprocess
import sys
import tempfile

from chdb import session


def statements(sql):
    sql = re.sub(r"--[^\n]*", "", sql)  # no statement contains ';' inside a string
    return [x.strip() for x in sql.split(";") if x.strip()]


def apply(s, path):  # like clickhouse-client --multiquery: stop at first error
    for i, st in enumerate(statements(open(path).read())):
        try:
            s.query(st)
        except Exception as e:
            return f"stmt #{i} ({st[:50]!r}...): {str(e)[:160]}"
    return None


PRE = {
    "orderby": ["create table observations (id String, project String, updated_at Int64) engine=ReplacingMergeTree(updated_at) order by id"],
    "engine": ["create table sessions (id String, project String, updated_at Int64) engine=MergeTree order by (project,id)"],
    "queue": ["create table embedding_queue (obs_id String, level String, status String, updated_at Int64) engine=ReplacingMergeTree(updated_at) order by (status,obs_id,level)"],
    "mv": [
        "create table obs0 (a Int8) engine=MergeTree order by a",
        "create materialized view weak_observations engine=MergeTree order by a as select a from obs0",
    ],
    "verfix": [  # old install: stale CHECK without rationale_for, updated_at DEFAULT 5
        "create table relations (source_id String, target_id String, type LowCardinality(String), created_at Int64, updated_at Int64 DEFAULT 5, CONSTRAINT chk_rel_type CHECK type IN ('supersedes','related')) engine=ReplacingMergeTree(updated_at) order by (source_id,target_id,type)",
    ],
}


def scenario(name, path):
    d = tempfile.mkdtemp()
    s = session.Session(d)
    s.query("create database ginapse")
    s.query("use ginapse")
    if name == "rerun":
        err = apply(s, path)
        if err:
            return name, False, "first run failed: " + err
    else:
        for st in PRE.get(name, []):
            s.query(st)
    err = apply(s, path)
    if name in ("fresh", "rerun"):
        return name, err is None, err or "ok"
    if name == "mv":  # CH >= 26: CREATE OR REPLACE VIEW replaces the old MV
        eng = s.query("select engine from system.tables where database='ginapse' and name='weak_observations'", "CSV").bytes().decode().strip()
        return name, err is None and eng == '"View"', f"err={err} engine={eng}"
    if name == "verfix":  # CHECK repaired + default fixed
        try:
            s.query("INSERT INTO relations (source_id,target_id,type,created_at) VALUES ('a','b','rationale_for',1)")
            accepted = True
        except Exception:
            accepted = False
        default = s.query("select default_expression from system.columns where database='ginapse' and table='relations' and name='updated_at'", "CSV").bytes().decode().strip()
        ok = err is None and accepted and default == '"0"'
        return name, ok, f"err={err} rationale_for={'accepted' if accepted else 'REJECTED'} default={default}"
    # orderby / engine / queue: the file must ABORT at a guard
    return name, err is not None and ("GUARD" in err or "legacy key" in err), err or "guard did NOT fire"


if __name__ == "__main__":
    path = sys.argv[1] if len(sys.argv) > 1 and not sys.argv[1].startswith("--") else "migrations/other-engines/clickhouse.sql"
    if len(sys.argv) >= 4 and sys.argv[2] == "--scenario":
        n, ok, msg = scenario(sys.argv[3], path)
        print(f"{'PASS' if ok else 'FAIL'}  {n:8s} {msg}")
        sys.exit(0 if ok else 1)
    failed = 0
    for sc in ("fresh", "rerun", "orderby", "engine", "queue", "mv", "verfix"):
        r = subprocess.run([sys.executable, __file__, path, "--scenario", sc], capture_output=True, text=True)
        print(r.stdout.strip()[:230])
        failed += r.returncode
    sys.exit(1 if failed else 0)
