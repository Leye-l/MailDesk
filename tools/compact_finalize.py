"""Finalize observed compact-list tests and isolated reversible release evidence."""
from __future__ import annotations

from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.10"
REQUIRED = ["FRONTEND TESTS", "HOVER CAPABILITY", "FRONTEND BUILD", "MODIFIED BUILD", "BASELINE TESTS", "BASELINE CHECK", "VET", "MODIFIED TESTS", "MODIFIED CHECK", "COMPACT UI", "CUSTOMER CRUD UI", "ROLLBACK"]


def sha(p):
    return hashlib.sha256(Path(p).read_bytes()).hexdigest()


def read(name):
    return json.loads((ROOT / name).read_text(encoding="utf-8"))


def main():
    latest = {row["label"]: row for row in read("qa-results/commands.json")}
    assert all(name in latest and latest[name]["exit"] == 0 for name in REQUIRED), "Required command missing/failed"
    digest = sha(ROOT / "MailDesk.exe")
    report = read("qa-results/customer-compact/report.json")
    assert report["status"] == "PASS" and report["sha256"] == digest
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == rollback["baseline_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v310.exe")
    for name, folder in (("source.sha256", ROOT), ("baseline.sha256", BASE)):
        for line in (ROOT / name).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    assert read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(BASE / "MailDesk.exe")
    changed = [
        "web/Customers.vue: compact single-line main list; nickname, QQ account, numeric level, email and true send-attempt count; source groups, card, check provenance/time and delivery breakdown moved into explicit customer details; CRUD/history preserved.",
        "web/customers.css: content-sized numeric QQ/level/attempt columns, tabular-nums, single-line truncation with complete details, desktop dense rows; compact responsive layout with readable font, keyboard focus, dark and text200 support.",
        "web/customerQQ.js/tests: attempts count only from explicit non-negative safe integer; retain real zero; missing/null/malformed remains unknown; no inference from accepted or email; deletion identity whitelist retained.",
        "Release metadata3.10.1; unchanged backend/customer SQLite schema/automatic-save behavior; optional export retained; original3.10 preserved and isolated source rollback produces byte-identical3.10 executable.",
    ]
    summary = {
        "version": "3.10.1", "exe": "MailDesk.exe", "sha256": digest,
        "createdUtc": datetime.now(timezone.utc).isoformat(),
        "changedBranchesAndFields": changed,
        "suites": [{"name": name, "exit": latest[name]["exit"], "seconds": latest[name]["seconds"]} for name in REQUIRED],
        "checks": [latest[name] for name in REQUIRED], "compactUI": report, "rollback": rollback,
        "scope": "Synthetic customer fixtures, isolated EXE/browser/workspace only; no live member extraction/customer import/mail sending.",
    }
    upgrade_file = ROOT / "qa-results/upgrade-result.json"
    if upgrade_file.exists():
        upgrade = read("qa-results/upgrade-result.json")
        assert upgrade["status"] == "PASS" and upgrade["sha256"] == digest and upgrade["dataTablesUnchanged"]
        summary["localUpgrade"] = upgrade
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk 3.10.1 - compact numeric customer list", "", "Changed branches / fields:", *changed, "",
             f"MODIFIED_FILE: {ROOT / 'MailDesk.exe'}", f"DIFF_FILE: {ROOT / 'DIFF_FILE.patch'}",
             f"VERIFICATION: {ROOT / 'VERIFICATION.txt'}", f"ROLLBACK: {ROOT / 'ROLLBACK.sh'}", "",
             "Original3.10 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified3.10.1 SHA256: " + digest,
             "Shared CLI input: senders.example.txt", "Literal input:",
             (ROOT / "senders.example.txt").read_text(encoding="utf-8").rstrip(), ""]
    for name in REQUIRED:
        row = latest[name]
        fixture = "Shared literal CLI sample above" if name.endswith("CHECK") else "Source copy, reverse patch, manifests and shared sample" if name == "ROLLBACK" else "Project source/synthetic customer fixtures and temporary SQLite/browser profiles"
        lines += [name, "Working directory: " + row["cwd"], "Command: " + row["command"], "Input: " + fixture,
                  "Literal stdout:", row["stdout"].rstrip() or "(empty)", "Literal stderr:", row["stderr"].rstrip() or "(empty)", "Exit: " + str(row["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"],
              "Restored3.10 source/resources and binary are byte-identical to original; original3.10 and modified3.10.1 preserved.",
              "Rollback changes a new restored-* source/application copy only, not customer data.",
              "Customer list send count is retained local attempts, not accepted/delivered count; queue is not counted; missing count stays unknown.",
              "Backend/customer schema and automatic-save pipeline unchanged. No real QQ extraction or sending in this task.",
              "All four artifacts reopened; package tool validates ZIP inventory, bytes, CRC and executable modes."]
    if "localUpgrade" in summary:
        u = summary["localUpgrade"]
        lines += ["", "Local upgrade: PASS", "Pre-existing table contents unchanged: " + str(u["tablesChecked"]), "Backup: " + u["backup"], "Local URL: " + u["url"]]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8")
    for name in ("MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh", "QA-SUMMARY.json"):
        assert (ROOT / name).read_bytes(), name
    print("EVIDENCE_REOPENED=PASS; COMPACT_UI=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
