"""A07. Real native processes, temporary profiles, no provider credentials."""
from contextlib import closing
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from threading import Thread, Event, Timer
import json
import os
from pathlib import Path
import secrets
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import unittest

import manage


def ports(n):
    sockets = [socket.socket() for _ in range(n)]
    try:
        for s in sockets:
            s.bind(("127.0.0.1", 0))
        return [s.getsockname()[1] for s in sockets]
    finally:
        for s in sockets:
            s.close()


def occupy(server, port):
    # Linux may still have TIME_WAIT connections from a previous scenario.
    # Match the native bind policy, then hold a real listening socket.
    if os.name != "nt":
        server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    server.bind(("127.0.0.1", port))
    server.listen()


class NativeRuntime(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory(prefix="aisec-p2-")
        cls.addClassCleanup(cls.tmp.cleanup)
        cls.root = Path(cls.tmp.name).resolve()
        cls.web = cls.root / "web"
        cls.web.mkdir()
        (cls.web / "index.html").write_text('<script src="flutter_bootstrap.js"></script>')
        (cls.web / "flutter_bootstrap.js").write_text("// fixture")
        cls.app = cls.root / "profile"
        cls.config = cls.root / "synthetic.env"
        cls.pid = cls.app / "supervisor.pid"
        cls.state = cls.app / "runtime.json"
        cls.cmd = [sys.executable, str(manage.ROOT / "ops/manage.py"), "--config", str(cls.config),
                   "--instance", str(cls.app), "--web-dir", str(cls.web)]
        cls.http, cls.cal, cls.agent, cls.ollama, cls.tg, cls.proxy = ports(6)
        cls.base = (f"OWNER_LOGIN=synthetic\nAGENT_API_KEY={secrets.token_hex(32)}\n"
                    f"CALENDAR_API_KEY={secrets.token_hex(32)}\nMAIL_CREDENTIALS_KEY={secrets.token_hex(32)}\n"
                    f"WEB_PORT={cls.http}\nNATIVE_AGENT_PORT={cls.agent}\nNATIVE_CALENDAR_PORT={cls.cal}\n"
                    f"OLLAMA_URL=http://127.0.0.1:{cls.ollama}\nNATIVE_TELEGRAM_PORT={cls.tg}\n"
                    "MAIL_SYNC_ENABLED=0\nMAIL_SEND_ENABLED=0\n")
        cls.config.write_text(cls.base, encoding="utf8")
        cls.password = password = secrets.token_hex(16)
        subprocess.run([*cls.cmd, "owner"], input=f"{password}\n{password}\n", text=True, check=True)
        cls.db = cls.app / "core/secretary.db"
        with closing(sqlite3.connect(cls.db)) as db:
            cls.identity = db.execute("SELECT instance_id FROM server_identity").fetchone()

    def cli(self, action, success=True):
        r = subprocess.run([*self.cmd, action], capture_output=True, text=True, timeout=150)
        self.assertEqual(r.returncode == 0, success, r.stdout + r.stderr)
        return r.stdout + r.stderr

    def setUp(self):
        self.config.write_text(self.base, encoding="utf8")
        self.addCleanup(self.cli, "stop")

    def snapshot(self):
        return json.loads(self.state.read_text(encoding="utf8"))

    def until(self, condition, timeout=30):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if self.state.exists() and condition(self.snapshot()):
                return self.snapshot()
            time.sleep(.2)
        self.fail("runtime deadline: " + str(self.snapshot()))

    def test_stale_pid(self):
        self.pid.write_text("2147483647")
        try:
            self.cli("start")
        finally:
            if self.pid.exists() and self.pid.read_text() == "2147483647":
                self.pid.unlink()
        self.assertIn("READY", self.cli("health"))

    def test_duplicate_and_parallel(self):
        with subprocess.Popen([*self.cmd, "start"], stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as a, \
             subprocess.Popen([*self.cmd, "start"], stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as b:
            outputs = [p.communicate(timeout=120)[0] for p in (a, b)]
            self.assertEqual(sorted([a.returncode, b.returncode]), [0, 1], outputs)
        old = self.snapshot()["owner"]
        self.cli("start", False)
        self.assertEqual(self.snapshot()["owner"], old)

    def test_foreign_marker_and_busy_port(self):
        with subprocess.Popen([sys.executable, "-c", "import time;time.sleep(90)"]) as foreign:
            try:
                self.pid.write_text(str(foreign.pid))
                self.cli("stop", False)
                self.cli("start", False)
                self.assertIsNone(foreign.poll())
            finally:
                self.pid.unlink(missing_ok=True)
                foreign.terminate()
        with socket.socket() as listener:
            occupy(listener, self.http)
            self.assertIn("port", self.cli("start", False).lower())
            self.assertEqual(listener.getsockname()[1], self.http)

    def test_invalid_config(self):
        self.config.write_text(self.base + "WEB_PORT=80\n")
        self.cli("doctor", False)
        self.cli("start", False)
        self.assertFalse(self.pid.exists())

    def test_ten_offline_cycles(self):
        import runtime
        for cycle in range(10):
            with self.subTest(cycle=cycle):
                self.cli("start")
                status = self.cli("status")
                for name in ("core", "agent", "calendar", "web", "ollama", "telegram"):
                    self.assertIn(name, status.lower())
                snap = self.snapshot()
                services = snap["services"]
                self.assertEqual(services["core"]["state"], "READY")
                self.assertEqual(services["web"]["state"], "READY")
                self.assertEqual(services["ollama"]["state"], "DEGRADED")
                self.cli("stop")
                self.assertFalse(self.pid.exists())
                for item in [snap["owner"], *(s["process"] for s in services.values() if s.get("process"))]:
                    self.assertNotEqual(runtime.identity(item["pid"]), item)
                for port in (self.http, self.agent, self.cal):
                    runtime.check_port(port)
                with closing(sqlite3.connect(self.db)) as db:
                    self.assertEqual(db.execute("pragma integrity_check").fetchone(), ("ok",))
                    self.assertEqual(db.execute("select instance_id from server_identity").fetchone(), self.identity)


    def test_unavailable_dependencies(self):
        self.config.write_text(self.base + "TELEGRAM_BOT_TOKEN=synthetic-without-service-key\n")
        with socket.socket() as calendar, socket.socket() as agent:
            for server, port in ((calendar, self.cal), (agent, self.agent)):
                occupy(server, port)
            self.cli("start")
            s = self.snapshot()
            self.assertEqual(s["state"], "DEGRADED")
            for name in ("calendar", "agent"):
                self.assertEqual(s["services"][name]["reason"], "port conflict")
            self.assertEqual(s["services"]["telegram"]["state"], "FAILED")
            self.assertEqual(s["services"]["core"]["state"], "READY")
            self.assertEqual(s["services"]["core"]["restarts"], 0)

    def test_supervisor_crash_and_restart(self):
        import runtime
        env = dict(os.environ)
        cmd = list(self.cmd)
        if os.name == "nt":
            env["__PYVENV_LAUNCHER__"] = cmd[0]
            cmd[0] = sys._base_executable
        with subprocess.Popen([*cmd, "supervise"], env=env) as supervisor:
            try:
                state = self.until(lambda s: s.get("owner", {}).get("pid") == supervisor.pid and
                                   s["services"]["core"]["state"] == "READY", 60)
            finally:
                supervisor.kill()
                supervisor.wait(timeout=5)
        self.assertTrue(self.pid.exists())
        for service in state["services"].values():
            proc = service.get("process")
            if proc:
                deadline = time.monotonic() + 15
                while runtime.identity(proc["pid"]) == proc and time.monotonic() < deadline:
                    time.sleep(.2)
                self.assertNotEqual(runtime.identity(proc["pid"]), proc)
        self.cli("start")
        old = self.snapshot()["owner"]
        self.cli("restart")
        self.assertNotEqual(self.snapshot()["owner"], old)
        self.assertEqual(self.snapshot()["services"]["core"]["state"], "READY")

    def test_calendar_restarts_without_core(self):
        self.cli("start")
        before = self.snapshot()
        self.pid.write_text(str(os.getpid()))
        try:
            self.assertIn("Ambiguous", self.cli("stop", False))
        finally:
            self.pid.write_text(str(before["owner"]["pid"]))
        # Make Calendar exit independently using its private cooperative signal.
        (self.app / ("stop." + before["run"] + ".calendar")).touch()
        after = self.until(lambda s: s["services"]["calendar"]["restarts"] == 1 and
                           s["services"]["calendar"]["state"] == "READY")
        self.assertEqual(before["services"]["core"]["process"], after["services"]["core"]["process"])
        self.assertNotEqual(before["services"]["calendar"]["process"], after["services"]["calendar"]["process"])

    def test_orphan_refused(self):
        import runtime
        with subprocess.Popen([sys.executable, "-c", "import time;time.sleep(60)"]) as other:
            try:
                runtime.save(self.state, {"services":{"agent":{"process": runtime.identity(other.pid)}}})
                self.assertIn("still alive", self.cli("start", False))
                self.assertIsNone(other.poll())
            finally:
                other.terminate()

    def test_interrupt_startup(self):
        with subprocess.Popen([*self.cmd, "start"], stdout=subprocess.PIPE, stderr=subprocess.STDOUT) as client:
            try:
                self.until(lambda s: s.get("state") == "STARTING" and self.pid.exists(), 60)
                self.cli("stop")
                client.communicate(timeout=60)
                self.assertNotEqual(client.returncode, 0)
                self.assertFalse(self.pid.exists())
            finally:
                if client.poll() is None:
                    client.terminate()

    def test_proxy_reconnect(self):
        # A local HTTP proxy answers the Bot API requests itself, without forwarding.
        polled = Event()

        class Proxy(BaseHTTPRequestHandler):
            def do_POST(self):
                self.rfile.read(int(self.headers["Content-Length"]))
                if self.path.endswith("getUpdates"):
                    polled.set()
                    time.sleep(.2)
                    result = []
                else:
                    result = {"id": 1, "username":"fixture"}
                self.send_response(200)
                self.end_headers()
                try:
                    self.wfile.write(json.dumps(dict(ok=True, result=result)).encode())
                except ConnectionError:
                    pass  # long poll cancelled by shutdown

            def log_message(self, *args):
                pass

        self.config.write_text(self.base + "TELEGRAM_BOT_TOKEN=fixture\nTELEGRAM_PROXY_MODE=http\n"
                               f"TELEGRAM_SERVICE_KEY={secrets.token_hex(32)}\n"
                               f"TELEGRAM_PROXY_URL=http://127.0.0.1:{self.proxy}\n"
                               "TELEGRAM_API_BASE_URL=http://127.0.0.1:1\n")
        self.cli("start")
        first = self.until(lambda s: s["services"]["telegram"]["state"] == "DEGRADED")
        self.assertEqual(first["services"]["core"]["state"], "READY")
        with ThreadingHTTPServer(("127.0.0.1", self.proxy), Proxy) as proxy:
            Thread(target=proxy.serve_forever, daemon=True).start()
            try:
                self.assertTrue(polled.wait(25))
                second = self.until(lambda s: s["services"]["telegram"]["state"] == "READY")
                for name in ("telegram", "core"):
                    self.assertEqual(first["services"][name]["process"], second["services"][name]["process"])
                self.cli("stop")
            finally:
                proxy.shutdown()

    def test_z_stop_during_durable_job(self):
        from smoke import LOGIN, UID, FIXTURE_SQL, request
        entered, release = Event(), Event()

        class Model(BaseHTTPRequestHandler):
            def do_POST(self):
                entered.set()
                release.wait(30)
                self.send_response(503)
                self.end_headers()

            def log_message(self, *args):
                pass

        with closing(sqlite3.connect(self.db)) as db:
            db.executescript(FIXTURE_SQL.replace(LOGIN, "synthetic"))
        with ThreadingHTTPServer(("127.0.0.1", self.ollama), Model) as model:
            Thread(target=model.serve_forever, daemon=True).start()
            try:
                self.cli("start")
                base = f"http://127.0.0.1:{self.http}"
                token = request(base, "/api/login", data={"login":"synthetic","password":self.password})[1]["token"]
                self.assertEqual(request(base, f"/api/emails/{UID}/confirm", token, {})[0], 202)
                self.assertTrue(entered.wait(20))
                Timer(2, release.set).start()
                self.cli("stop")
            finally:
                release.set()
                model.shutdown()
        with closing(sqlite3.connect(self.db)) as db:
            jobs = db.execute("select kind,status from durable_jobs where message_id=?", (UID,)).fetchall()
            self.assertEqual(len(jobs), 1)
            self.assertEqual(jobs[0][0], "draft")
            self.assertNotEqual(jobs[0][1], "running")
            self.assertEqual(db.execute("pragma integrity_check").fetchone(), ("ok",))


class RuntimePolicy(unittest.TestCase):
    def test_binaries_do_not_overlap_service_directories(self):
        from unittest.mock import patch
        root = Path("profile")
        directories = {root / name for name in manage.ALL_GO_MODULES}
        for windows in (False, True):
            with self.subTest(windows=windows), patch.object(manage, "WINDOWS", windows):
                self.assertFalse(directories.intersection(manage.binaries(root).values()))

    def test_circuit_and_fatal_errors(self):
        import runtime
        item = {}
        for limit in (1, 2, 4, 60):
            runtime.failure(item, "exit")
            self.assertGreaterEqual(item["retry_at"] - time.time(), limit - .1)
            self.assertLessEqual(item["retry_at"] - time.time(), limit * 1.25)
        runtime.failure(item, "exit")
        self.assertEqual(item["state"], "FAILED")
        self.assertEqual(item["retry_at"], 0)
        for message, cause in [(b"invalid keyring", "invalid key"), (b"malformed", "database corruption"),
                               (b"invalid config", "configuration error")]:
            import io
            self.assertEqual(runtime.classify(io.BytesIO(message), 0, 1), (cause, True))

    def test_shutdown_timeout_only_owned_handle(self):
        import runtime
        with tempfile.TemporaryDirectory() as d, subprocess.Popen(
                [sys.executable, "-c", "import time;time.sleep(60)"]) as stuck:
            item = {}
            runtime.drain(stuck, item, Path(d)/"stop", .1)
            self.assertIsNotNone(stuck.poll())
            self.assertIn("forced", item["last_error"])
