"""Finalize verified multiline editing, form protection and rollback evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.14"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "WINDOWS RESOURCES", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "MULTILINE ENGINE", "EDITABLE TEMPLATE ENGINE", "EDITABLE TEMPLATE UI", "TASK RULES UI", "MULTILINE USABILITY UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE MULTILINE TEMPLATE"]


def sha(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def read(name):
    return json.loads((ROOT / name).read_text(encoding="utf-8"))


def main():
    records = read("qa-results/commands.json")
    latest = {r["label"]: r for r in records}
    assert all(n in latest and latest[n]["exit"] == 0 for n in REQUIRED)
    digest = sha(ROOT / "MailDesk.exe")
    reports = {}
    for name, file, count in [
        ("multilineEngine", "qa-results/multiline-engine/result.json", 6),
        ("multilineUI", "qa-results/template-multiline-ui-v315/report.json", 7),
        ("editableEngine", "qa-results/template-editable-engine-v314/result.json", 5),
        ("editableUI", "qa-results/template-editable-ui-v314/report.json", 7),
    ]:
        value = read(file)
        assert value["status"] == "PASS" and value["sha256"] == digest
        assert len(value["cases"]) == count and all(c["status"] == "PASS" for c in value["cases"])
        reports[name] = value
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v314.exe")
    for manifest, folder in [("source.sha256", ROOT), ("baseline.sha256", BASE), ("rollback.sha256", ROOT)]:
        for line in (ROOT / manifest).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-multiline-template.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and live["enterPreview"] and live["reloadedOriginalValues"] and not live["mailSubmitted"]
    changed = [
        "EmailTemplateFields text controls are multiline resizable textareas with inline error, character/byte count, accessible descriptions and no silent maxlength truncation. Product capacity 500 characters/2000 bytes; other text 2000/8000.",
        "emailTemplate.js and email_html.go normalize text CRLF/CR to LF, escape text before replacing body LF with fixed <br>, fold Subject/title value LF to spaces, and retain strict single-line URL/code/recipient and template-context restrictions. Final subject512B/body64KiB remain bounded.",
        "template_edit_configs.Values retains normalized editable text. Canonical source bytes, CAS, SaveKey and transactional validation remain; strict builtin-only multiline recovery is read-only and exact rerender checked.",
        "Write source edits retain existing parameters; invalid input explicitly labels the last valid preview, which is never used for saves. Visible rendered subject, sticky save area and first-error focus improve editing.",
        "Templates preview/copy fetch canonical source and saved Values. Optional JSON editConfig retains source/parameters through export/import and validates its rendered Item; old four-field imports remain supported.",
        "Customers edit/import, Tasks creation/internal navigation and template JSON import protect unsaved form input on Escape/backdrop/close. Existing task/customer payloads, numeric column density, no-parameter task page and actual sending behavior remain.",
        "Seven responsive/theme/text200 cases traverse all eight main pages and verify multiline editing/save/reopen/copy/export/import plus form-loss guards, with synthetic data only. Production upgrade preserves all pre-existing table contents; live Enter preview is browser-only then discarded/reloaded.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.15.0", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "reports": reports, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live, "allAttemptsPreserved": "qa-results/commands.json"}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.15 - multiline template text and usability improvements", "", "Changed branches / fields:", *changed, ""]
    for field, name in [("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")]:
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.14 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        default_input = "Baseline/modified source and synthetic temporary database/browser; rollback uses a new source copy/reverse patch/manifests; live Enter preview does not save and reloads original values"
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else r.get("input", default_input)), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Historical attempts retained verbatim in qa-results/commands.json, including old task-rule harness failure before it was updated to explicitly confirm the new discard dialog; final compatible regression passes.", "Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.14 source/resources/executable byte-identical to baseline. Current3.15 remains modified and running; rollback creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened. ZIP packaging independently checks inventory/content/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ["MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"]:
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; MULTILINE_USABILITY=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
