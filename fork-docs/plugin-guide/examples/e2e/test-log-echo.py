#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.11"
# dependencies = [
#   "playwright>=1.49",
#   "requests>=2.32",
# ]
# ///

from __future__ import annotations

import os
import re
import signal
import tempfile
import uuid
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

EXAMPLE = E2E_DIR.parent / "1-log-echo"
ARCHIVE = EXAMPLE / "build" / "log_echo.tar.gz"

PLUGIN_ID = "log_echo"
PLUGIN_LABEL = "Log Echo"
PLUGIN_LOG_PATH = "/tmp/log_echo.log"


def stop_on_signal(_signum: int, _frame: object) -> None:
    raise KeyboardInterrupt


def verify_user_page(environment: Environment, login: dict[str, object], api: API) -> None:
    ensure_chromium()
    marker = f"e2e-{uuid.uuid4().hex[:12]}"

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
            expect(page.get_by_text(f"File: {PLUGIN_LOG_PATH}", exact=True)).to_be_visible()

            log = page.locator("pre")
            expect(log).to_contain_text("plugin started")

            # The plugin only logs non-/log requests. Call its root through the
            # proxy, then wait for the UI's 5s poll to echo the unique marker.
            api.raw("GET", f"/api/v4/plugin/{PLUGIN_ID}/{marker}")
            expect(log).to_contain_text(marker, timeout=20_000)

            print("User page shows the live plugin log", flush=True)
        except Exception:
            screenshot = Path(tempfile.gettempdir()) / f"cloudreve-plugin-e2e-{os.getpid()}.png"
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

        print("Installing and enabling the plugin", flush=True)
        state = api.install_plugin(ARCHIVE, enable=True)
        if state.get("id") != PLUGIN_ID or not state.get("enabled") or not state.get("running"):
            raise RuntimeError(f"plugin did not install and run: {state!r}")

        plugins = api.discover()
        if not any(plugin.get("id") == PLUGIN_ID for plugin in plugins):
            raise RuntimeError(f"plugin is missing from discovery: {plugins!r}")

        verify_user_page(environment, login, api)
        print("E2E test passed", flush=True)
    except BaseException:
        environment.failed = True
        raise
    finally:
        if environment.failed:
            environment.dump_logs([(environment.core, PLUGIN_LOG_PATH)])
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
