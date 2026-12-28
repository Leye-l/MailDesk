"""Finalize manual QQ level-worker input and reversible release evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.16"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "WINDOWS RESOURCES", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "QQ WORKERS ENGINE", "QQ WORKERS UI", "QQ PIPELINE ENGINE", "ROLLBACK", "LOCAL UPGRADE", "LIVE QQ WORKERS"]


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
        ("workersEngine", "qa-results/qq-workers-engine/result.json", 5),
        ("workersUI", "qa-results/qq-workers-ui-v317/report.json", 7),
    ]:
        value = read(file)
        assert value["status"] == "PASS" and value["sha256"] == digest
        assert len(value["cases"]) == count and all(c["status"] == "PASS" for c in value["cases"])
        reports[name] = value
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v316.exe")
    for manifest, folder in [("source.sha256", ROOT), ("baseline.sha256", BASE), ("rollback.sha256", ROOT)]:
        for line in (ROOT / manifest).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-qq-workers.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and live["manualInput"] and live["range"] == [1, 32] and live["default"] == 2 and not live["qqJobStarted"] and not live["mailSubmitted"]
    changed = [
        "QQGroups levelWorkers select becomes a manual number input with min1/max32/step1/default2, inline field-specific errors and accessible descriptions. qqLevelWorkers permits only ASCII decimal integer number/string values1..32, never silently clamps/coerces exponent/hex/null/boolean input.",
        "qq_roster.go defines defaultQQLevelWorkers2 and maxQQLevelWorkers32, accepts1..32 and preserves omitted/zero legacy API default2. Existing global150ms request admission interval, Retry-After/shared cooldown,10000-account limit, cache, identity checks, worker-loop and cancellation remain unchanged.",
        "Worker count freezes per job; active tasks disable input. Navigation preserves the next-run draft and reload restores the actual job options. Disabling level filtering does not block on irrelevant invalid worker text and submits minimum0/workers2 while preserving the next-run draft for reenabling.",
        "32 is an application configuration cap, not a measured LLBot or QQ capacity.150ms admission spacing is theoretically about6.7 starts/second including retries; concurrency is not requests/second or a guaranteed throughput gain. No production concurrency/load test or real extraction was run.",
        "Five synthetic backend test groups cover API range/type/default boundaries, actual bounded in-flight workers, global pacing,32-worker cancellation/drain and shared Retry-After. Seven browser cases cover exact1/8/32 payloads, invalid/no-clamp/no-start, filter-off recovery, frozen options, navigation/F5, responsive/themes/text200 with every QQ endpoint intercepted.",
        "Production upgrade preserves all pre-existing database tables. Live browser verification only types1/8/32 and invalid33, toggles filtering, restores2 and observes no extraction/save/mail API calls. Sending-task concurrency and all template features remain unchanged.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.17.0", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "reports": reports, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.17 - manual QQ level-worker input1..32/default2", "", "Changed branches / fields:", *changed, ""]
    for field, name in [("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")]:
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.16 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        default_input = "Baseline/modified source and synthetic temporary database/browser/loopback OneBot fixtures; rollback uses a new source copy/reverse patch/manifests; live input verification never starts a job and restores default2"
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else r.get("input", default_input)), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.16 source/resources/executable byte-identical to baseline. Current3.17 remains modified and running; rollback creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened. ZIP packaging independently checks inventory/content/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ["MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"]:
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; QQ_WORKERS_MANUAL_1_32=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
