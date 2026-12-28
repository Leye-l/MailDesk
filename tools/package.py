"""Build the reversible source delta or pack a verified MailDesk release (Python 3.11)."""

import argparse
import hashlib
import json
import re
import shutil
import stat
import subprocess
import tempfile
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
ARCHIVE = ROOT / "MailDesk-3.21-win64.zip"
EXE = "MailDesk.exe"
COMMON = [
    "go.mod",
    "go.sum",
    "LICENSE-MSAL.txt",
    "README.md",
    "THIRD_PARTY.txt",
    "senders.example.txt",
    "test_ui.py",
]
ROLLBACK = ["baseline.sha256", "source.sha256", "DIFF_FILE.patch", "ROLLBACK.sh"]
EVIDENCE = ["qa-results/commands.json", "VERIFICATION.txt", "QA-SUMMARY.json", "rollback.sha256", "qa-results/dropdown-ui-v321/report.json", *ROLLBACK]
PREVIEWS = ["dropdown-source-groups", "dropdown-task", "dropdown-mobile"]


def sha(data):
    return hashlib.sha256(data).hexdigest()


def manifest(root, names):
    return "".join(
        f"{sha((root / n).read_bytes())}  {n}\n" for n in sorted(names)
    ).encode()


def sources(root):
    paths = {root / n for n in COMMON}
    for pattern in (
        "DESIGN-REVIEW.md",
        "app/*.go",
        "app/*.syso",
        "app/email_templates/*.html",
        "app/site/index.html",
        "app/site/*.svg",
        "app/site/assets/*.js",
        "app/site/assets/*.css",
        "web/*.vue",
        "web/*.html",
        "web/*.css",
        "web/*.js",
        "web/*.mjs",
        "web/.prettierrc.json",
        "web/package.json",
        "web/package-lock.json",
        "web/public/*.svg",
        "qa/*.py",
        "qa/*.mjs",
        "qa/*_test.go",
        "tools/*.py",
        "tools/*.mjs",
        "tools/MailDesk.ico",
        "tools/winres.json",
    ):
        paths.update(root.glob(pattern))
    result = []
    for path in sorted(paths):
        name = path.relative_to(root).as_posix()
        if name in {"qa/remember.py", "qa/redacted.py"}:
            continue  # Unregistered experiments are preserved in the workspace, not shipped.
        if (
            not path.is_file()
            or path.resolve() != path
            or not re.fullmatch(r"[a-zA-Z0-9_./-]+", name)
            or ".." in name
        ):
            raise ValueError(f"Bad or missing source: {name}")
        result.append(name)
    return sorted(result)


def prepare(original):
    if original == ROOT:
        raise ValueError("Provide the original 3.20 source, not the new release")
    with tempfile.TemporaryDirectory(prefix="maildesk-delta-") as work:
        for folder, source in (("baseline", original), ("modified", ROOT)):
            target = Path(work) / folder
            names = sources(source)
            for name in names:
                dest = target / name
                dest.parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(source / name, dest)
            checksum = manifest(target, names)
            if checksum != manifest(source, names):
                raise ValueError("Source changed during staging")
            output = "baseline.sha256" if folder == "baseline" else "source.sha256"
            (ROOT / output).write_bytes(checksum)
            print(folder, "files:", len(names), "manifest:", sha(checksum))
        result = subprocess.run(
            [
                "git",
                "-c",
                "core.autocrlf=false",
                "diff",
                "--no-index",
                "--binary",
                "--no-renames",
                "--",
                "baseline",
                "modified",
            ],
            cwd=work,
            stdout=subprocess.PIPE,
            check=False,
        )
        if result.returncode != 1 or not result.stdout.startswith(b"diff --git "):
            raise ValueError(f"Expected a git delta, got exit={result.returncode}")
        (ROOT / "DIFF_FILE.patch").write_bytes(result.stdout)
        print("diff bytes:", len(result.stdout), "sha256:", sha(result.stdout))
    (ROOT / "rollback.sha256").write_bytes(manifest(ROOT, ROLLBACK))


def pack():
    source = sources(ROOT)
    if (
        manifest(ROOT, source) != (ROOT / "source.sha256").read_bytes()
        or manifest(ROOT, ROLLBACK) != (ROOT / "rollback.sha256").read_bytes()
    ):
        raise ValueError("Run --prepare and repeat verification after source changes")
    digest = sha((ROOT / EXE).read_bytes())
    summary = json.loads((ROOT / "QA-SUMMARY.json").read_text(encoding="utf-8"))
    if (
        summary["sha256"] != digest
        or not summary["suites"]
        or any(s["exit"] != 0 for s in summary["suites"])
        or digest not in (ROOT / "VERIFICATION.txt").read_text(encoding="utf-8").lower()
    ):
        raise ValueError("QA record is missing or does not match the candidate")
    images = ["previews/" + s + ".png" for s in PREVIEWS]
    names = sorted([EXE, *source, *EVIDENCE, *images])
    with tempfile.TemporaryDirectory(dir=ROOT, prefix=".pack-") as temp:
        dest = Path(temp) / ARCHIVE.name
        with zipfile.ZipFile(dest, "w") as archive:
            for name in names:
                src = ROOT / name
                if src.resolve() != src or not src.is_file() or not src.stat().st_size:
                    raise ValueError(name)
                entry = zipfile.ZipInfo(name)
                entry.create_system = 3
                mode = 0o755 if name in (EXE, "ROLLBACK.sh") else 0o644
                entry.external_attr = (stat.S_IFREG | mode) << 16
                archive.writestr(
                    entry, src.read_bytes(), zipfile.ZIP_DEFLATED, compresslevel=9
                )
        with zipfile.ZipFile(dest) as archive:
            if archive.testzip() is not None or archive.namelist() != names:
                raise ValueError("ZIP inventory/CRC mismatch")
            for name in names:
                if archive.read(name) != (ROOT / name).read_bytes():
                    raise ValueError("ZIP mismatch: " + name)
        dest.replace(ARCHIVE)
    sums = manifest(ROOT, [EXE, ARCHIVE.name])
    (ROOT / "SHA256SUMS.txt").write_bytes(sums)
    print("ZIP verified:", len(names), "files;", ARCHIVE.stat().st_size, "bytes")
    print(sums.decode(), end="")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    options = parser.add_mutually_exclusive_group(required=True)
    options.add_argument("--prepare", metavar="BASELINE_SOURCE", type=Path)
    options.add_argument("--pack", action="store_true")
    args = parser.parse_args()
    if args.prepare:
        prepare(args.prepare.resolve(strict=True))
    else:
        pack()
