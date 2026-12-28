"""Read historical source groups and preselect a task scope, never create/send."""
from pathlib import Path
import hashlib
import json
import os
import urllib.request
from urllib.parse import urlsplit
from playwright.sync_api import expect, sync_playwright
from local_upgrade import fingerprints

ROOT = Path(__file__).resolve().parents[1]


def main():
    upgrade = json.loads((ROOT / "qa-results/upgrade-result.json").read_text(encoding="utf-8"))
    origin = upgrade["url"].rstrip("/")
    database = Path(os.environ["APPDATA"]) / "MailDesk/desk-v3.sqlite"
    before = fingerprints(database)
    operations, forbidden, page_errors, previews = [], [], [], []

    def api(operation, payload):
        request = urllib.request.Request(origin + "/api/" + operation,
            data=json.dumps(payload).encode(), headers={"Origin": origin, "X-Maildesk": "3", "Content-Type": "application/json"})
        with urllib.request.urlopen(request, timeout=30) as reply:
            return json.load(reply)

    initial = api("customersList", {"Customers": {"Page": 1}})
    groups = initial["sourceQQGroups"]
    assert groups and all(isinstance(group["id"], str) and group["count"] > 0 for group in groups)
    chosen = next(group for group in groups if group["name"].strip() and group["count"] > 1)
    selected = api("customersList", {"Customers": {"SourceQQGroupID": chosen["id"], "Page": 1}})
    assert selected["sourceQQGroupID"] == chosen["id"] and selected["total"] == chosen["count"]
    assert selected["items"] and all(any(source["id"] == chosen["id"] for source in item["qqProfile"]["groups"]) for item in selected["items"])
    assert len({item["id"] for item in selected["items"]}) == len(selected["items"])
    audience = api("taskAudiencePreview", {"Task": {"AllCustomers": True, "SourceQQGroupID": chosen["id"], "LevelOrder": "level_desc", "SentPolicy": "unsent", "Goal": 10, "Page": 1, "PageSize": 10}})
    assert audience["sourceQQGroupID"] == chosen["id"] and audience["eligibleTotal"] <= chosen["count"]
    assert all(any(source["id"] == chosen["id"] for source in item["qqProfile"]["groups"]) for item in audience["items"])
    with sync_playwright() as pw:
        browser = pw.chromium.launch(channel="chrome", headless=True, args=["--disable-background-networking"])
        try:
            context = browser.new_context(viewport={"width": 1366, "height": 1100}, locale="zh-CN", service_workers="block", reduced_motion="reduce")
            page = context.new_page()
            page.on("pageerror", lambda error: page_errors.append(str(error)))
            page.on("dialog", lambda dialog: dialog.accept())

            def guard(route):
                if not route.request.url.startswith(origin + "/"):
                    forbidden.append("external")
                    return route.abort()
                path = urlsplit(route.request.url).path
                if path.startswith("/api/"):
                    operation = path.rsplit("/", 1)[-1]
                    operations.append(operation)
                    if operation not in {"home", "list", "groups", "customersList", "tasksList", "taskAudiencePreview"}:
                        forbidden.append(operation)
                        return route.abort()
                route.continue_()

            def response(reply):
                if reply.url.endswith("/api/taskAudiencePreview") and reply.ok:
                    request = reply.request.post_data_json["Task"]
                    value = reply.json()
                    previews.append({"sourceID": request.get("SourceQQGroupID"), "sourceReply": value.get("sourceQQGroupID"), "total": value.get("eligibleTotal"), "senders": value.get("eligibleSenderCount")})

            context.route("**/*", guard)
            page.on("response", response)
            page.goto(origin, wait_until="networkidle")
            page.get_by_role("button", name="客户管理", exact=True).click()
            expect(page.locator(".customer-table-heading")).to_contain_text("来源QQ群")
            expect(page.locator(".customer-source-name").first).to_be_visible()
            assert page.locator(".customer-source-name").first.inner_text().strip()
            source_select = page.get_by_label("筛选来源QQ群", exact=True)
            if not source_select.is_visible():
                page.get_by_role("button", name="筛选", exact=False).first.click()
            source_select.select_option(chosen["id"])
            expect(page.locator(".customer-active-filters")).to_contain_text(chosen["id"])
            jump = page.get_by_role("button", name="按此QQ群发信", exact=True)
            expect(jump).to_be_enabled()
            expect(page.locator(".customer-total strong")).to_have_text(str(selected["total"]))
            page.screenshot(path=str(ROOT / "qa-results/live-source-groups.png"), full_page=True)
            jump.click()
            dialog = page.get_by_role("dialog", name="新建发送任务", exact=True)
            expect(dialog).to_be_visible()
            expect(dialog.get_by_role("radio", name="按QQ群", exact=True)).to_be_checked()
            expect(dialog.get_by_label("目标来源QQ群", exact=True)).to_have_value(chosen["id"])
            expect(dialog.locator(".task-source-qq-selection")).to_contain_text(chosen["id"])
            expect(dialog.locator(".task-sender-summary")).not_to_contain_text("核对中")
            expect(dialog).to_contain_text(f"当前规则内 {audience['eligibleTotal']} 位客户。")
            assert any(value["sourceID"] == value["sourceReply"] == chosen["id"] and value["total"] == audience["eligibleTotal"] for value in previews)
            page.screenshot(path=str(ROOT / "qa-results/live-source-group-task.png"), full_page=True)
            # The preseeded form is clean; close without creating anything.
            dialog.get_by_role("button", name="取消", exact=True).click()
            expect(page.get_by_role("dialog")).to_have_count(0)
            assert not page_errors and not forbidden, (page_errors, forbidden)
            context.close()
        finally:
            browser.close()
    assert fingerprints(database) == before
    result = {"status": "PASS", "sha256": hashlib.sha256((ROOT / "MailDesk.exe").read_bytes()).hexdigest(),
        "url": upgrade["url"], "sourceColumnVisible": True, "historicalSourceNamesVisible": True,
        "sourceFilterMatches": True, "taskSourceSelectionMatches": True, "sourceGroupCount": len(groups),
        "selectedSource": chosen, "filteredCustomers": selected["total"], "eligibleUnsent": audience["eligibleTotal"],
        "eligibleSenderCount": audience["eligibleSenderCount"], "databaseUnchanged": True,
        "taskCreated": False, "credentialImportSubmitted": False, "authenticationAttempted": False,
        "customerDataCleared": False, "mailSubmitted": False, "operations": operations,
        "forbiddenOperations": forbidden, "pageErrors": page_errors}
    (ROOT / "qa-results/live-source-qq-group.json").write_text(json.dumps(result, ensure_ascii=False, indent=2), encoding="utf-8")
    print("LIVE_SOURCE_QQ_GROUP=PASS; HISTORICAL_GROUPS=" + str(len(groups)) + "; SOURCE_COLUMN=YES; FILTER=EXACT; TASK_SCOPE=EXACT; DATABASE_UNCHANGED=YES; CREATE=NO; AUTH=NO; CLEAR_CUSTOMERS=NO; SEND=NO")


if __name__ == "__main__":
    main()
