"""Read the upgraded live import UI; never submit credentials or change data."""
from pathlib import Path
import hashlib
import json
import os
from urllib.parse import urlsplit
from playwright.sync_api import expect, sync_playwright
from local_upgrade import fingerprints

ROOT = Path(__file__).resolve().parents[1]


def main():
    upgrade = json.loads((ROOT / "qa-results/upgrade-result.json").read_text(encoding="utf-8"))
    origin = upgrade["url"].rstrip("/")
    database = Path(os.environ["APPDATA"]) / "MailDesk/desk-v3.sqlite"
    before = fingerprints(database)
    calls, forbidden, errors = [], [], []
    with sync_playwright() as pw:
        browser = pw.chromium.launch(channel="chrome", headless=True, args=["--disable-background-networking"])
        try:
            context = browser.new_context(viewport={"width": 1366, "height": 1100}, locale="zh-CN", service_workers="block")
            page = context.new_page()
            page.on("pageerror", lambda e: errors.append(str(e)))

            def guard(route):
                if not route.request.url.startswith(origin + "/"):
                    forbidden.append("external")
                    return route.abort()
                path = urlsplit(route.request.url).path
                if path.startswith("/api/"):
                    operation = path.rsplit("/", 1)[-1]
                    calls.append(operation)
                    if operation not in {"home", "list", "groups"}:
                        forbidden.append(operation)
                        return route.abort()
                route.continue_()

            context.route("**/*", guard)
            page.goto(origin, wait_until="networkidle")
            page.get_by_role("button", name="多账号导入", exact=True).click()
            dialog = page.get_by_role("dialog", name="多账号导入", exact=True)
            expect(dialog).to_contain_text("不限总条数，自动并发处理")
            expect(dialog.get_by_role("textbox", name="凭据列表", exact=True)).to_have_value("")
            expect(dialog.get_by_role("button", name="检查导入内容", exact=True)).to_be_visible()
            expect(dialog.get_by_role("button", name="确认导入", exact=True)).to_have_count(0)
            page.screenshot(path=str(ROOT / "qa-results/live-concurrency-ui.png"), full_page=True)
            dialog.get_by_role("button", name="取消", exact=True).click()
            expect(page.get_by_role("dialog")).to_have_count(0)
            assert not errors and not forbidden, (errors, forbidden)
            context.close()
        finally:
            browser.close()
    assert fingerprints(database) == before
    result = {
        "status": "PASS", "sha256": hashlib.sha256((ROOT / "MailDesk.exe").read_bytes()).hexdigest(),
        "url": upgrade["url"], "concurrentImportLabel": True, "emptyInput": True,
        "databaseUnchanged": True, "credentialImportSubmitted": False,
        "authenticationAttempted": False, "customerDataCleared": False, "mailSubmitted": False,
        "operations": calls, "forbiddenOperations": forbidden, "pageErrors": errors,
    }
    (ROOT / "qa-results/live-concurrency-ui.json").write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
    print("LIVE_CONCURRENCY_UI=PASS; CONCURRENT_IMPORT_LABEL=YES; EMPTY_INPUT=YES; DATABASE_UNCHANGED=YES; IMPORT=NO; AUTH=NO; CLEAR_CUSTOMERS=NO; SEND=NO")


if __name__ == "__main__":
    main()
