"""Rebuild or check V3 Windows x64 notices offline, using the release build tree."""

import argparse
import json
import os
import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
WEB = ROOT / "web"
OUTPUT = ROOT / "THIRD_PARTY.txt"
NOTICE = re.compile(
    r"(?:^|[_.-])(?:licen[cs]es?|notice|copyright|copying|patents)(?:[_.-]|$)",
    re.IGNORECASE,
)


def read(path):
    return path.read_text(encoding="utf-8-sig")


def add(notices, label, directory):
    files = sorted(
        p for p in directory.iterdir() if p.is_file() and NOTICE.search(p.name)
    )
    if not files:
        raise ValueError(f"No notice found for {label}")
    for path in files:
        body = read(path)
        if not body.strip():
            raise ValueError(f"Empty notice: {path}")
        notices.setdefault(body, []).append(f"{label} / {path.name}")


def go(*args):
    env = dict(
        os.environ,
        GOOS="windows",
        GOARCH="amd64",
        CGO_ENABLED="0",
        GOPROXY="off",
        GOWORK="off",
        GOTOOLCHAIN="local",
        GOFLAGS="",
    )
    return subprocess.check_output(
        ["go", *args], cwd=ROOT, env=env, encoding="utf-8"
    ).splitlines()


def backend(notices):
    root, version = go("env", "GOROOT", "GOVERSION")
    add(notices, f"Go runtime and standard library {version}", Path(root))
    vendor = Path(root) / "src/vendor"
    packages = go(
        "list",
        "-mod=readonly",
        "-deps",
        "-f",
        "{{if .Standard}}{{.ImportPath}}{{else if not .Module.Main}}"
        "{{.Module.Path}}|{{.Module.Version}}|{{.Module.Dir}}|"
        "{{if .Module.Replace}}replaced{{end}}{{end}}",
        "./app",
    )
    for line in read(vendor / "modules.txt").splitlines():
        if line.startswith("# "):
            name, number = line.split()[1:3]
            if any(
                p == "vendor/" + name or p.startswith("vendor/" + name + "/")
                for p in packages
            ):
                add(notices, f"{version} vendor: {name}@{number}", vendor / name)

    modules = sorted({p for p in packages if "|" in p})
    for row in modules:
        name, number, directory, replaced = row.split("|")
        if replaced or not number:
            raise ValueError(f"Check release source/version for {name}")
        add(notices, f"{name}@{number}", Path(directory))
        if (
            name == "github.com/AzureAD/microsoft-authentication-library-for-go"
            and read(ROOT / "LICENSE-MSAL.txt") != read(Path(directory) / "LICENSE")
        ):
            raise ValueError("LICENSE-MSAL.txt differs from the selected MSAL release")
    return len(modules)


def frontend(notices):
    packages = json.loads(read(WEB / "package-lock.json"))["packages"]
    if (
        packages[""]["dependencies"]
        != json.loads(read(WEB / "package.json"))["dependencies"]
    ):
        raise ValueError("web/package-lock.json does not match web/package.json")
    count = 0
    for key, locked in sorted(packages.items()):
        if not key or locked.get("dev"):
            continue
        directory = WEB / key
        if not directory.exists() and locked.get("optional"):
            continue
        package = json.loads(read(directory / "package.json"))
        name = key.rsplit("node_modules/", 1)[-1]
        version, license_id = locked["version"], locked["license"]
        if (package["name"], package["version"], package["license"]) != (
            name,
            version,
            license_id,
        ):
            raise ValueError(f"Installed package differs from lock: {key}")
        label = f"{name}@{version} ({license_id})"

        # The platform binding ships no text. Its parent release supplies both
        # the project license and third-party notices for the same source tree.
        if (
            name == "@rolldown/binding-win32-x64-msvc"
            and not (directory / "LICENSE").exists()
        ):
            directory = WEB / "node_modules/rolldown"
            parent = json.loads(read(directory / "package.json"))
            if any(
                package[k] != parent[k] for k in ("version", "repository", "license")
            ):
                raise ValueError("No matching Rolldown release for the native binding")
            label += f" via rolldown@{version}"
        add(notices, label, directory)

        if name == "dompurify":
            header = read(directory / "dist/purify.js").splitlines()[0]
            if not header.startswith(f"/*! @license DOMPurify {version} "):
                raise ValueError("Check DOMPurify distribution copyright header")
            notices.setdefault(header, []).append(f"{label} / dist/purify.js:1")
        count += 1
    return count


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="compare without writing")
    args = parser.parse_args()
    notices = {}
    modules, packages = backend(notices), frontend(notices)
    sections = [
        """MailDesk V3 | Third-party software notices | Windows x64

Sources: Go runtime, standard library and imported modules (go list -deps ./app);
installed non-dev web/package-lock.json entries, including build tools.
This is a superset of the components in the executable. Upstream notices may
also mention dependencies or platform variants not shipped with MailDesk.
Identical texts appear once, preceded by all their source references.
Generated offline with python -B tools/notices.py; verify with --check."""
    ]
    for body, labels in notices.items():
        sections.append("=" * 78 + "\n" + "\n".join(labels) + "\n\n" + body)
    data = ("\n\n".join(sections).rstrip("\n") + "\n").encode("utf-8")
    if args.check:
        if not OUTPUT.is_file() or OUTPUT.read_bytes() != data:
            raise SystemExit("THIRD_PARTY.txt is stale; run python -B tools/notices.py")
    else:
        OUTPUT.write_bytes(data)
    operation = "Verified" if args.check else "Wrote"
    print(
        f"{operation} {OUTPUT.name}: Go runtime + {modules} Go modules, "
        f"{packages} npm packages, {len(notices)} distinct texts"
    )


if __name__ == "__main__":
    main()
