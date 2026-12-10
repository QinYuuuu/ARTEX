import fcntl
import json
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch

import entrypoint


class StateTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.state = self.root / "state"

    def prepare(self):
        return entrypoint.prepare_state(self.state)

    def test_first_boot_and_restart_preserve_config_and_user_skills(self):
        password = self.prepare()
        self.assertEqual(len(password), 64)
        config = self.state / "config.json"
        self.assertEqual(config.stat().st_mode & 0o777, 0o600)
        self.assertEqual(list((self.state / "skills").iterdir()), [])
        source = json.loads(config.read_text())["skill_git_source"]
        self.assertTrue(source["enabled"])
        self.assertEqual(source["url"], "https://github.com/QinYuuuu/ARTEX-skills.git")
        self.assertFalse(source["push_enabled"])
        # User changes and cached snapshots survive subsequent container starts.
        configured = json.loads(config.read_text())
        configured["skill_git_source"]["url"] = "https://example.invalid/skills.git"
        config.write_text(json.dumps(configured))
        before = config.read_bytes()
        (self.state / "skills" / "SKILL.md").write_text("user edit")
        cache = self.state / "skills" / ".git-sync"
        cache.mkdir()
        (cache / "current.json").write_text("snapshot metadata")
        (self.state / "postgres").mkdir()
        (self.state / "postgres" / "PG_VERSION").write_text("16\n")
        self.assertEqual(self.prepare(), password)
        self.assertEqual(config.read_bytes(), before)
        self.assertEqual((self.state / "skills" / "SKILL.md").read_text(), "user edit")
        self.assertEqual((cache / "current.json").read_text(), "snapshot metadata")
        self.assertTrue((self.state / "data").is_dir())

    def test_existing_config_does_not_silently_enable_git_sync(self):
        self.prepare()
        path = self.state / "config.json"
        config = json.loads(path.read_text())
        del config["skill_git_source"]
        path.write_text(json.dumps(config))
        before = path.read_bytes()
        self.prepare()
        self.assertEqual(path.read_bytes(), before)

    def test_cluster_is_never_reinitialized_or_given_new_credentials(self):
        self.prepare()
        cluster = self.state / "postgres"
        cluster.mkdir()
        for version in [None, "15", "17"]:
            if version:
                (cluster / "PG_VERSION").write_text(version)
            with self.assertRaisesRegex(RuntimeError, "PostgreSQL 16"):
                self.prepare()
        (cluster / "PG_VERSION").write_text("16")
        (self.state / "config.json").unlink()
        with self.assertRaisesRegex(RuntimeError, "missing.*config"):
            self.prepare()
        self.assertFalse((self.state / "config.json").exists())

    def test_external_config_is_not_overwritten(self):
        self.state.mkdir()
        config = self.state / "config.json"
        original = json.dumps({"database": {"dsn": "postgres://external/db"}})
        config.write_text(original)
        with self.assertRaisesRegex(RuntimeError, "external image"):
            self.prepare()
        self.assertEqual(config.read_text(), original)

    def test_interrupted_initialization_reuses_password(self):
        password = self.prepare()
        self.assertEqual(self.prepare(), password)
        self.assertFalse((self.state / "postgres").exists())

    def test_initialization_publishes_cluster_only_after_success(self):
        self.prepare()
        runtime = entrypoint.Runtime()
        def initialize(args):
            destination = Path(args[args.index("-D") + 1])
            self.assertFalse((self.state / "postgres").exists())
            password_file = Path(next(arg.split("=", 1)[1] for arg in args if arg.startswith("--pwfile=")))
            self.assertEqual(password_file.read_text(), "secret\n")
            (destination / "PG_VERSION").write_text("16")
        with patch.object(entrypoint, "STATE", self.state), patch.object(runtime, "run_setup", side_effect=initialize) as setup:
            runtime.initialize("secret")
            runtime.initialize("secret")
            self.assertEqual(setup.call_count, 1)
        self.assertEqual((self.state / "postgres" / "PG_VERSION").read_text(), "16")

    def test_failed_initialization_leaves_no_partial_cluster(self):
        self.prepare()
        runtime = entrypoint.Runtime()
        with patch.object(entrypoint, "STATE", self.state), patch.object(runtime, "run_setup", side_effect=RuntimeError("init failed")):
            with self.assertRaisesRegex(RuntimeError, "init failed"):
                runtime.initialize("secret")
        self.assertFalse((self.state / "postgres").exists())
        self.assertEqual(list(self.state.glob(".postgres-*")), [])


class LifecycleTests(unittest.TestCase):
    def test_shutdown_stops_writers_before_database(self):
        events = []
        runtime = entrypoint.Runtime()
        runtime.app = Mock(pid=100)
        runtime.app.poll.return_value = None
        runtime.app.wait.side_effect = lambda **kwargs: events.append("app stopped")
        runtime.postgres = Mock()
        runtime.postgres.poll.return_value = None
        runtime.postgres.send_signal.side_effect = lambda sig: events.append(sig)
        runtime.postgres.wait.side_effect = lambda **kwargs: events.append("db stopped")
        with patch.object(os, "killpg", side_effect=lambda pid, sig: events.append((pid, sig))):
            runtime.shutdown()
        self.assertEqual(events, [(100, signal.SIGTERM), "app stopped", signal.SIGINT, "db stopped"])

    def test_stuck_application_is_killed_before_database_shutdown(self):
        runtime = entrypoint.Runtime()
        runtime.app = Mock(pid=100)
        runtime.app.poll.return_value = None
        runtime.app.wait.side_effect = [subprocess.TimeoutExpired("app", 6), 0]
        with patch.object(os, "killpg") as kill:
            runtime.shutdown()
        self.assertEqual([call.args for call in kill.call_args_list], [(100, signal.SIGTERM), (100, signal.SIGKILL)])

    def test_stop_interrupts_initialization(self):
        runtime = entrypoint.Runtime()
        runtime.stopping = True
        process = Mock(pid=100)
        process.poll.return_value = None
        with patch.object(subprocess, "Popen", return_value=process), patch.object(os, "killpg") as kill:
            with self.assertRaisesRegex(RuntimeError, "interrupted"):
                runtime.run_setup(["initdb"])
        kill.assert_called_once_with(100, signal.SIGTERM)
        process.wait.assert_called_once()

    def test_database_exit_stops_application(self):
        runtime = entrypoint.Runtime()
        with tempfile.TemporaryDirectory() as temp, patch.dict(os.environ, {}, clear=True), patch.object(os, "getuid", return_value=10001), patch.object(entrypoint, "STATE", Path(temp)), patch.object(entrypoint, "prepare_state", return_value="password"), patch.object(runtime, "initialize"), patch.object(runtime, "shutdown") as stop:
            runtime.postgres = Mock()
            runtime.postgres.poll.return_value = 1
            with patch.object(runtime, "start_database"), patch.object(subprocess, "Popen"):
                with self.assertRaisesRegex(RuntimeError, "PostgreSQL exited"):
                    runtime.run([])
            stop.assert_called_once()

    def test_external_connection_requires_external_image(self):
        with patch.object(os, "getuid", return_value=10001), patch.dict(os.environ, {"ARTEX_PG_DSN": "postgres://external/db"}):
            with self.assertRaisesRegex(RuntimeError, "external"):
                entrypoint.Runtime().run([])

    def test_second_container_cannot_initialize_the_same_volume(self):
        with tempfile.TemporaryDirectory() as temp, patch.dict(os.environ, {}, clear=True), patch.object(os, "getuid", return_value=10001), patch.object(entrypoint, "STATE", Path(temp)), patch.object(entrypoint, "prepare_state") as prepare:
            with (Path(temp) / ".runtime.lock").open("a") as lock:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                with self.assertRaises(BlockingIOError):
                    entrypoint.Runtime().run([])
            prepare.assert_not_called()

    def test_exited_process_group_does_not_prevent_database_shutdown(self):
        runtime = entrypoint.Runtime()
        runtime.app = Mock(pid=100)
        runtime.app.poll.return_value = None
        runtime.postgres = Mock()
        runtime.postgres.poll.return_value = None
        with patch.object(os, "killpg", side_effect=ProcessLookupError):
            runtime.shutdown()
        runtime.postgres.send_signal.assert_called_once_with(signal.SIGINT)


if __name__ == "__main__":
    unittest.main()
