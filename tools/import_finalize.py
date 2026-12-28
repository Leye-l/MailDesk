"""Finalize row-count-unbounded credential import and reversible release evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.17"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "WINDOWS RESOURCES", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "CREDENTIAL IMPORT ENGINE", "CREDENTIAL IMPORT UI", "ACCOUNT IMPORT UNIT", "ACCOUNTS UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE CREDENTIAL IMPORT"]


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
        ("importEngine", "qa-results/credential-import-engine/result.json", 5),
        ("importUI", "qa-results/credential-import-ui-v318/report.json", 7),
    ]:
        value = read(file)
        assert value["status"] == "PASS" and value["sha256"] == digest
        assert len(value["cases"]) == count and all(c["status"] == "PASS" for c in value["cases"])
        reports[name] = value
    rollback = read("qa-results/rollback-result.json")
    assert rollback["byte_identical"] and rollback["modified_sha256"] == digest
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v317.exe")
    for manifest, folder in [("source.sha256", ROOT), ("baseline.sha256", BASE), ("rollback.sha256", ROOT)]:
        for line in (ROOT / manifest).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-credential-import.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and live["previewPassedFormer100Limit"] and live["syntheticPreviewRows"] == 137 and not live["credentialImportSubmitted"] and not live["authenticationAttempted"] and not live["customerDataCleared"] and not live["mailSubmitted"]
    changed = [
        "MailboxDialog credential import no longer has a100-row total cap.2MiB UTF8/file and per-record validation remain independent. Files are inspected/deduplicated globally, preserve original line numbers, then sequentially submitted in20-valid-unique-row bounded batches with frozen options.",
        "accountImport planning/progress merges exact confirmed receipts, counts local invalid/duplicate rows across the whole file, bounds preview/result DOM to100 displayed rows without truncating processing, and strips password placeholders from transmitted batches. Credential payloads remain transient memory only and are cleared after processing/finish/unmount.",
        "Pause waits for the current batch receipt and stops subsequent batches. Resume only sends never-started batches. Lost/malformed/5xx receipts stop with unconfirmed row numbers, never auto-retry that batch, and never count it as confirmed success/failure; previous completed batches persist.",
        "credential_management.go removes only the import row-count refusal and replaces per-row goroutines with a fixed maximum4-worker pool. Existing180s request timeout,2MiB bound, identity validation, CAS, storage and report schema remain. Cancellation explicitly reports unprocessed rows while retaining confirmed completed writes. Unrelated refresh, customer/template/task limits remain unchanged.",
        "Five synthetic engine groups verify101/257 full imports, large duplicate sets/original lines, bounded goroutines/cancellation/partial completion,2MiB and UTF8 boundaries/identity failures and unchanged refresh limit. Seven browser cases inspect batched totals, redaction, pause/resume/frozen options, uncertain non-replay and responsive/theme/text200 without real authentication or mail.",
        "Production upgrade preserves all pre-existing table data. Live UI only previews137 entirely synthetic rows beyond the former100 cap, verifies no-secret bounded preview and reloads without submitting import/auth/mail or clearing customers.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.18.0", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "reports": reports, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.18 - remove100-row credential import total cap", "", "Changed branches / fields:", *changed, ""]
    for field, name in [("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")]:
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.17 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        default_input = "Baseline/modified source and synthetic temporary database/browser/in-memory identity transport fixtures; rollback uses a new source copy/reverse patch/manifests; live verification previews137 fake rows then reloads without confirming import"
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else r.get("input", default_input)), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.17 source/resources/executable byte-identical to baseline. Current3.18 remains modified and running; rollback creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened. ZIP packaging independently checks inventory/content/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ["MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"]:
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; CREDENTIAL_IMPORT_UNBOUNDED_ROWS=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
