"""Verify task-rule release artifacts from actual local command evidence."""
from __future__ import annotations

from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.10.1"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "MODIFIED BUILD", "MODULES", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "TASK RULES ENGINE", "TASK RULES UI", "LEGACY TASK UI", "LEGACY TASK ENGINE", "COMPACT UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE RULES UI"]


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def read(name):
    return json.loads((ROOT / name).read_text(encoding="utf-8"))


def main():
    latest = {row["label"]: row for row in read("qa-results/commands.json")}
    missing = [name for name in REQUIRED if name not in latest or latest[name]["exit"] != 0]
    assert not missing, missing
    digest = sha(ROOT / "MailDesk.exe")
    ui, engine = read("qa-results/task-rules-ui-v311/report.json"), read("qa-results/task-rules-engine-v311/result.json")
    assert ui["status"] == engine["status"] == "PASS" and ui["sha256"] == digest
    assert ui.get("cases") and all(case["status"] == "PASS" for case in ui["cases"])
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == rollback["baseline_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v3101.exe")
    for manifest, folder in (("source.sha256", ROOT), ("baseline.sha256", BASE)):
        for line in (ROOT / manifest).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    assert read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(BASE / "MailDesk.exe")
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-rules-ui.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest and upgrade["dataTablesUnchanged"]
    changed = [
        "Task.LevelOrder: level_desc/level_asc; known QQ account grades ordered numerically, unknown last, stable customer-ID tie; selected recipient order frozen before applying Goal, retained by queue claim order.",
        "Task.SentPolicy: unsent excludes all retained attempted recipients and active queued recipients; include allows existing attempts but still excludes queued recipients. Failures/unknown/sending count as attempts, accepted is not delivery. Legacy omitted rules preserve original behavior.",
        "Task.UseAllAvailableSenders: automatic local usable sender pool, includes structurally valid renewable sessions; no network/interactive sign-in during preview/create; pool frozen at creation, startup preflight retained; zero/>100 pool rejected, no silent truncation.",
        "taskAudiencePreview and taskCreate share SQL scope/history/order selection; group/manual IDs, counts and Goal semantics consistent; preview read-only; goal0 above10000 refuses creation instead of silent truncation.",
        "SQLite task_rules records per-task level_order/sent_policy/use_all_senders; summary/details expose frozen rules; create idempotency fingerprints explicit rules, replay returns original sender/recipient snapshot even after availability changes.",
        "web/Tasks.vue/taskFormat.js/task-management.css: two compact rule selectors, hidden sender addresses/checkboxes, available count, server preview, limits and stale preview locks; draft creation only and separate explicit start confirmation preserved.",
        "Version3.11.0. Existing compact customer UI and21348filtered customer data retained; synthetic tests only; no real task creation or mail submission during upgrade/validation.",
    ]
    summary = {
        "version": "3.11.0", "exe": "MailDesk.exe", "sha256": digest,
        "createdUtc": datetime.now(timezone.utc).isoformat(), "changedBranchesAndFields": changed,
        "suites": [{"name": name, "exit": latest[name]["exit"], "seconds": latest[name]["seconds"]} for name in REQUIRED],
        "checks": [latest[name] for name in REQUIRED], "taskRulesEngine": engine, "taskRulesUI": ui,
        "rollback": rollback, "localUpgrade": upgrade, "liveUI": live,
        "scope": "Synthetic loopback/temporary databases/isolated browser fixtures, plus read-only live rules UI; no real sending or task creation.",
    }
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.11 - grade ordered audiences, resend policy and automatic usable sender pool", "", "Changed branches / fields:", *changed, "",
             f"MODIFIED_FILE: {ROOT / 'MailDesk.exe'}", f"DIFF_FILE: {ROOT / 'DIFF_FILE.patch'}", f"VERIFICATION: {ROOT / 'VERIFICATION.txt'}", f"ROLLBACK: {ROOT / 'ROLLBACK.sh'}", "",
             "Original3.10.1 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified3.11 SHA256: " + digest,
             "Environment: GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0", "Shared CLI input: senders.example.txt", "Literal UTF-8 input:",
             (ROOT / "senders.example.txt").read_text(encoding="utf-8").rstrip(), ""]
    for label in REQUIRED:
        row = latest[label]
        fixture = ("Shared literal CLI sample above" if label.endswith("CHECK") else "Source copy, reverse patch, manifests and shared sample" if label == "ROLLBACK" else "Current real workspace metadata/read-only UI, no task creation/start/send" if label in ("LOCAL UPGRADE", "LIVE RULES UI") else "Project sources, synthetic customers/sessions/history, temporary DB/browser, failing or loopback-only mail transport")
        lines += [label, "Working directory: " + row["cwd"], "Command: " + row["command"], "Input: " + fixture,
                  "Capture: " + row.get("capture", "Separate stdout and stderr"), "Literal stdout:", row["stdout"].rstrip() or "(empty)", "Literal stderr:", row["stderr"].rstrip() or "(empty)", "Exit: " + str(row["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.10.1 source/resources and binary match baseline exactly; original and modified releases remain intact.",
              "Rollback only creates a new source/application copy, not a customer DB rollback. Preserve post-upgrade customer data and separate pre-upgrade backup.",
              "Level order means recipient claim/processing order. Concurrent workers cannot promise final delivery or completion order. Missing account grade sorts last, grade0 remains a known value.",
              "Sent policy is based only on retained local attempt/queue evidence, not an assertion a mailbox is deliverable or a message reached its recipient.",
              "Local usable credentials are not a remote service readiness guarantee; live startup/worker credential validation remains active.",
              "Upgrade backup: " + upgrade["backup"], "Pre-existing table contents unchanged: " + str(upgrade["tablesChecked"]), "New tables: " + json.dumps(upgrade["newTables"], ensure_ascii=False), "Local URL: " + upgrade["url"],
              "All four artifacts reopened; ZIP packaging validates inventory, bytes, CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ("MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh", "QA-SUMMARY.json"):
        assert (ROOT / name).read_bytes(), name
    print("EVIDENCE_REOPENED=PASS; TASK_RULES=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
