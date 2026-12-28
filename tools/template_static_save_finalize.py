"""Verify the focused task-template editor correction and rollback evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.13"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "AUTOMATIC TEMPLATE ENGINE", "TEMPLATE STATIC SAVE UI", "TASK RULES UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE STATIC TEMPLATE SAVE"]


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def read(name):
    return json.loads((ROOT / name).read_text(encoding="utf-8"))


def main():
    latest = {r["label"]: r for r in read("qa-results/commands.json")}
    assert all(k in latest and latest[k]["exit"] == 0 for k in REQUIRED)
    digest = sha(ROOT / "MailDesk.exe")
    ui = read("qa-results/template-static-save-v3131/report.json")
    assert ui["status"] == "PASS" and ui["sha256"] == digest and ui["cases"] and all(c["status"] == "PASS" for c in ui["cases"])
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v313.exe")
    for name, folder in (("source.sha256", ROOT), ("baseline.sha256", BASE)):
        for line in (ROOT / name).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-static-template-save.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and not live["mailSubmitted"]
    engine = read("qa-results/automatic-template-engine-v313/result.json")
    assert engine["status"] == "PASS" and engine["sha256"] == digest
    changed = [
        "Write.save/freezing EmailHTML templates automatically validates and applies filled static parameters to Subject/Body; user no longer needs a separate Apply click before Save.",
        "Only static 产品名称/重置密码链接 values are consumed; automatic 用户名/6位验证码 tokens remain bound per recipient at task creation. Task has no repeated static inputs after template save.",
        "Completely blank static inputs keep original reusable tokens. Partial or invalid inputs block saving without dropping entered values. Parameter edits mark template dirty and trigger leave confirmation, never draft autosave.",
        "Save queue freezes the rendered snapshot with its retry key; edits made while saving remain for the next revision, and uncertain retry preserves the exact original payload/key.",
        "No database migration/data edits during production upgrade/live verification; existing customers/templates/tasks preserved and no real mail sent.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.13.1", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "ui": ui, "engine": engine, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.13.1 - persist static template parameters with one Save", "", "Changed branches / fields:", *changed, ""]
    for field, name in (("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")):
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.13 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else "Baseline/modified source, synthetic temporary DB/browser; rollback uses source copy/reverse patch/manifests; live check is read-only"), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.13 source/resources/executable byte-identical to baseline. Current3.13.1 remains modified and running; rollback only creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened; packaging verifies bytes/inventory/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ("MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"):
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; STATIC_TEMPLATE_SAVE=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
