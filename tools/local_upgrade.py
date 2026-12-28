"""Back up the active default workspace, gracefully exit, and open the checked build."""

import hashlib
import sys
import json
import os
import sqlite3
import subprocess
import time
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
HOME = Path(os.environ["APPDATA"]) / "MailDesk"


def api(origin, operation, payload=None):
    req = urllib.request.Request(
        origin + "/api/" + operation,
        data=json.dumps(payload or {}).encode(),
        headers={"Origin": origin, "X-Maildesk": "3", "Content-Type": "application/json"},
    )
    with urllib.request.urlopen(req, timeout=30) as reply:
        return json.load(reply)


def fingerprints(path):
    with sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True, timeout=15) as db:
        assert db.execute("PRAGMA quick_check").fetchone()[0] == "ok"
        names = [row[0] for row in db.execute("SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%'")]
        result = {}
        for name in sorted(names):
            query = 'SELECT * FROM "' + name.replace('"', '""') + '"'
            rows = sorted(repr(row) for row in db.execute(query))
            result[name] = {"rows": len(rows), "sha256": hashlib.sha256("\n".join(rows).encode()).hexdigest()}
        return result


def ensure_no_active_tasks(origin):
    # Filter before pagination: a first-page-only scan can miss an older active task.
    for status in ("running", "pausing", "cancelling"):
        listed = api(origin, "tasksList", {"Task": {"Status": status, "Page": 1}})
        total = listed.get("total")
        if type(total) is not int or total < 0:
            raise RuntimeError("Could not verify all active sending tasks")
        if total or listed.get("items"):
            raise RuntimeError("A sending task is active; finish or pause it before upgrade")


def main():
    source = ROOT / "MailDesk.exe"
    try:
        old_port = int((HOME / "instance-v3.lock").read_text().strip())
        old = "http://127.0.0.1:" + str(old_port)
    except (ValueError, OSError):
        previous = json.loads((ROOT.parent / "v3.20/qa-results/upgrade-result.json").read_text(encoding="utf-8"))
        old = previous["url"].rstrip("/")
    with urllib.request.urlopen(old + "/health", timeout=3) as reply:
        assert reply.read() == b"MailDesk/3"
    qq_state_before = api(old, "qqRosterState")
    qq_was_connected = qq_state_before.get("connected", False)
    current_job = qq_state_before.get("job") or {}
    if current_job.get("state") in ("running", "queued", "cancelling"):
        if "--cancel-current" not in sys.argv:
            raise RuntimeError("An extraction is running; pass --cancel-current only after user confirmation")
        api(old, "qqRosterCancel", {"QQ": {"ConnectionID": qq_state_before["connectionID"], "JobID": current_job["jobID"]}})

    ensure_no_active_tasks(old)

    backup = Path(api(old, "backup"))
    before = fingerprints(backup)
    assert api(old, "quit") is True
    deadline = time.monotonic() + 40
    while True:
        try:
            urllib.request.urlopen(old + "/health", timeout=0.5).close()
        except Exception:
            break
        if time.monotonic() > deadline:
            raise RuntimeError("Previous app did not exit gracefully")
        time.sleep(0.1)
    env = dict(os.environ)
    env.pop("MAILDESK_HOME", None)
    env.pop("MAILDESK_NO_BROWSER", None)
    log = ROOT / "qa-results" / "active-v321.log"
    with log.open("wb") as output:
        child = subprocess.Popen([str(source)], cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
                                 stdout=output, stderr=subprocess.STDOUT,
                                 creationflags=subprocess.CREATE_NO_WINDOW)
    deadline = time.monotonic() + 40
    origin = None
    while time.monotonic() < deadline:
        if child.poll() is not None:
            raise RuntimeError("New app exited: " + log.read_text(encoding="utf-8", errors="replace"))
        try:
            port = int((HOME / "instance-v3.lock").read_text().strip())
            candidate = "http://127.0.0.1:" + str(port)
            with urllib.request.urlopen(candidate + "/health", timeout=0.5) as reply:
                assert reply.read() == b"MailDesk/3"
            listed = api(candidate, "customersList", {"Customers": {"Provider": "gmail", "PageSize": 1}})
            assert "items" in listed and "total" in listed
            assert all("provider" in item and "delivery" in item for item in listed["items"])
            qq_state = api(candidate, "qqRosterState")
            assert qq_state.get("connected") is False
            qq_source = api(candidate, "qqRosterSource")
            assert "token" not in qq_source and "found" in qq_source
            origin = candidate
            break
        except Exception:
            time.sleep(0.1)
    if not origin:
        raise RuntimeError("New app did not become ready")
    qq_connection = None
    if qq_was_connected:
        qq_connection = api(origin, "qqRosterConnect", {"QQ": {"UseDetected": True}})
        assert qq_connection.get("connected") is True
    after = fingerprints(HOME / "desk-v3.sqlite")
    old_tables_unchanged = all(after.get(name) == value for name, value in before.items())
    added_tables = {name: value for name, value in after.items() if name not in before}
    unchanged = old_tables_unchanged and set(added_tables).issubset({"task_source_groups"}) and all(v["rows"] == 0 for v in added_tables.values())
    report = {
        "version": "3.21.0", "utc": datetime.now(timezone.utc).isoformat(),
        "oldUrl": old + "/", "url": origin + "/", "pid": child.pid,
        "exe": str(source), "sha256": hashlib.sha256(source.read_bytes()).hexdigest(),
        "backup": str(backup), "backupQuickCheck": "ok",
        "dataTablesUnchanged": unchanged, "unchangedScope": "All pre-existing table contents unchanged; only newly added empty task_source_groups permitted", "newTables": added_tables, "tablesChecked": len(before),
        "cancelledWithUserConfirmation": "--cancel-current" in sys.argv and current_job.get("state") in ("running", "queued", "cancelling"), "qqConnectionRestored": bool(qq_connection), "qqGroupCount": len(qq_connection.get("groups", [])) if qq_connection else 0, "qqMemberExtractionStarted": False, "qqPublicStateAPI": "PASS", "qqSourceDetected": qq_source["found"], "qqAutoConnected": qq_state["connected"], "customerProviderAndDeliveryAPI": "PASS", "status": "PASS" if unchanged else "REVIEW",
        "before": before, "after": after,
    }
    (ROOT / "qa-results" / "upgrade-result.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
    assert unchanged, "Workspace data changed; inspect upgrade-result.json"
    print("LOCAL_UPGRADE=PASS")
    print("BACKUP=" + str(backup))
    print("URL=" + origin + "/")
    print("PID=" + str(child.pid))
    print("WORKSPACE_TABLES_UNCHANGED=" + str(len(before)))


if __name__ == "__main__":
    main()
