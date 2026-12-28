"""Finalize searchable dropdown UI and reversible release evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.20"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "WINDOWS RESOURCES", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "DROPDOWN UI", "SOURCE QQ GROUP UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE DROPDOWN", "CUSTOMERS UI", "TASK RULES UI", "CONCURRENCY ENGINE"]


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
        ("dropdownUI", "qa-results/dropdown-ui-v321/report.json", 7),
        ("sourceGroupUI", "qa-results/source-qq-groups-ui-v320/report.json", 7),
    ]:
        value = read(file)
        assert value["status"] == "PASS" and value["sha256"] == digest
        assert (count is None or len(value["cases"]) == count) and value["cases"] and all(c["status"] == "PASS" for c in value["cases"])
        if name == "sourceGroupUI":
            assert all(c["levelDigits50And999GeometricallyVisible"] and c["levelCellsNoOverflowOrOverlap"] for c in value["cases"])
        if name == "dropdownUI":
            assert all(c["countBadgesStaySingleLineWithoutOverlap"] and c["dialogTopLayerHitTest"] and c["popupBoundedToViewport"] and c["templateNumericID"] and c["allCustomerFilterPayloadsUnchanged"] for c in value["cases"])
        reports[name] = value
    assert latest["BASELINE TESTS"]["cwd"] == str(BASE) and latest["BASELINE CHECK"]["cwd"] == str(BASE)
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v320.exe")
    for manifest, folder in [("source.sha256", ROOT), ("baseline.sha256", BASE), ("rollback.sha256", ROOT)]:
        for line in (ROOT / manifest).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-dropdown.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and live["searchableDropdownVisible"] and live["layeredGroupOptions"] and live["taskDropdownInsideDialog"] and not live["taskCreated"] and not live["authenticationAttempted"] and not live["customerDataCleared"] and not live["mailSubmitted"]
    changed = [
        "SelectMenu replaces the native long-row menu with a reusable accessible combobox/listbox. Source group names, group-ID descriptions and customer-count badges occupy separate layers; name/ID search, selected check, empty/no-match states and exact string/numeric values are independent.",
        "A native manual popover remains within the component/dialog DOM but renders in the top layer. Fixed viewport-clamped positioning flips above/below, caps width/height and scrolls options. Outside click, keyboard navigation/Enter/Escape/Tab, disabled options, selected-item scrolling and focus cleanup work without submitting forms or closing the parent task dialog accidentally.",
        "Customers' four filter selectors and Tasks' six selectors use the same component. Source QQ identity, existing query/load/target-change logic, numeric template ID, unknown/empty-source no-fallback, default rules and501-sender pool behavior are preserved. No backend/business/database schema change, apart from release metadata.",
        "Synthetic seven-matrix browser verification checks search by name/ID, duplicate names, hostile/long/multiline labels, exact large group IDs, popup bounds/themes/text200, keyboard and dismissal, modal-layer interactions and unchanged source/task payloads. Existing source-group, customer and task-rule UI regressions use real custom-option clicks, not direct value injection.",
        "Production upgrade backs up the real database and preserves all27 existing table contents. Live verification opens and searches real33-group dropdowns and task-dialog selectors without creating or starting tasks, authenticating, clearing customers or sending mail.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.21.0", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "reports": reports, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.21 - searchable layered dropdown UI", "", "Changed branches / fields:", *changed, ""]
    for field, name in [("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")]:
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.20 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        default_input = "Baseline/modified source and synthetic temporary database/browser/in-memory identity transport fixtures; rollback uses a new source copy/reverse patch/manifests; live verification searches historical source dropdown options and selects a task source without creating or starting any task"
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else r.get("input", default_input)), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.20 source/resources/executable byte-identical to baseline. Current3.21 remains modified and running; rollback creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened. ZIP packaging independently checks inventory/content/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ["MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"]:
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; DROPDOWN_UI=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
