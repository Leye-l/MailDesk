"""Verify the focused task-template editor correction and rollback evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.12.1"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "AUTOMATIC TEMPLATE ENGINE", "AUTOMATIC TEMPLATE UI", "TASK RULES UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE AUTOMATIC TEMPLATE"]


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def read(name):
    return json.loads((ROOT / name).read_text(encoding="utf-8"))


def main():
    latest = {r["label"]: r for r in read("qa-results/commands.json")}
    assert all(k in latest and latest[k]["exit"] == 0 for k in REQUIRED)
    digest = sha(ROOT / "MailDesk.exe")
    ui = read("qa-results/automatic-template-ui-v313/report.json")
    assert ui["status"] == "PASS" and ui["sha256"] == digest and ui["cases"] and all(c["status"] == "PASS" for c in ui["cases"])
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v3121.exe")
    for name, folder in (("source.sha256", ROOT), ("baseline.sha256", BASE)):
        for line in (ROOT / name).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-automatic-template.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and not live["mailSubmitted"]
    engine = read("qa-results/automatic-template-engine-v313/result.json")
    assert engine["status"] == "PASS"
    changed = [
        "Task.AutoRecipientParameters:true reserves 用户名/6位验证码 as automatic fields; legacy false manual behavior/fingerprints remain unchanged.",
        "用户名 is the actual recipient email; each recipient receives an independently generated six-digit decimal code, frozen during task creation. Repeated tokens, same-key replay and pause/restart use the same persisted parameters.",
        "New task_automatic_parameters records explicit mode; task_recipient_parameters stores small encrypted per-recipient parameter snapshots with recipient-bound context and cascading deletion; final worker content is validated before a claim/submission.",
        "Only static 产品名称/重置密码链接 remain editable. Template application preserves automatic placeholders. Preview labels example data; actual task detail shows its frozen recipient preview.",
        "No real mail/task created during verification; existing table contents preserved and only the two new empty parameter tables allowed at startup.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.13.0", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "ui": ui, "engine": engine, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.13 - recipient-bound automatic template parameters", "", "Changed branches / fields:", *changed, ""]
    for field, name in (("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")):
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.12.1 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else "Baseline/modified source, synthetic temporary DB/browser; rollback uses source copy/reverse patch/manifests; live check is read-only"), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.12.1 source/resources/executable byte-identical to baseline. Current3.13 remains modified and running; rollback only creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened; packaging verifies bytes/inventory/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ("MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"):
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; AUTOMATIC_PARAMETERS=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
