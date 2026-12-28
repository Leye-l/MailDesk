"""Finalize verified product-name gradient configuration and rollback evidence."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT.parent / "v3.15"
REQUIRED = ["BASELINE TESTS", "BASELINE CHECK", "FRONTEND TESTS", "FRONTEND BUILD", "WINDOWS RESOURCES", "MODIFIED BUILD", "VET", "HOVER CAPABILITY", "MODIFIED TESTS", "MODIFIED CHECK", "GRADIENT ENGINE", "GRADIENT UI", "EDITABLE TEMPLATE ENGINE", "EDITABLE TEMPLATE UI", "TASK RULES UI", "MULTILINE USABILITY UI", "ROLLBACK", "LOCAL UPGRADE", "LIVE GRADIENT TEMPLATE"]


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
        ("gradientEngine", "qa-results/gradient-engine/result.json", 6),
        ("gradientUI", "qa-results/template-gradient-ui-v316/report.json", 7),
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
    assert sha(BASE / "MailDesk.exe") == read("qa-results/baseline.json")["baseline_exe_sha256"] == sha(Path(rollback["restored"]) / "MailDesk-v315.exe")
    for manifest, folder in [("source.sha256", ROOT), ("baseline.sha256", BASE), ("rollback.sha256", ROOT)]:
        for line in (ROOT / manifest).read_text().splitlines():
            expected, file = line.split(maxsplit=1)
            assert sha(folder / file) == expected, file
    upgrade, live = read("qa-results/upgrade-result.json"), read("qa-results/live-gradient-template.json")
    assert upgrade["status"] == live["status"] == "PASS" and upgrade["sha256"] == live["sha256"] == digest
    assert upgrade["dataTablesUnchanged"] and live["databaseUnchanged"] and live["gradientPreview"] and live["reloadedOriginalStyle"] and live["distinctColors"] >= 2 and live["reloadedOriginalValues"] and not live["mailSubmitted"]
    changed = [
        "TemplateConfig.ProductStyle is optional with closed fields Mode,StartColor,EndColor,Direction,FontSize,Bold,Align. Nil omits the field and preserves original item/configuration/fingerprint behavior. Style is atomically validated/saved with canonical source and Values; SaveKey identity includes it.",
        "Only the first visible body product-name token receives a fixed block wrapper and plain per-Unicode-cluster color spans. Linear RGB interpolation matches JS/Go; LF stays br; subject/title/footer retain their existing semantics. No transparent glyph, background clip, arbitrary CSS, image or external dependency is used.",
        "Style panel offers original/solid/gradient, three presets and custom HEX values, horizontal per-character/vertical per-line/diagonal direction,12-48px size,bold/alignment. Default is original; style edits are dirty, keyboard-save/first-error-focus and leave guards remain. Removing source tokens retains the clear-style control.",
        "Write freezes ProductStyle into template metadata and strips it from Item; tasks continue to use rendered Item without additional parameter/style controls. Existing task snapshots and actual sending/authentication remain unchanged.",
        "Templates preview/copy and optional JSON editConfig.productStyle preserve style with canonical source and multiline Values. Import validates rendered equality before atomic save; old metadata/JSON remain compatible.",
        "Seven gradient browser cases independently inspect every cluster color, all three directions, visible text/Unicode preservation, solid/original switches, invalid-input non-submission, save/reopen/CAS,copy/export/import and selection-only task view. Seven multiline usability and seven legacy editable-template cases plus nine task-rule cases regress prior behavior.",
        "Production upgrade preserves every pre-existing table content. Live verification selects blue-purple only in a guarded browser, observes multiple visible colors, then reloads original style/values; no production template save/task/mail submission.",
    ]
    checks = [latest[n] for n in REQUIRED]
    summary = {"version": "3.16.0", "sha256": digest, "changedBranchesAndFields": changed, "suites": [{"name": r["label"], "exit": r["exit"], "seconds": r["seconds"]} for r in checks], "checks": checks, "reports": reports, "rollback": rollback, "localUpgrade": upgrade, "liveUI": live, "allAttemptsPreserved": "qa-results/commands.json"}
    (ROOT / "QA-SUMMARY.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2), encoding="utf-8")
    lines = ["MailDesk3.16 - configurable product-name gradient text", "", "Changed branches / fields:", *changed, ""]
    for field, name in [("MODIFIED_FILE", "MailDesk.exe"), ("DIFF_FILE", "DIFF_FILE.patch"), ("VERIFICATION", "VERIFICATION.txt"), ("ROLLBACK", "ROLLBACK.sh")]:
        lines.append(field + ": " + str(ROOT / name))
    lines += ["", "Baseline3.15 SHA256: " + sha(BASE / "MailDesk.exe"), "Modified SHA256: " + digest, "Shared CLI input senders.example.txt (literal):", (ROOT / "senders.example.txt").read_text().rstrip(), ""]
    for r in checks:
        default_input = "Baseline/modified source and synthetic temporary database/browser; rollback uses a new source copy/reverse patch/manifests; live gradient preview does not save and reloads original values"
        lines += [r["label"], "Working directory: " + r["cwd"], "Command: " + r["command"], "Input: " + ("Shared CLI sample above" if r["label"].endswith("CHECK") else r.get("input", default_input)), "Capture: " + r.get("capture", "Separate stdout/stderr"), "Literal stdout:", r["stdout"].rstrip() or "(empty)", "Literal stderr:", "(merged above, not separately captured)" if "merged" in r.get("capture", "") else r["stderr"].rstrip() or "(empty)", "Exit: " + str(r["exit"]), ""]
    lines += ["All command attempts are retained verbatim in qa-results/commands.json; latest required suites pass.", "Restored behavior/status: PASS", "Restored directory: " + rollback["restored"], "Restored3.15 source/resources/executable byte-identical to baseline. Current3.16 remains modified and running; rollback creates a new application copy, never rolls back the database.", "Backup: " + upgrade["backup"], "Current URL: " + upgrade["url"], "All four artifacts reopened. ZIP packaging independently checks inventory/content/CRC and executable mode."]
    (ROOT / "VERIFICATION.txt").write_text("\n".join(lines) + "\n", encoding="utf-8", newline="\n")
    for name in ["MailDesk.exe", "DIFF_FILE.patch", "VERIFICATION.txt", "ROLLBACK.sh"]:
        assert (ROOT / name).read_bytes()
    print("EVIDENCE_REOPENED=PASS; PRODUCT_GRADIENT=PASS; ROLLBACK=BYTE_IDENTICAL")


if __name__ == "__main__":
    main()
