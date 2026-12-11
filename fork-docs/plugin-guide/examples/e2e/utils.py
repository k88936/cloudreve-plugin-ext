"""Shared harness for Cloudreve plugin e2e tests.

Each test keeps its own PEP 723 dependency block and scenario. This module owns
the reusable parts: building the fork image, starting an ephemeral pod, the
admin API client, and browser session setup.

No host directories are mounted into the pod. Containers are removed by
Environment.stop().
"""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

import requests

E2E_DIR = Path(__file__).resolve().parent
REPO = E2E_DIR.parents[3]
ASSETS_ZIP = REPO / "application" / "statics" / "assets.zip"
DOCKERFILE = E2E_DIR / "Dockerfile"
IMAGE = "localhost/cloudreve-plugin-e2e:latest"

DEFAULT_EMAIL = "e2e-admin@example.test"
DEFAULT_PASSWORD = "e2e-password-change-me"
DEFAULT_CORE_PORT = 5212
DEFAULT_POSTGRES_PORT = 55432


def run(
    *command: str | Path,
    cwd: Path | None = None,
    env: dict[str, str] | None = None,
    capture: bool = False,
    check: bool = True,
) -> subprocess.CompletedProcess[str]:
    printable = " ".join(str(part) for part in command)
    print(f"+ {printable}", flush=True)
    return subprocess.run(
        [str(part) for part in command],
        cwd=cwd,
        env=env,
        text=True,
        capture_output=capture,
        check=check,
    )


def podman(*args: str | Path, **kwargs: object) -> subprocess.CompletedProcess[str]:
    return run("podman", *args, **kwargs)


def ensure_commands() -> None:
    for command in ("podman", "go", "npm", "zip"):
        if shutil.which(command) is None:
            raise RuntimeError(f"required command not found: {command}")


def build_plugin(example_dir: Path) -> None:
    print(f"Building plugin in {example_dir}", flush=True)
    run("./build.sh", cwd=example_dir)


def build_frontend_assets() -> None:
    # Plugins only need the host's plugin loader page. Reuse the existing
    # ignored assets.zip unless the caller explicitly wants a frontend rebuild.
    if ASSETS_ZIP.is_file() and os.environ.get("E2E_REBUILD_ASSETS") != "1":
        print("Reusing application/statics/assets.zip", flush=True)
        return

    assets = REPO / "assets"
    if not (assets / "node_modules").is_dir():
        run("npm", "ci", "--no-audit", "--no-fund", cwd=assets)
    run("npm", "run", "build", cwd=assets)

    ASSETS_ZIP.parent.mkdir(parents=True, exist_ok=True)
    ASSETS_ZIP.unlink(missing_ok=True)
    run("zip", "-qr", ASSETS_ZIP, "assets/build", cwd=REPO)


def build_core_image() -> None:
    build_frontend_assets()

    print("Building the Cloudreve binary and e2e image", flush=True)
    with tempfile.TemporaryDirectory(prefix="cloudreve-plugin-e2e-image-") as tmp:
        context = Path(tmp)
        env = os.environ.copy()
        env["CGO_ENABLED"] = "0"
        run(
            "go",
            "build",
            "-trimpath",
            "-o",
            context / "cloudreve",
            ".",
            cwd=REPO,
            env=env,
        )
        podman(
            "build",
            "--network=host",
            "-t",
            IMAGE,
            "-f",
            DOCKERFILE,
            context,
        )


def ensure_chromium() -> None:
    print("Ensuring Playwright Chromium is available", flush=True)
    run(sys.executable, "-m", "playwright", "install", "chromium")


def session_script(login: dict[str, object]) -> str:
    """Build an init script that injects a logged-in Cloudreve session."""
    user = login["user"]
    token = login["token"]
    if not isinstance(user, dict) or not isinstance(token, dict):
        raise RuntimeError(f"unexpected login payload: {login!r}")
    uid = user.get("id")
    if not isinstance(uid, str) or not uid:
        raise RuntimeError(f"login payload has no user id: {login!r}")
    state = {
        "current": uid,
        "sessions": {uid: {"user": user, "token": token, "settings": {}}},
        "anonymousSettings": {},
    }
    return (
        "localStorage.setItem("
        f"'cloudreve_session', {json.dumps(json.dumps(state, separators=(',', ':'))) }"
        ");"
    )


class API:
    def __init__(self, server: str) -> None:
        self.server = server
        self.token = ""

    def _headers(self, extra: dict[str, str] | None = None) -> dict[str, str]:
        headers = dict(extra or {})
        if self.token:
            headers["Authorization"] = f"Bearer {self.token}"
        return headers

    def call(self, method: str, path: str, **kwargs: object) -> object:
        response = requests.request(
            method,
            f"{self.server}{path}",
            headers=self._headers(kwargs.pop("headers", None)),
            timeout=30,
            **kwargs,
        )
        response.raise_for_status()
        payload = response.json()
        if not isinstance(payload, dict) or payload.get("code") != 0:
            raise RuntimeError(f"{method} {path} failed: {payload!r}")
        return payload.get("data")

    def raw(self, method: str, path: str) -> requests.Response:
        response = requests.request(
            method,
            f"{self.server}{path}",
            headers=self._headers(),
            timeout=30,
        )
        response.raise_for_status()
        return response

    def register_user(
        self,
        email: str,
        password: str = DEFAULT_PASSWORD,
    ) -> object:
        return self.call(
            "POST",
            "/api/v4/user",
            json={"email": email, "password": password, "language": "en-US"},
        )

    def register_admin(
        self,
        email: str = DEFAULT_EMAIL,
        password: str = DEFAULT_PASSWORD,
    ) -> None:
        self.register_user(email, password)

    def create_file(self, uri: str, file_type: str = "file") -> object:
        return self.call(
            "POST",
            "/api/v4/file/create",
            json={"uri": uri, "type": file_type},
        )

    def admin_users(self, status: str = "active") -> list[dict[str, object]]:
        data = self.call(
            "POST",
            "/api/v4/admin/user",
            json={
                "page": 1,
                "page_size": 100,
                "conditions": {"user_status": status},
            },
        )
        if not isinstance(data, dict) or not isinstance(data.get("users"), list):
            raise RuntimeError(f"unexpected admin user list: {data!r}")
        return data["users"]

    def login(
        self,
        email: str = DEFAULT_EMAIL,
        password: str = DEFAULT_PASSWORD,
    ) -> dict[str, object]:
        data = self.call(
            "POST",
            "/api/v4/session/token",
            json={"email": email, "password": password},
        )
        if not isinstance(data, dict) or not isinstance(data.get("token"), dict):
            raise RuntimeError(f"unexpected login response: {data!r}")
        self.token = str(data["token"]["access_token"])
        return data

    def install_plugin(self, archive: Path, enable: bool = True) -> dict[str, object]:
        with archive.open("rb") as file:
            data = self.call(
                "POST",
                "/api/v4/admin/plugin",
                files={"file": (archive.name, file, "application/gzip")},
                data={"enable": "true"} if enable else {},
            )
        if not isinstance(data, dict):
            raise RuntimeError(f"unexpected install response: {data!r}")
        return data

    def discover(self) -> list[dict[str, object]]:
        data = self.call("GET", "/api/v4/plugin/discovery")
        if not isinstance(data, dict):
            raise RuntimeError(f"unexpected discovery response: {data!r}")
        plugins = data.get("plugins")
        if not isinstance(plugins, list):
            raise RuntimeError(f"unexpected discovery plugins: {plugins!r}")
        return plugins

    def set_plugin_enabled(self, plugin_id: str, enabled: bool) -> object:
        return self.call(
            "PATCH",
            f"/api/v4/admin/plugin/{plugin_id}",
            json={"enabled": enabled},
        )

    def uninstall(self, plugin_id: str) -> None:
        self.call("DELETE", f"/api/v4/admin/plugin/{plugin_id}")


class Environment:
    """Ephemeral Cloudreve + Postgres pod using the host network."""

    def __init__(
        self,
        name: str | None = None,
        core_port: int = DEFAULT_CORE_PORT,
        postgres_port: int = DEFAULT_POSTGRES_PORT,
    ) -> None:
        self.pod = name or f"cloudreve-plugin-e2e-{os.getpid()}"
        self.postgres = f"{self.pod}-postgres"
        self.core = f"{self.pod}-core"
        self.server = f"http://127.0.0.1:{core_port}"
        self.core_port = core_port
        self.postgres_port = postgres_port
        self.api: API | None = None
        self.failed = False

    def start(self) -> None:
        print("Starting ephemeral Cloudreve + Postgres pod", flush=True)
        podman("pod", "create", "--name", self.pod, "--network=host")
        podman(
            "run",
            "--detach",
            "--pod",
            self.pod,
            "--name",
            self.postgres,
            "--image-volume",
            "ignore",
            "-e",
            "POSTGRES_USER=cloudreve",
            "-e",
            "POSTGRES_DB=cloudreve",
            "-e",
            "POSTGRES_HOST_AUTH_METHOD=trust",
            "docker.io/library/postgres:17",
            "-c",
            f"port={self.postgres_port}",
        )
        self.wait_for_postgres()
        podman(
            "run",
            "--detach",
            "--pod",
            self.pod,
            "--name",
            self.core,
            "--image-volume",
            "ignore",
            "-e",
            "CR_CONF_Database.Type=postgres",
            "-e",
            "CR_CONF_Database.Host=127.0.0.1",
            "-e",
            "CR_CONF_Database.User=cloudreve",
            "-e",
            "CR_CONF_Database.Name=cloudreve",
            "-e",
            f"CR_CONF_Database.Port={self.postgres_port}",
            IMAGE,
        )
        print(f"Cloudreve endpoint: {self.server}", flush=True)
        self.wait_for_core()
        self.api = API(self.server)

    def wait_for_postgres(self) -> None:
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            result = podman(
                "exec",
                self.postgres,
                "pg_isready",
                "-p",
                str(self.postgres_port),
                "-U",
                "cloudreve",
                "-d",
                "cloudreve",
                capture=True,
                check=False,
            )
            if result.returncode == 0:
                print("Postgres is ready", flush=True)
                return
            time.sleep(1)
        raise TimeoutError("Postgres did not become ready")

    def wait_for_core(self) -> None:
        deadline = time.monotonic() + 120
        last_error: Exception | None = None
        while time.monotonic() < deadline:
            try:
                response = requests.get(f"{self.server}/api/v4/site/ping", timeout=2)
                response.raise_for_status()
                payload = response.json()
                if payload.get("code") == 0:
                    print(f"Cloudreve is ready: {payload.get('data')}", flush=True)
                    return
                last_error = RuntimeError(f"ping returned {payload!r}")
            except Exception as error:  # noqa: BLE001 - readiness probe
                last_error = error
            time.sleep(1)
        raise TimeoutError(f"Cloudreve did not become ready: {last_error}")

    def psql(self, sql: str) -> str:
        result = podman(
            "exec",
            self.postgres,
            "psql",
            "-p",
            str(self.postgres_port),
            "-U",
            "cloudreve",
            "-d",
            "cloudreve",
            "-Atc",
            sql,
            capture=True,
        )
        return result.stdout.strip()

    def dump_logs(self, extra_paths: list[tuple[str, str]] | None = None) -> None:
        for name in (self.core, self.postgres):
            print(f"--- podman logs {name} ---", flush=True)
            subprocess.run(
                ["podman", "logs", name],
                text=True,
                stdout=sys.stderr,
                stderr=subprocess.DEVNULL,
                check=False,
            )
        for container, path in extra_paths or []:
            print(f"--- {container}:{path} ---", flush=True)
            subprocess.run(
                ["podman", "exec", container, "cat", path],
                text=True,
                stdout=sys.stderr,
                stderr=subprocess.DEVNULL,
                check=False,
            )

    def stop(self) -> None:
        if shutil.which("podman") is None:
            return
        podman("pod", "rm", "--force", self.pod, check=False)
