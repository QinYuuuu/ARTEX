#!/usr/bin/env python3
"""Own the embedded database lifecycle; start.sh retains ARTEX's update loop."""

import fcntl
import json
import os
from pathlib import Path
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile
import time

PG_BIN = Path("/usr/lib/postgresql/16/bin")
STATE = Path("/app")
SOCKET = Path("/tmp/artex-postgres")
SKILLS = Path("/opt/artex/builtin-skills")


def signal_group(process, sig):
    try:
        os.killpg(process.pid, sig)
    except ProcessLookupError:
        pass  # The group can exit between poll() and killpg().


def prepare_state(state=STATE, skills=SKILLS):
    """Never replace an existing cluster, config, or user-maintained skills."""
    state.mkdir(parents=True, exist_ok=True)
    cluster = state / "postgres"
    config_path = state / "config.json"
    if cluster.exists():
        version = cluster / "PG_VERSION"
        if not version.is_file() or version.read_text().strip() != "16":
            raise RuntimeError("/app/postgres is not a complete PostgreSQL 16 cluster; migrate it explicitly")
        if not config_path.is_file():
            raise RuntimeError("existing database is missing /app/config.json; restore the matching config")
    if config_path.exists():
        config = json.loads(config_path.read_text())
        database = config.get("database", {})
        expected = {"host": "127.0.0.1", "port": 5432, "user": "artex", "dbname": "artex", "sslmode": "disable"}
        if database.get("dsn") or any(database.get(key) != value for key, value in expected.items()) or not database.get("password"):
            raise RuntimeError("config.json does not describe the embedded database; use the external image or migrate explicitly")
        if not isinstance(database["password"], str) or any(c in database["password"] for c in "\r\n\x00"):
            raise RuntimeError("invalid embedded database password")
    else:
        config = {"database": {"host": "127.0.0.1", "port": 5432, "user": "artex", "password": secrets.token_hex(32), "dbname": "artex", "sslmode": "disable"}, "skill_dir": str(state / "skills")}
        with tempfile.NamedTemporaryFile(mode="w", dir=state, delete=False) as output:
            json.dump(config, output, indent=2)
            output.write("\n")
            staging = Path(output.name)
        os.replace(staging, config_path)
    (state / "data").mkdir(exist_ok=True)
    if not (state / "skills").exists():
        staging = Path(tempfile.mkdtemp(prefix=".skills-", dir=state))
        try:
            shutil.copytree(skills, staging, dirs_exist_ok=True)
            staging.rename(state / "skills")
        finally:
            if staging.exists():
                shutil.rmtree(staging)
    return config["database"]["password"]


class Runtime:
    def __init__(self):
        self.stopping = False
        self.postgres = None
        self.app = None

    def stop_requested(self, _signal, _frame):
        self.stopping = True

    def run_setup(self, args, **kwargs):
        """Stop initialization promptly on SIGTERM instead of starting ARTEX."""
        process = subprocess.Popen(args, start_new_session=True, **kwargs)
        deadline = time.monotonic() + 60
        try:
            while process.poll() is None:
                if self.stopping or time.monotonic() >= deadline:
                    raise RuntimeError("database initialization interrupted or timed out")
                time.sleep(0.1)
            if process.returncode:
                raise RuntimeError(f"{Path(args[0]).name} failed (exit {process.returncode})")
        finally:
            if process.poll() is None:
                signal_group(process, signal.SIGTERM)
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    signal_group(process, signal.SIGKILL)
                    process.wait()

    def initialize(self, password):
        if (STATE / "postgres").exists():
            return
        staging = Path(tempfile.mkdtemp(prefix=".postgres-", dir=STATE))
        try:
            with tempfile.NamedTemporaryFile(mode="w") as password_file:
                password_file.write(password + "\n")
                password_file.flush()
                self.run_setup([str(PG_BIN / "initdb"), "-D", str(staging), "--username=artex", "--encoding=UTF8", "--locale=C.UTF-8", "--auth-local=peer", "--auth-host=scram-sha-256", "--pwfile=" + password_file.name])
            staging.rename(STATE / "postgres")
        finally:
            if staging.exists():
                shutil.rmtree(staging)

    def start_database(self):
        SOCKET.mkdir(mode=0o700, exist_ok=True)
        self.postgres = subprocess.Popen([str(PG_BIN / "postgres"), "-D", str(STATE / "postgres"), "-c", "listen_addresses=127.0.0.1", "-c", f"unix_socket_directories={SOCKET}"], start_new_session=True)
        deadline = time.monotonic() + 60
        while not self.stopping:
            if self.postgres.poll() is not None:
                raise RuntimeError("PostgreSQL exited before becoming ready")
            ready = subprocess.run([str(PG_BIN / "pg_isready"), "-h", str(SOCKET), "-U", "artex", "-d", "postgres", "-t", "1"], stdout=subprocess.DEVNULL, timeout=3)
            if ready.returncode == 0:
                break
            if time.monotonic() >= deadline:
                raise RuntimeError("PostgreSQL startup timed out")
            time.sleep(0.2)
        if self.stopping:
            return
        # The database can be missing if the very first startup was interrupted.
        query = subprocess.run([str(PG_BIN / "psql"), "-X", "-h", str(SOCKET), "-U", "artex", "-d", "postgres", "-At", "-c", "SELECT 1 FROM pg_database WHERE datname = 'artex'"], check=True, capture_output=True, text=True, timeout=5)
        if query.stdout.strip() != "1":
            self.run_setup([str(PG_BIN / "createdb"), "-h", str(SOCKET), "-U", "artex", "artex"])

    def shutdown(self):
        # Stop application writers first, then request a clean PostgreSQL fast shutdown.
        if self.app is not None and self.app.poll() is None:
            signal_group(self.app, signal.SIGTERM)
            try:
                self.app.wait(timeout=6)
            except subprocess.TimeoutExpired:
                signal_group(self.app, signal.SIGKILL)
                self.app.wait()
        if self.postgres is not None and self.postgres.poll() is None:
            self.postgres.send_signal(signal.SIGINT)
            self.postgres.wait(timeout=60)

    def run(self, args):
        if os.getuid() == 0:
            raise RuntimeError("the bundled image must run as UID/GID 10001; do not override its USER with root")
        if os.environ.get("ARTEX_PG_DSN"):
            raise RuntimeError("ARTEX_PG_DSN is for the external image; build with --target external")
        for key, value in {"ARTEX_CONFIG": "/app/config.json", "ARTEX_DATA_DIR": "/app/data", "ARTEX_SKILL_DIR": "/app/skills", "ARTEX_JWT_KEY_FILE": "/app/jwt.key"}.items():
            if os.environ.get(key, value) != value:
                raise RuntimeError(f"{key} must be {value} in the bundled image")
            os.environ[key] = value
        if os.environ.get("ARTEX_EXTRA_HOSTS") or os.environ.get("ARTEX_CA_DIR"):
            raise RuntimeError("the bundled image cannot modify /etc/hosts or system certificates; configure them when creating/building the container")
        while os.environ.get("ARTEX_WAIT_FOR_FILE") and not Path(os.environ["ARTEX_WAIT_FOR_FILE"]).is_file():
            if self.stopping:
                return 0
            time.sleep(0.2)
        STATE.mkdir(parents=True, exist_ok=True)
        lock = (STATE / ".runtime.lock").open("a")
        try:
            # Also protect first-time initialization across container PID namespaces.
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            password = prepare_state()
            self.initialize(password)
            if self.stopping:
                return 0
            self.start_database()
            if self.stopping:
                return 0
            self.app = subprocess.Popen(["/opt/artex/runtime/start.sh", "-data", "/app/data", *args], start_new_session=True)
            while not self.stopping:
                if self.postgres.poll() is not None:
                    raise RuntimeError("PostgreSQL exited; stopping ARTEX")
                if self.app.poll() is not None:
                    return self.app.returncode
                time.sleep(0.2)
            return 0
        finally:
            try:
                self.shutdown()
            finally:
                lock.close()


def main():
    runtime = Runtime()
    signal.signal(signal.SIGTERM, runtime.stop_requested)
    signal.signal(signal.SIGINT, runtime.stop_requested)
    try:
        return runtime.run(sys.argv[1:])
    except Exception as error:
        print(f"[artex-container] {error}", file=sys.stderr, flush=True)
        return 1


if __name__ == "__main__":
    sys.exit(main())
