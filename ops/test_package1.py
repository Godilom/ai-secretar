"""Package 1 acceptance, using only temporary profiles and generated keys."""
from contextlib import closing
import errno
import io
from pathlib import Path
import secrets
import sqlite3
import sys
import tempfile
import unittest
from types import SimpleNamespace
from unittest import mock

import manage
import protected_backup as pb


class RequiredTests(unittest.TestCase):
    def test_ci_covers_all_modules_and_protected_tests(self):
        workflow = (manage.ROOT / ".github/workflows/checks.yml").read_text()
        for module in manage.ALL_GO_MODULES.values():
            self.assertIn(module, next(line for line in workflow.splitlines() if "component: [" in line))
        self.assertIn("required_tests.py ops", workflow)
        self.assertIn("required_tests.py go", workflow)
        self.assertIn("required_tests.py flutter", workflow)
        self.assertIn("required_tests.py dpapi", workflow)

    def test_skips_and_empty_suites_fail(self):
        import required_tests as checks
        skipped = unittest.FunctionTestCase(lambda: self.skipTest("fixture"))
        with mock.patch("sys.stderr", io.StringIO()):
            self.assertFalse(checks.run_suite(unittest.TestSuite([skipped])))
            self.assertFalse(checks.run_suite(unittest.TestSuite()))
        with mock.patch("sys.stderr", io.StringIO()), mock.patch("sys.stdout", io.StringIO()):
            for events in ([], [{"Action": "pass", "Test": "A"}, {"Action": "skip", "Test": "B"}]):
                with self.assertRaises(RuntimeError):
                    checks.check_go(events)
            for events in ([], [{"type": "testDone", "result": "success"},
                                {"type": "testDone", "skipped": True}]):
                with self.assertRaises(RuntimeError):
                    checks.check_flutter(events)


class RecoveryTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix="aisec-package1-")
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.src = self.root / "source"
        self.dest = self.root / "restored"
        self.cfg = self.src / "instance.env"
        self.key = self.root / "independent.key"
        self.archive = self.root / "protected.aisec-backup"
        self.paths = ["core/secretary.db", "calendar/calendar.db", "telegram/telegram.db"]
        for i, name in enumerate(self.paths, 1):
            path = self.src / name
            path.parent.mkdir(parents=True)
            with closing(sqlite3.connect(path)) as db:
                db.execute("CREATE TABLE fixture(id TEXT PRIMARY KEY)")
                db.executemany("INSERT INTO fixture VALUES (?)", [(f"synthetic-{i}-{j}",) for j in range(i)])
                db.commit()
        self.cfg.write_text(
            "OWNER_LOGIN=fixture\nAGENT_API_KEY=" + secrets.token_hex(32) +
            "\nCALENDAR_API_KEY=" + secrets.token_hex(32) +
            "\nMAIL_CREDENTIALS_KEY=" + secrets.token_hex(32) +
            "\nTELEGRAM_SERVICE_KEY=" + secrets.token_hex(32) +
            "\nTELEGRAM_BOT_TOKEN=synthetic-only\nTELEGRAM_ADAPTER_URL=http://127.0.0.1:1\n"
            "MAIL_SEND_ENABLED=1\nMAIL_SYNC_ENABLED=1\n", encoding="utf-8-sig")
        self.key.write_text(secrets.token_hex(32), encoding="ascii")

    def cli(self, instance, *args):
        with mock.patch.object(sys, "argv", ["manage.py", "--instance", str(instance),
                        "--config", str(self.cfg), *map(str, args)]), \
                mock.patch.object(manage, "venv_python", return_value=Path(sys.executable)):
            manage.main()

    def test_no_plaintext_fallback(self):
        with mock.patch("sys.stderr", io.StringIO()), self.assertRaises((SystemExit, ValueError)):
            self.cli(self.src, "backup", self.archive)
        self.assertFalse(self.archive.exists())

    def test_cli_roundtrip_offline_and_repeat(self):
        before = {p: p.read_bytes() for p in [self.cfg, self.key, *(self.src / n for n in self.paths)]}
        self.cli(self.src, "backup", self.archive, "--key-file", self.key)
        self.assertTrue(self.archive.read_bytes().startswith(pb.MAGIC))
        self.assertNotIn(b"synthetic-only", self.archive.read_bytes())
        for dest in (self.dest, self.root / "second"):
            self.cli(dest, "restore", self.archive, "--key-file", self.key)
            for i, name in enumerate(self.paths, 1):
                with closing(sqlite3.connect((dest / name).as_uri() + "?mode=ro", uri=True)) as db:
                    self.assertEqual(db.execute("SELECT id FROM fixture ORDER BY id").fetchall(),
                                     [(f"synthetic-{i}-{j}",) for j in range(i)])
            self.assertTrue((dest / "core/restore.offline").is_file())
            self.assertTrue((dest / "telegram/restore.offline").is_file())
            args = SimpleNamespace(instance=dest, config=dest / "instance.env", web_dir=self.root)
            for conf in (manage.settings(args.config), manage.instance_env(args, dest / "stop")):
                self.assertEqual(conf["MAIL_SYNC_ENABLED"], "0")
                self.assertEqual(conf["MAIL_SEND_ENABLED"], "0")
                self.assertFalse(any(k.upper().startswith("TELEGRAM_") and k.upper() not in
                                     ("TELEGRAM_DB","TELEGRAM_ADAPTER_ADDR") for k in conf))
            args.config = self.cfg
            with self.assertRaises(ValueError):
                manage.instance_env(args, dest / "stop")
        restored = (self.dest / "core/secretary.db").read_bytes()
        with self.assertRaises(FileExistsError):
            pb.restore(self.archive, self.key, self.dest)
        self.assertEqual((self.dest / "core/secretary.db").read_bytes(), restored)
        for path, original in before.items():
            self.assertTrue(original == path.read_bytes(), path.name)

    def test_low_space_and_interrupted_publish(self):
        pb.backup(self.src, self.cfg, self.key, self.archive)
        original = self.archive.read_bytes()
        next_archive = self.root / "next"
        with mock.patch("file_security.shutil.disk_usage", return_value=SimpleNamespace(free=0)):
            with self.assertRaisesRegex(RuntimeError, "Insufficient"):
                pb.backup(self.src, self.cfg, self.key, next_archive)
            with self.assertRaisesRegex(RuntimeError, "Insufficient"):
                pb.restore(self.archive, self.key, self.dest)
        with mock.patch.object(pb.os, "fsync", side_effect=OSError(errno.ENOSPC, "disk full")):
            with self.assertRaises(OSError):
                pb.backup(self.src, self.cfg, self.key, next_archive)
        real_save = pb.save_new
        def fail_late(path, data):
            if ".aisec-restore-staging-" in str(path) and path.name == "instance.env":
                raise OSError(errno.ENOSPC, "disk full")
            real_save(path, data)
        with mock.patch.object(pb, "save_new", side_effect=fail_late):
            with self.assertRaises(OSError):
                pb.restore(self.archive, self.key, self.dest)
        self.assertFalse(self.dest.exists() or next_archive.exists())
        self.assertFalse(list(self.root.glob(".aisec-restore-staging-*")))
        self.assertFalse(list(self.root.glob(".next.*.tmp")))
        self.assertEqual(original, self.archive.read_bytes())
