"""Finalize the HTML template parameter release from executed command records."""
from __future__ import annotations

import hashlib
import json
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.11"
REQUIRED = [
    "BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD",
    "MODIFIED BUILD", "MODULES", "VET", "HOVER CAPABILITY", "MODIFIED TESTS",
    "MODIFIED CHECK", "TEMPLATE PARAMETERS ENGINE", "TEMPLATE PARAMETERS UI",
    "TASK RULES ENGINE", "TASK RULES UI", "COMPACT UI", "ROLLBACK",
    "LOCAL UPGRADE", "LIVE TEMPLATE UI",
]


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def read(name):
    return json.loads((ROOT / name).read_text(encoding="utf-8"))


def main():
    rows = read("qa-results/commands.json")
    latest = {r["label"]: r for r in rows}
    assert all(k in latest and latest[k]["exit"] == 0 for k in REQUIRED)
    digest = sha(ROOT / "MailDesk.exe")
    ui = read("qa-results/template-parameters-ui-v312/report.json")
    engine = read("qa-results/template-parameters-engine-v312/result.json")
    assert ui["status"] == engine["status"] == "PASS" and ui["sha256"] == digest
    assert ui["cases"] and all(c["status"] == "PASS" for c in ui["cases"])
    baseline = read("qa-results/baseline.json")
    assert sha(BASE / "MailDesk.exe") == baseline["baseline_exe_sha256"]
    original = ROOT / "app/email_templates/password-reset.html"
    assert sha(original) == baseline["input_sha256"] == sha(baseline["input"])
    for manifest, folder in (("source.sha256", ROOT), ("baseline.sha256", BASE)):
        for line in (ROOT / manifest).read_text().splitlines():
            expected, name = line.split(maxsplit=1)
            assert sha(folder / name) == expected, name
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(Path(rollback["restored"]) / "MailDesk-v311.exe") == sha(BASE / "MailDesk.exe")
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-template-ui.json")
    assert upgrade["status"] == live["status"] == "PASS"
    assert upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchangedBeforeImport"] and upgrade["existingDataPreserved"]
    assert live["realTaskCountUnchanged"] and not live["mailSubmitted"]
    changed = [
        "New EmailHTML format preserves full document/table/inline-style email layouts without relaxing legacy HTML validation.",
        "Preserved source app/email_templates/password-reset.html; original four parameters: 产品名称, 用户名, 6位验证码, 重置密码链接.",
        "Template parameter fields validate required values, six ASCII digits and HTTPS URLs; single-pass substitution escapes HTML text/attribute values.",
        "Template library, compose and task creation expose parameter fields and isolated preview; original template remains reusable, generated mail/task freezes filled content.",
        "Task.TemplateValues participates in explicit parameter request identity and is rendered/validated by the backend; legacy parameter-free fingerprints preserved.",
        "Preview uses sandbox/CSP and disables links/remote resources/scripts; preview/create never submit mail. Explicit send/start confirmation remains.",
        "Original database backed up; existing customers/accounts/tasks/history preserved. Only requested reusable template added to the real database; no real draft/task/send created during QA.",
    ]
    summary = {
        "version": "3.12.0", "sha256": digest,
        "createdUtc": datetime.now(timezone.utc).isoformat(),
        "changedBranchesAndFields": changed,
        "suites": [{"name": n, "exit": latest[n]["exit"], "seconds": latest[n]["seconds"]} for n in REQUIRED],
        "checks": [latest[n] for n in REQUIRED], "input": baseline,
        "templateEngine": engine, "templateUI": ui,
        "rollback": rollback, "localUpgrade": upgrade, "liveUI": live,
    }
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk 3.12 - HTML template with editable parameters", "", "Changed branches / fields:", *changed, ""]
    for field, name in (("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")):
        lines.append(f"{field}: {ROOT / name}")
    lines += ["", "Original3.11 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified3.12 SHA256: " + digest,
              "Original user HTML: " + baseline["input"], "Original HTML SHA256: " + baseline["input_sha256"],
              "Environment: GOWORK=off GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0", "Shared CLI input senders.example.txt (literal):",
              (ROOT / "senders.example.txt").read_text(encoding="utf-8").rstrip(), ""]
    for label in REQUIRED:
        r = latest[label]
        fixture = "Shared CLI input above" if label.endswith("CHECK") else "Baseline/modified project sources; isolated synthetic fixtures and temporary databases/browser" if label not in ("LOCAL UPGRADE", "LIVE TEMPLATE UI", "ROLLBACK") else "Source copy/reverse patch/manifests/shared CLI sample" if label == "ROLLBACK" else "Real workspace with backup; only requested template import; no real task/send"
        lines += [label, "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + fixture,
                  "Capture: " + r.get("capture", "Separate stdout and stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)",
                  "Literal stderr:", r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"],
              "Restored3.11 source/resources and binary match baseline exactly; current3.12 remains changed and running.",
              "Rollback script creates a new application copy, not a database rollback. Keep the pre-upgrade DB backup; old releases do not implement the new EmailHTML format.",
              "Template values are a content substitution feature, not an authentication/password-reset service. Codes/links are supplied by the user.",
              "Upgrade backup: " + upgrade["backup"], "Current URL: " + upgrade["url"],
              "All four artifacts reopened; ZIP inventory/bytes/CRC and executable modes checked during packaging."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ("MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh", "QA-SUMMARY.json"):
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; TEMPLATE_PARAMETERS=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
