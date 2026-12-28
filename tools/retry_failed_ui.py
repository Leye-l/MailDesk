"""Rerun failed local QA cases, preserving the original failed attempts."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import subprocess
import sys
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("summary", type=Path)
    parser.add_argument(
        "--reason",
        default="Rerun failed local QA after investigating and correcting its recorded failure",
    )
    args = parser.parse_args()
    file = args.summary.resolve(strict=True)
    report = json.loads(file.read_text(encoding="utf-8"))
    initial = hashlib.sha256((ROOT / "MailDesk.exe").read_bytes()).hexdigest()
    if report["sha256"] != initial:
        raise SystemExit("Candidate changed; run the full suite")
    env = dict(
        os.environ,
        GOWORK="off",
        GOPROXY="off",
        GOTOOLCHAIN="local",
        PYTHONUTF8="1",
        PYTHONIOENCODING="utf-8",
    )
    for index, suite in enumerate(report["suites"]):
        if suite["exit"] == 0:
            continue
        command = [sys.executable, *suite["command"][1:]]
        start = time.monotonic()
        proc = subprocess.run(
            command,
            cwd=ROOT,
            env=env,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=800,
            check=False,
        )
        (file.parent / (suite["name"] + "-retry.log")).write_text(
            proc.stdout + proc.stderr, encoding="utf-8"
        )
        previous = {key: value for key, value in suite.items() if key != "attempts"}
        updated = {
            **suite,
            "exit": proc.returncode,
            "seconds": round(time.monotonic() - start, 2),
            "attempts": [*suite.get("attempts", []), previous],
            "retryReason": args.reason,
        }
        report["suites"][index] = updated
        file.write_text(
            json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8"
        )
        print(suite["name"], "exit=" + str(proc.returncode), flush=True)
        print(proc.stdout, flush=True)
        if proc.returncode:
            print(proc.stderr, flush=True)
            raise SystemExit(proc.returncode)
    if hashlib.sha256((ROOT / "MailDesk.exe").read_bytes()).hexdigest() != initial:
        raise SystemExit("Candidate changed while verifying")
    print("ALL_CASES_PASS=" + str(len(report["suites"])))


if __name__ == "__main__":
    main()
