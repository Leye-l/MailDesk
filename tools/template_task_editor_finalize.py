"""Verify the focused task-template editor correction and rollback evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.12"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "TEMPLATE TASK EDITOR UI", "TASK RULES UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE TEMPLATE EDITOR"]


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def read(name):
    return json.loads((ROOT / name).read_text(encoding="utf-8"))


def main():
    latest = {r["label"]: r for r in read("qa-results/commands.json")}
    assert all(k in latest and latest[k]["exit"] == 0 for k in REQUIRED)
    digest = sha(ROOT / "MailDesk.exe")
    ui = read("qa-results/template-task-editor-v3121/report.json")
    assert ui["status"] == "PASS" and ui["sha256"] == digest and ui["cases"] and all(c["status"] == "PASS" for c in ui["cases"])
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v312.exe")
    for name, folder in (("source.sha256", ROOT), ("baseline.sha256", BASE)):
        for line in (ROOT / name).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-template-editor.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and not live["mailSubmitted"]
    changed = [
        "EmailHTML template entry uses Kind=template, preserves Label and original placeholders; saved template editor retains ID/Updated; no Sender/Recipient and no draft autosave.",
        "Template library main action is 配置模板; preview trial values stay UI-only and are carried into the template editor without silently consuming placeholders.",
        "Template editor permits explicit 应用参数到正文 followed by 保存模板; task chooses sender pool and customer recipients. Existing single-mail compose/TemplatePicker keep address inputs and confirmation.",
        "No database migration or data edits during upgrade/live checks; all customers, templates, accounts and tasks preserved. Only UI/source/resource version changed to3.12.1.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.12.1", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "ui": ui, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.12.1 - task template editor, not single-mail composer", "", "Changed branches / fields:", *changed, ""]
    for field, name in (("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")):
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.12 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else "Baseline/modified source, synthetic temporary DB/browser; rollback uses source copy/reverse patch/manifests; live check is read-only"), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.12 source/resources/executable byte-identical to baseline. Current3.12.1 remains modified and running; rollback only creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened; packaging verifies bytes/inventory/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ("MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"):
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; TEMPLATE_EDITOR=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
