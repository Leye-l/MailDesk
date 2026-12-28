"""Record reproducible, offline release checks without touching live mailbox data."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import subprocess
import sys
import time
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
OUT = ROOT / "qa-results" / "commands.json"
ENV = dict(
    os.environ,
    GOWORK="off",
    GOPROXY="off",
    GOTOOLCHAIN="local",
    CGO_ENABLED="0",
    PYTHONUTF8="1",
    PYTHONIOENCODING="utf-8",
)


def run(label: str, args: list[str], cwd: Path = ROOT, timeout: int = 900):
    started = time.monotonic()
    process = subprocess.run(
        args,
        check=False,
        cwd=cwd,
        env=ENV,
        capture_output=True,
        encoding="utf-8",
        errors="replace",
        timeout=timeout,
    )
    entry = {
        "label": label,
        "utc": datetime.now(timezone.utc).isoformat(),
        "cwd": str(cwd),
        "argv": args,
        "command": subprocess.list2cmdline(args),
        "stdout": process.stdout,
        "stderr": process.stderr,
        "exit": process.returncode,
        "seconds": round(time.monotonic() - started, 3),
    }
    records = json.loads(OUT.read_text(encoding="utf-8")) if OUT.exists() else []
    records.append(entry)
    OUT.parent.mkdir(exist_ok=True, parents=True)
    OUT.write_text(json.dumps(records, ensure_ascii=False, indent=2), encoding="utf-8")
    print(label, "exit=" + str(process.returncode), flush=True)
    print(process.stdout, end="", flush=True)
    if process.stderr:
        print(process.stderr, end="", flush=True)
    if process.returncode:
        raise SystemExit(process.returncode)
    return entry


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("phase", choices=("baseline", "checks", "rollback"))
    args = parser.parse_args()
    if args.phase == "baseline":
        base = ROOT.parent / "v3.20"
        run("BASELINE TESTS", ["go", "test", "-count=1", "./app"], base)
        run(
            "BASELINE CHECK",
            [str(base / "MailDesk.exe"), "check", "senders.example.txt"],
            base,
        )
    elif args.phase == "checks":
        run("MODULES", ["go", "mod", "verify"])
        run("VET", ["go", "vet", "./app"])
        run("ACCOUNT IMPORT UNIT", ["node", "qa/account_import_test.mjs"])
        run("TASK FORM UNIT", ["node", "--test", "web/taskFormat.test.mjs"])
        run(
            "TEMPLATE TRANSFER UNIT",
            ["node", "--test", "web/templateTransfer.test.mjs"],
        )
        run(
            "CUSTOMER DELIVERY UNIT",
            ["node", "--test", "web/customerDelivery.test.mjs"],
        )
        run(
            "REQUEST GATE UNIT",
            ["node", "--test", "web/requestGate.test.mjs"],
        )
        run("AUTH STATE UNIT", ["node", "--test", "web/credentialState.test.mjs"])
        run("SMTP SETUP UNIT", ["node", "--test", "web/smtpSetup.test.mjs"])
        run("LIST WORKSPACE UNIT", ["node", "--test", "web/listWorkspace.test.mjs"])
        run("HOVER CAPABILITY", ["node", "tools/polish_css.mjs", "--check"])
        run(
            "MODIFIED TESTS",
            [
                "go",
                "test",
                "-count=1",
                "-shuffle=on",
                "-coverprofile=qa-results/coverage.out",
                "./app",
            ],
        )
        run(
            "MODIFIED CHECK",
            [str(ROOT / "MailDesk.exe"), "check", "senders.example.txt"],
        )
    else:
        before = hashlib.sha256((ROOT / "MailDesk.exe").read_bytes()).hexdigest()
        record = run("ROLLBACK", [r"C:\Program Files\Git\bin\bash.exe", "ROLLBACK.sh"])
        line = next(
            x for x in record["stdout"].splitlines() if x.startswith("RESTORED=")
        )
        folder = ROOT / line.split("=", 1)[1]
        restored = hashlib.sha256(
            (folder / "MailDesk-v320.exe").read_bytes()
        ).hexdigest()
        baseline = hashlib.sha256(
            (ROOT.parent / "v3.20" / "MailDesk.exe").read_bytes()
        ).hexdigest()
        if (
            restored != baseline
            or hashlib.sha256((ROOT / "MailDesk.exe").read_bytes()).hexdigest()
            != before
        ):
            raise SystemExit(
                "Rollback binary or modified release preservation mismatch"
            )
        (ROOT / "qa-results" / "rollback-result.json").write_text(
            json.dumps(
                {
                    "restored": str(folder),
                    "baseline_sha256": baseline,
                    "restored_sha256": restored,
                    "modified_sha256": before,
                    "byte_identical": True,
                },
                ensure_ascii=False,
                indent=2,
            ),
            encoding="utf-8",
        )
        print("RESTORED_BYTE_IDENTICAL=YES")
        print("MODIFIED_RELEASE_PRESERVED=YES")


if __name__ == "__main__":
    main()
