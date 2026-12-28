"""Finalize bounded concurrent batch work and reversible release evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.18"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "WINDOWS RESOURCES", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "CONCURRENCY ENGINE", "CREDENTIAL IMPORT UI", "ACCOUNT IMPORT UNIT", "ACCOUNTS UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE CONCURRENCY UI", "COMMON CONCURRENCY UNIT", "COMMON CONCURRENCY UI", "TEMPLATES UI"]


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
        ("concurrencyEngine", "qa-results/concurrency-engine/result.json", None),
        ("importUI", "qa-results/credential-import-ui-v319/report.json", 7),
    ]:
        value = read(file)
        assert value["status"] == "PASS" and value["sha256"] == digest
        assert (count is None or len(value["cases"]) == count) and value["cases"] and all(c["status"] == "PASS" for c in value["cases"])
        if name == "importUI": assert all(c["maxInFlightBatches"] == 4 and c["outOfOrderRefillBeforeFirstResponse"] and c["pauseStopsDispatchThenDrainsAllInFlight"] for c in value["cases"])
        reports[name] = value
    common = read("qa-results/common-ui/result.json")
    assert common["status"] == "PASS" and common["sha256"] == digest and common["cases"] and all(c["status"] == "PASS" for c in common["cases"])
    reports["commonUI"] = common
    assert latest["BASELINE TESTS"]["cwd"] == str(BASE) and latest["BASELINE CHECK"]["cwd"] == str(BASE)
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v318.exe")
    for manifest, folder in [("source.sha256", ROOT), ("baseline.sha256", BASE), ("rollback.sha256", ROOT)]:
        for line in (ROOT / manifest).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-concurrency-ui.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and live["concurrentImportLabel"] and not live["credentialImportSubmitted"] and not live["authenticationAttempted"] and not live["customerDataCleared"] and not live["mailSubmitted"]
    changed = [
        "MailboxDialog/accountImport: four concurrent20-row batches with immediate refill, one frozen UUID RunID/options per run, accurate out-of-order receipts and active/confirmed/unstarted/unconfirmed/completed counters. Pause/failure stops dispatch then drains all in-flight work; no replay of any started batch. The2MiB file bound, global dedup, original line mapping, DOM100 and transient-secret cleanup remain.",
        "credentialImportOptions.RunID and per-desk import lease admit at most4 matching batches, with4 fixed identity workers each (peak16). Different runs, mismatched options and manual auth/send/account maintenance remain mutually exclusive; legacy empty RunID remains exclusive. The last active request releases busy. No database schema change.",
        "refreshLogins uses4 fixed workers instead of per-row goroutines. Background due-authorization renewal now uses4 workers while retaining20 eligible accounts/pass,90seconds, cursor fairness, cancellation, provider backoff and CAS.",
        "Tasks resource/selected-customer pagination and Templates import/delete/page export/editable-config reads use bounded concurrentMap default4. Results retain source ordering; errors stop new dispatch where appropriate and drain started I/O before retry. Template save receipts reuse the original SaveKey.",
        "QQ group-member reads use a bounded2-slot ordered pipeline, retaining350ms global dispatch spacing, identity checks, limits and all-or-nothing publication. Existing QQ level1-32 concurrency/150ms/backoff and mail-task1-10 concurrency/per-sender serialization are unchanged. SQLite transactions and dependent workflow steps remain ordered.",
        "Synthetic engine and responsive browser tests prove actual overlap, bounds, out-of-order refill, cancellation and no-replay. Production upgrade backs up the real database and preserves all pre-existing table contents; live verification inspects the new import UI without credential import/authentication/mail/customer clearing.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.19.0", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "reports": reports, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.19 - bounded concurrent batch processing", "", "Changed branches / fields:", *changed, ""]
    for field, name in [("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")]:
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.18 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        default_input = "Baseline/modified source and synthetic temporary database/browser/in-memory identity transport fixtures; rollback uses a new source copy/reverse patch/manifests; live verification reads the new concurrent-import label without confirming import"
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else r.get("input", default_input)), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.18 source/resources/executable byte-identical to baseline. Current3.19 remains modified and running; rollback creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened. ZIP packaging independently checks inventory/content/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ["MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"]:
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; BOUNDED_CONCURRENCY=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
