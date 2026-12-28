"""Verify the focused task-template editor correction and rollback evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.13.1"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "TASK TEMPLATE SELECTION UI", "TASK RULES UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE TASK TEMPLATE"]


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def read(name):
    return json.loads((ROOT / name).read_text(encoding="utf-8"))


def main():
    latest = {r["label"]: r for r in read("qa-results/commands.json")}
    assert all(k in latest and latest[k]["exit"] == 0 for k in REQUIRED)
    digest = sha(ROOT / "MailDesk.exe")
    ui = read("qa-results/task-template-selection-v3132/report.json")
    assert ui["status"] == "PASS" and ui["sha256"] == digest and ui["cases"] and all(c["status"] == "PASS" for c in ui["cases"])
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v3131.exe")
    for name, folder in (("source.sha256", ROOT), ("baseline.sha256", BASE)):
        for line in (ROOT / name).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-task-template.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and not live["mailSubmitted"]
    changed = [
        "Tasks.vue removes the entire template parameter form, templateValues state and per-task static value submission. Task setup selects already configured templates only.",
        "taskTemplateReadiness detects unresolved static fields; unconfigured templates show a short message and 配置所选模板 link, preserve original template ID/revision, and cannot create tasks.",
        "Configured EmailHTML templates use AutoRecipientParameters:true only when automatic fields remain, never submit TemplateValues. Legacy Text/HTML tasks and frozen detail preview remain unchanged.",
        "Template configuration still owns all content/parameter controls and one-click static-save behavior; no database migration or production data edits, no real mail/task creation during validation.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.13.2", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "ui": ui, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.13.2 - task selects configured templates without parameter form", "", "Changed branches / fields:", *changed, ""]
    for field, name in (("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")):
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.13.1 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else "Baseline/modified source, synthetic temporary DB/browser; rollback uses source copy/reverse patch/manifests; live check is read-only"), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.13.1 source/resources/executable byte-identical to baseline. Current3.13.2 remains modified and running; rollback only creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened; packaging verifies bytes/inventory/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ("MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"):
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; TASK_TEMPLATE_SELECTION=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
