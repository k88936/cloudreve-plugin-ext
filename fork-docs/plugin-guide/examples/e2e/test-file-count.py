#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.11"
# dependencies = [
#   "playwright>=1.49",
#   "requests>=2.32",
# ]
# ///

"""E2E test for the 2-file-count demo plugin.

User story from examples/2-file-count/README.md:

    This plugin count every active user's files on this server, and display it
    on frontend. and can show delta since last count.

The test creates two active users with files, installs and enables the plugin,
verifies the API snapshot and delta, then verifies the user-facing tab with
Playwright.
"""

from __future__ import annotations

import os
import re
import signal
import tempfile
import time
from pathlib import Path

from playwright.sync_api import expect, sync_playwright

from utils import (
    API,
    E2E_DIR,
    Environment,
    build_core_image,
    build_plugin,
    ensure_chromium,
    session_script,
)

EXAMPLE = E2E_DIR.parent / "2-file-count"
ARCHIVE = EXAMPLE / "build" / "file_count.tar.gz"

PLUGIN_ID = "file_count"
PLUGIN_LABEL = "File Count"
SECOND_EMAIL = "e2e-user@example.test"
PASSWORD = "e2e-password-change-me"


def stop_on_signal(_signum: int, _frame: object) -> None:
    raise KeyboardInterrupt


def plugin_snapshot(api: API, count_now: bool = False) -> dict[str, object]:
    path = f"/api/v4/plugin/{PLUGIN_ID}/{'count' if count_now else 'status'}"
    response = api.raw("POST" if count_now else "GET", path)
    data = response.json()
    if not isinstance(data, dict):
        raise RuntimeError(f"unexpected plugin snapshot: {data!r}")
    return data


def find_user(users: list[dict[str, object]], email: str) -> dict[str, object]:
    for user in users:
        if user.get("email") == email:
            return user
    raise RuntimeError(f"active user not found: {email}")


def db_counts(environment: Environment) -> dict[int, int]:
    output = environment.psql(
        "SELECT user_id || '=' || files FROM plugin_file_count.file_count_users ORDER BY user_id"
    )
    result: dict[int, int] = {}
    for line in output.splitlines():
        if not line:
            continue
        user_id, files = line.split("=", 1)
        result[int(user_id)] = int(files)
    return result


def wait_for_snapshot(
    api: API,
    admin_email: str,
    admin_files: int,
    admin_delta: int,
) -> dict[str, object]:
    deadline = time.monotonic() + 30
    last: dict[str, object] | None = None
    while time.monotonic() < deadline:
        last = plugin_snapshot(api)
        users = last.get("users")
        if isinstance(users, list):
            try:
                admin = find_user(users, admin_email)
            except RuntimeError:
                time.sleep(0.5)
                continue
            if admin.get("files") == admin_files and admin.get("delta") == admin_delta:
                return last
        time.sleep(0.5)
    raise RuntimeError(f"plugin did not converge to {admin_files}/{admin_delta}: {last!r}")


def verify_user_page(
    environment: Environment,
    login: dict[str, object],
    admin_id: int,
    second_id: int,
    admin_email: str,
) -> None:
    ensure_chromium()

    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(headless=True)
        context = browser.new_context(viewport={"width": 1440, "height": 900})
        context.add_init_script(session_script(login))
        page = context.new_page()
        page.set_default_timeout(30_000)
        try:
            page.goto(f"{environment.server}/home", wait_until="domcontentloaded")

            tab = page.get_by_role("button", name=PLUGIN_LABEL)
            expect(tab).to_be_visible()
            tab.click()

            expect(page).to_have_url(re.compile(rf"/plugin/{re.escape(PLUGIN_ID)}$"))
            expect(page.get_by_role("heading", name=PLUGIN_LABEL)).to_be_visible()

            admin_row = page.get_by_test_id(f"file-count-row-{admin_id}")
            expect(admin_row).to_contain_text(admin_email)
            expect(admin_row.locator("td").nth(1)).to_have_text("4")
            expect(admin_row.locator("td").nth(2)).to_have_text("+1")

            second_row = page.get_by_test_id(f"file-count-row-{second_id}")
            expect(second_row).to_contain_text(SECOND_EMAIL)
            expect(second_row.locator("td").nth(1)).to_have_text("1")
            expect(second_row.locator("td").nth(2)).to_have_text("0")

            print("User page shows per-user counts and delta", flush=True)
        except Exception:
            screenshot = Path(tempfile.gettempdir()) / f"file-count-e2e-{os.getpid()}.png"
            page.screenshot(path=str(screenshot), full_page=True)
            print(f"Failure screenshot: {screenshot}", flush=True)
            raise
        finally:
            context.close()
            browser.close()


def main() -> None:
    build_plugin(EXAMPLE)
    if not ARCHIVE.is_file():
        raise RuntimeError(f"plugin build did not produce {ARCHIVE}")

    environment = Environment()
    api: API | None = None
    try:
        build_core_image()
        environment.start()
        api = environment.api
        if api is None:
            raise RuntimeError("environment did not create an API client")

        print("Registering the first user as administrator", flush=True)
        api.register_admin()
        login = api.login()
        admin_email = str(login["user"]["email"])

        print("Creating a second active user and files", flush=True)
        second_api = API(environment.server)
        second_api.register_user(SECOND_EMAIL, PASSWORD)
        second_api.login(SECOND_EMAIL, PASSWORD)

        api.create_file("cloudreve://my/e2e-admin-1.txt")
        api.create_file("cloudreve://my/e2e-admin-2.txt")
        second_api.create_file("cloudreve://my/e2e-user-1.txt")

        active = api.admin_users("active")
        admin = find_user(active, admin_email)
        second = find_user(active, SECOND_EMAIL)
        admin_id = int(admin["id"])
        second_id = int(second["id"])

        print("Installing and enabling the plugin", flush=True)
        state = api.install_plugin(ARCHIVE, enable=True)
        if state.get("id") != PLUGIN_ID or not state.get("enabled") or not state.get("running"):
            raise RuntimeError(f"plugin did not install and run: {state!r}")

        baseline = plugin_snapshot(api, count_now=True)
        baseline_users = baseline.get("users")
        if not isinstance(baseline_users, list):
            raise RuntimeError(f"unexpected baseline snapshot: {baseline!r}")
        baseline_admin = find_user(baseline_users, admin_email)
        baseline_second = find_user(baseline_users, SECOND_EMAIL)
        if baseline_admin.get("files") != 2 or baseline_second.get("files") != 1:
            raise RuntimeError(f"unexpected baseline counts: {baseline!r}")
        if db_counts(environment) != {admin_id: 2, second_id: 1}:
            raise RuntimeError("baseline counts were not written to the plugin database")

        print("Adding a file and counting again", flush=True)
        api.create_file("cloudreve://my/e2e-admin-3.txt")
        updated = plugin_snapshot(api, count_now=True)
        if not updated.get("has_previous"):
            raise RuntimeError(f"second count has no previous snapshot: {updated!r}")
        updated_users = updated.get("users")
        if not isinstance(updated_users, list):
            raise RuntimeError(f"unexpected updated snapshot: {updated!r}")
        updated_admin = find_user(updated_users, admin_email)
        updated_second = find_user(updated_users, SECOND_EMAIL)
        if updated_admin.get("files") != 3 or updated_admin.get("delta") != 1:
            raise RuntimeError(f"unexpected admin count/delta: {updated_admin!r}")
        if updated_second.get("files") != 1 or updated_second.get("delta") != 0:
            raise RuntimeError(f"unexpected second user count/delta: {updated_second!r}")
        if db_counts(environment) != {admin_id: 3, second_id: 1}:
            raise RuntimeError("updated counts were not written to the plugin database")

        print("Restarting the plugin to verify the previous count is read from the database", flush=True)
        api.set_plugin_enabled(PLUGIN_ID, False)
        api.create_file("cloudreve://my/e2e-admin-4.txt")
        api.set_plugin_enabled(PLUGIN_ID, True)
        restarted = wait_for_snapshot(api, admin_email, 4, 1)
        if not restarted.get("has_previous"):
            raise RuntimeError(f"restarted plugin has no previous snapshot: {restarted!r}")
        if db_counts(environment) != {admin_id: 4, second_id: 1}:
            raise RuntimeError("restarted counts were not written to the plugin database")

        verify_user_page(environment, login, admin_id, second_id, admin_email)
        print("E2E test passed", flush=True)
    except BaseException:
        environment.failed = True
        raise
    finally:
        if environment.failed:
            environment.dump_logs()
        if api is not None:
            try:
                api.uninstall(PLUGIN_ID)
            except Exception as error:  # noqa: BLE001 - best-effort cleanup
                print(f"Plugin uninstall during cleanup failed: {error}", flush=True)
        environment.stop()


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, stop_on_signal)
    try:
        main()
    except KeyboardInterrupt:
        raise SystemExit(130)
