"""Finalize source QQ group targeting and reversible release evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.19"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "WINDOWS RESOURCES", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "SOURCE QQ GROUP ENGINE", "SOURCE QQ GROUP UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE SOURCE QQ GROUP", "CUSTOMERS UI", "TASK RULES UI", "CONCURRENCY ENGINE"]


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
        ("sourceGroupEngine", "qa-results/source-qq-groups-engine/result.json", 7),
        ("sourceGroupUI", "qa-results/source-qq-groups-ui-v320/report.json", 7),
    ]:
        value = read(file)
        assert value["status"] == "PASS" and value["sha256"] == digest
        assert (count is None or len(value["cases"]) == count) and value["cases"] and all(c["status"] == "PASS" for c in value["cases"])
        if name == "sourceGroupUI":
            assert all(c["levelDigits50And999GeometricallyVisible"] and c["levelCellsNoOverflowOrOverlap"] for c in value["cases"])
        reports[name] = value
    assert latest["BASELINE TESTS"]["cwd"] == str(BASE) and latest["BASELINE CHECK"]["cwd"] == str(BASE)
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v319.exe")
    for manifest, folder in [("source.sha256", ROOT), ("baseline.sha256", BASE), ("rollback.sha256", ROOT)]:
        for line in (ROOT / manifest).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-source-qq-group.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and live["sourceColumnVisible"] and live["historicalSourceNamesVisible"] and live["sourceFilterMatches"] and live["taskSourceSelectionMatches"] and not live["taskCreated"] and not live["credentialImportSubmitted"] and not live["authenticationAttempted"] and not live["customerDataCleared"] and not live["mailSubmitted"]
    changed = [
        "Customers: a compact source QQ group column renders real qqProfile.groups names, with full multi-group details/IDs and explicit no-source state. Source-group filtering/chips/reset/selection scope and direct per-group task entry are distinct from manually maintained customer groups.",
        "customerRequest.SourceQQGroupID and taskRequest.SourceQQGroupID use a stable validated group ID, never a group name. Both list and audience APIs return sourceQQGroups{id,name,count}. SQL EXISTS applies source filtering before delivery-history policy, QQ-level ordering, Goal and pagination; multi-source customers remain unique, same-name group IDs stay distinct and unknown groups never widen to all customers.",
        "Task creation supports a source QQ group target and freezes the source group ID/name together with the existing recipient/sender/template snapshot in task_source_groups. Changing sources or names later does not rewrite existing task queues/rules; old tasks omit the new optional fields. Switching targets cancels stale preview requests and clears stale manual selections.",
        "The existing sender-pool capacity100 is raised consistently to10000 so the actual501-account workspace can create source-group tasks without silent truncation. Actual submission concurrency remains1-10, at most one in-flight message per sender; authorization checks/CAS/sending confirmation/recipient cap and retry behavior remain unchanged.",
        "Existing21348 QQ profiles already contain historical source names across33 distinct groups; the upgrade displays and filters these durable records without re-extraction, guessing, or modifying source data. New task_source_groups starts empty; all pre-existing table contents remain unchanged.",
        "Synthetic engine/responsive browser checks exercise overlapping memberships, same-name IDs, long/hostile labels, no-source/empty/unknown groups, intersection with customer groups, unsent/order/Goal, frozen task scope, legacy compatibility, stale-response rejection and501-sender draft creation. Live validation is read-only and never creates/starts a task, authenticates, clears customers or sends mail.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.20.0", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "reports": reports, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.20 - source QQ group column and task targeting", "", "Changed branches / fields:", *changed, ""]
    for field, name in [("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")]:
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.19 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        default_input = "Baseline/modified source and synthetic temporary database/browser/in-memory identity transport fixtures; rollback uses a new source copy/reverse patch/manifests; live verification reads historical group names and selects a source-group task scope without creating or starting any task"
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else r.get("input", default_input)), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.19 source/resources/executable byte-identical to baseline. Current3.20 remains modified and running; rollback creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened. ZIP packaging independently checks inventory/content/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ["MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"]:
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; SOURCE_QQ_GROUPS=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
