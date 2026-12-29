"""One supervisor per native profile. No process is ever opened for termination by PID."""
from contextlib import contextmanager, ExitStack
import http.client
import json
import os
from pathlib import Path
import random
import secrets
import signal
import socket
import ssl
import subprocess
import sys
import time
from urllib.parse import urlsplit

from file_security import acquire_db_lock, require_space
import manage
from runtime_process import child_command, contain_tree, identity

PORTS = {"calendar": "NATIVE_CALENDAR_PORT", "agent": "NATIVE_AGENT_PORT",
         "core": "WEB_PORT", "telegram": "NATIVE_TELEGRAM_PORT"}
START = dict(calendar=10, agent=20, core=30, telegram=20)
DRAIN = dict(calendar=25, agent=30, core=45, telegram=25)
PROJECT = str(manage.ROOT)
PYTHON = os.path.normcase(os.path.realpath(sys._base_executable))


class Busy(RuntimeError):
    pass


@contextmanager
def exclusive(path):
    with ExitStack() as stack:
        try:
            stack.enter_context(acquire_db_lock(path))
        except RuntimeError:
            raise Busy("Profile already running or a management command is active") from None
        yield


def locked(root):
    if not (root / "runtime.lock").exists():
        return False
    try:
        with exclusive(root / "runtime"):
            return False
    except Busy:
        return True


def save(path, data):
    tmp = path.with_name("." + path.name + "." + secrets.token_hex(8))
    with tmp.open("x", encoding="utf8") as f:
        json.dump(data, f)
    try:
        for attempt in range(8):
            try:
                os.replace(tmp, path)
                return
            except PermissionError:
                if attempt == 7:
                    raise
                time.sleep(.025)
    finally:
        tmp.unlink(missing_ok=True)


def read(root):
    path = root / "runtime.json"
    return json.loads(path.read_text(encoding="utf8")) if path.exists() else {}


def ensure_idle(root):
    if locked(root):
        raise Busy("Runtime already running")
    marker = root / "supervisor.pid"
    if marker.exists():
        try:
            old = int(marker.read_text(encoding="ascii"))
        except ValueError:
            raise RuntimeError("Unrecognized supervisor.pid; inspect profile manually") from None
        if identity(old):
            raise Busy("Live PID without runtime ownership proof; refusing action")
    state = read(root)
    for name, item in state.get("services", {}).items():
        process = item.get("process")
        if process and identity(process["pid"]) == process:
            raise Busy(f"Previous {name} still alive; wait for exit or inspect manually")
    marker.unlink(missing_ok=True)
    token = state.get("run")
    if isinstance(token, str) and len(token) == 32 and token.isalnum():
        for suffix in ("", *(f".{name}" for name in PORTS)):
            (root / ("stop." + token + suffix)).unlink(missing_ok=True)


def owner(root):
    state = read(root)
    proc = state.get("owner", {})
    if (not locked(root) or state.get("project") != PROJECT or state.get("instance") != str(root)
            or proc.get("exe") != PYTHON or not str(state.get("run", "")).isalnum()
            or identity(proc["pid"]) != proc
            or (root / "supervisor.pid").read_text(encoding="ascii") != str(proc["pid"])):
        raise RuntimeError("Ambiguous supervisor identity; no action taken")
    return state


def check_port(port):
    with socket.socket() as sock:
        if os.name == "nt":
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
        else:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        try:
            sock.bind(("127.0.0.1", port))
        except OSError:
            raise Busy(f"Local port {port} unavailable; no process will be terminated") from None


def config(args):
    env = manage.instance_env(args, args.instance / "stop")
    ports = {name: int(env[key]) for name, key in PORTS.items()}
    if not env.get("TELEGRAM_BOT_TOKEN", "").strip() or len(env.get("TELEGRAM_SERVICE_KEY", "").strip()) < 32:
        del ports["telegram"]
    if len(set(ports.values())) != len(ports):
        raise ValueError("Duplicate native ports")
    if bool(env.get("TLS_CERT_FILE")) != bool(env.get("TLS_KEY_FILE")):
        raise ValueError("Incomplete TLS configuration")
    for key in ("MAIL_KEYRING_FILE", "TLS_CERT_FILE", "TLS_CA_FILE", "TLS_KEY_FILE"):
        if env.get(key) and not (Path(env[key]).is_absolute() and Path(env[key]).is_file()):
            raise ValueError(f"Missing or invalid {key}")
    return env, ports


def get(port, path, tls=None):
    cls = http.client.HTTPSConnection if tls else http.client.HTTPConnection
    conn = cls("127.0.0.1", port, timeout=.7, **({"context": tls} if tls else {}))
    try:
        conn.request("GET", path, headers={"Connection": "close"})
        reply = conn.getresponse()
        if reply.status == 200:
            return reply.read(262144)
    except (OSError, http.client.HTTPException):
        pass
    finally:
        conn.close()
    return None


def probe(name, env, ports, tls):
    if name == "ollama":
        try:
            addr = urlsplit(env.get("OLLAMA_URL") or "http://127.0.0.1:11434")
            if addr.hostname not in ("localhost", "127.0.0.1") or addr.scheme != "http":
                return False, "Ollama requires a local HTTP probe"
            data = json.loads(get(addr.port or 80, "/api/tags") or b"{}")
            if isinstance(data.get("models"), list):
                return True, ""
        except (ValueError, AttributeError):
            pass
        return False, "Ollama unavailable"
    if name == "web":
        page = get(ports["core"], "/", tls) or b""
        ok = b"flutter_bootstrap.js" in page and bool(get(ports["core"], "/flutter_bootstrap.js", tls))
        return ok, "" if ok else "Flutter Web unavailable"
    ctx = tls if name == "core" else None
    if get(ports[name], "/livez", ctx) is None:
        return False, "liveness timeout"
    if get(ports[name], "/readyz", ctx) is None:
        return True, "readiness failed"
    if name == "telegram":
        try:
            diag = json.loads(get(ports[name], "/diag") or b"{}")
            if diag.get("polling_stopped"):
                return True, "polling stopped; check competing bot"
            if not diag.get("telegram_reachable"):
                return True, "Telegram or proxy unavailable"
        except (ValueError, AttributeError):
            return True, "diagnostics unavailable"
    return True, ""


def sample(item, live, error):
    item.update(live=live, state="DEGRADED" if error else "READY", reason=error)
    if error:
        item["last_error"] = error
    else:
        item["last_ok"] = time.time()


def overall(services):
    if services["core"]["state"] == "FAILED":
        return "FAILED"
    return "DEGRADED" if any(s["state"] != "READY" and s.get("enabled", True)
                             for s in services.values()) else "READY"


def show(state):
    now = time.time()
    print("AI SECRETARY RUNTIME")
    for name, item in state["services"].items():
        uptime = int(now - item["started"]) if item.get("process") else 0
        delay = max(0, int(item.get("retry_at", 0) - now))
        last = time.strftime("%H:%M:%S", time.localtime(item["last_ok"])) if item.get("last_ok") else "-"
        started = time.strftime("%H:%M:%S", time.localtime(item["started"])) if item.get("started") else "-"
        print(f"{name:10} {item['state']:10} live={item['live']} started={started} uptime={uptime}s "
              f"restarts={item['restarts']} last_ok={last} retry={delay}s {item.get('reason','')} "
              f"last_error={item.get('last_error', '-')}")
    print("Overall status:", state["state"])


def failure(item, reason, permanent=False):
    count = item.get("failures", 0) + 1
    item.update(failures=count, reason=reason, last_error=reason, process=None, live=False)
    if permanent or count >= 5:
        item.update(state="FAILED", retry_at=0, circuit="open")
    else:
        delay = 60 if count == 4 else 2 ** (count - 1)
        item.update(state="DEGRADED", circuit="cooldown" if count == 4 else "backoff",
                    retry_at=time.time() + delay + random.uniform(0, delay / 4))


def classify(log, offset, code):
    log.seek(max(offset, log.seek(0, 2) - 4096))
    data = log.read().lower()
    for reason, patterns in (
            ("invalid key", (b"decrypt", b"keyring", b"credential key", b"authentication failed", b"mail_credentials_key")),
            ("database corruption", (b"malformed", b"not a database", b"integrity_check", b"integrity check failed", b"corrupt")),
            ("port conflict", (b"address already in use", b"only one usage")),
            ("configuration error", (b"invalid", b"must be", b"owner_login", b"is required", b"configuration"))):
        if any(p in data for p in patterns):
            return reason, True
    return f"process exited ({code})", False


def drain(child, item, stop, timeout):
    stop.touch(exist_ok=True)
    try:
        child.wait(timeout=max(0, timeout))
    except subprocess.TimeoutExpired:
        # Only an unreaped Popen created by this supervisor is eligible.
        if child.poll() is None:
            child.kill()
            item["last_error"] = "forced termination after shutdown timeout"
        child.wait(timeout=5)
    item.update(process=None, state="STOPPED", live=False)
    stop.unlink(missing_ok=True)


def context(env):
    if env.get("TLS_CERT_FILE"):
        return ssl.create_default_context(cafile=env.get("TLS_CA_FILE") or None)



def supervise(args):
    root = args.instance
    env, ports = config(args)
    tls = context(env)
    contain_tree()
    with exclusive(root / "runtime"), ExitStack() as stack:
        token = os.environ.pop("AISEC_START_GENERATION", "") or secrets.token_hex(16)
        if not token.isalnum() or len(token) != 32:
            raise RuntimeError("Invalid runtime generation")
        request = root / ("stop." + token)
        marker = root / "supervisor.pid"
        status = root / "runtime.json"
        configs, envs = manage.service_configs(args, request)
        enabled = list(ports)
        # Never hand the service credentials to a pre-existing loopback listener.
        for name, key in (("agent", "AGENT_URL"), ("calendar", "CALENDAR_URL"),
                          ("telegram", "TELEGRAM_ADAPTER_URL")):
            if name in ports:
                try:
                    check_port(ports[name])
                except Busy:
                    envs["core"][key] = "http://127.0.0.1:0"
                    if name == "telegram":
                        envs["core"].pop("TELEGRAM_SERVICE_KEY", None)
        stops = {name: root / f"stop.{token}.{name}" for name in enabled}
        services = {name: dict(state="STOPPED", restarts=0, process=None, live=False)
                    for name in (*PORTS, "web", "ollama")}
        if "telegram" not in ports:
            envs["core"].pop("TELEGRAM_ADAPTER_URL", None)
            if env.get("TELEGRAM_BOT_TOKEN", "").strip():
                envs["core"].pop("TELEGRAM_SERVICE_KEY", None)
                failure(services["telegram"], "invalid Telegram service configuration", True)
            else:
                services["telegram"].update(enabled=False, reason="disabled")
        state = dict(project=PROJECT, owner=identity(os.getpid()), instance=str(root),
                     config=str(args.config), ports=ports,
                     run=token, services=services, state="STARTING", started=time.time())
        children = {}
        logs = {name: stack.enter_context((root / f"{name}.log").open("a+b", buffering=0))
                for name in enabled}
        signal.signal(signal.SIGTERM, lambda *_: request.touch())
        signal.signal(signal.SIGINT, lambda *_: request.touch())

        def publish(value):
            state.update(state=value, heartbeat=time.time())
            save(status, state)

        def tick(name):
            item = services[name]
            now = time.time()
            if item["state"] == "FAILED" or item.get("retry_at", 0) > now:
                return
            if name not in children:
                if name == "telegram" and services["core"]["state"] != "READY":
                    item.update(state="DEGRADED", reason="waiting for Core")
                    return
                cwd, cmd = configs[name]
                executable = Path(cmd[0])
                if name != "agent" and (executable.is_symlink() or executable.parent != root):
                    failure(item, "untrusted executable path", True)
                    return
                if not executable.is_file():
                    failure(item, "missing executable; run build or setup", True)
                    return
                envs[name]["SECRETARY_STOP_FILE"] = str(stops[name])
                stops[name].unlink(missing_ok=True)
                command = child_command(cmd, envs[name])
                item["offset"] = logs[name].seek(0, 2)
                if item.get("started"):
                    item["restarts"] += 1
                try:
                    check_port(ports[name])
                    child = subprocess.Popen(command, cwd=cwd, env=envs[name],
                                             stdin=subprocess.DEVNULL, stdout=logs[name], stderr=subprocess.STDOUT)
                except Busy:
                    failure(item, "port conflict", True)
                    return
                except OSError:
                    failure(item, "executable configuration error", True)
                    return
                children[name] = child
                item.update(started=now, state="STARTING", process=identity(child.pid),
                            misses=0, retry_at=0, reason="waiting for readiness")
            child = children[name]
            if child.poll() is not None:
                children.pop(name)
                failure(item, *classify(logs[name], item["offset"], child.returncode))
                print(name, item["reason"], item["circuit"], flush=True)
                return
            live, reason = probe(name, env, ports, tls)
            if live:
                actual = identity(child.pid)
                binary = PYTHON if os.name == "nt" and name == "agent" else configs[name][1][0]
                if not actual or actual["exe"] != os.path.normcase(os.path.realpath(binary)):
                    live, reason = False, "process identity changed"
                else:
                    item["process"] = actual
            setup = name == "core" and (root / "setup.pending").is_file()
            if setup and live:
                if not reason:
                    (root / "setup.pending").unlink(missing_ok=True)
                    (root / "setup.code").unlink(missing_ok=True)
                    for key in ("LOCAL_OWNER_SETUP", "LOCAL_SETUP_HASH", "LOCAL_SETUP_EXPIRES"):
                        envs[name].pop(key, None)
                elif get(ports[name], "/api/setup/status", tls) is not None:
                    reason = "first owner setup pending"
            elapsed = now - item["started"]
            if item["state"] == "STARTING" and not live and elapsed < START[name]:
                return
            sample(item, live, reason)
            item["misses"] = 0 if live else item["misses"] + 1
            if live and elapsed >= 120:
                item.update(failures=0, circuit="closed")
            if item["misses"] >= 3:
                drain(child, item, stops[name], 3)
                children.pop(name)
                failure(item, reason)

        with marker.open("x", encoding="ascii") as f:
            f.write(str(os.getpid()))
        failed = True
        try:
            publish("STARTING")
            for name in enabled:
                while not request.exists():
                    tick(name)
                    publish("STARTING")
                    if services[name]["state"] != "STARTING":
                        break
                    time.sleep(.2)
                if request.exists() or services["core"]["state"] == "FAILED":
                    break
            while not request.exists():
                for name in enabled:
                    if request.exists():
                        break
                    tick(name)
                for name in ("web", "ollama"):
                    sample(services[name], *probe(name, env, ports, tls))
                value = overall(services)
                if value == "FAILED":
                    return
                publish(value)
                for _ in range(10):
                    if request.exists():
                        break
                    time.sleep(.1)
            failed = False
        finally:
            try:
                publish("STOPPING")
            finally:
                shutdown = time.monotonic()
                for name in reversed(children):
                    stops[name].touch()
                    services[name]["state"] = "STOPPING"
                for name in reversed(children):
                    drain(children[name], services[name], stops[name], DRAIN[name] - (time.monotonic() - shutdown))
                for item in services.values():
                    if item["state"] != "FAILED":
                        item.update(state="STOPPED", live=False)
                publish("FAILED" if failed else "STOPPED")
                if marker.read_text() == str(os.getpid()):
                    marker.unlink()
                request.unlink(missing_ok=True)


def stop(root):
    if not locked(root):
        ensure_idle(root)
        print("Runtime STOPPED")
        return
    state = owner(root)
    (root / ("stop." + state["run"])).touch()
    deadline = time.monotonic() + 62
    while locked(root) or identity(state["owner"]["pid"]) == state["owner"]:
        if time.monotonic() > deadline:
            raise RuntimeError("Supervisor shutdown timeout; refusing PID-based kill")
        time.sleep(.15)
    print("Runtime STOPPED")


def start(args):
    root = args.instance
    ensure_idle(root)
    env, ports = config(args)
    context(env)
    require_space(root, 32 * 1024**2)
    check_port(ports["core"])
    for label in manage.MODULES:
        (root / label).mkdir(mode=0o700, exist_ok=True)
    manage.prepare(args)
    generation = secrets.token_hex(16)
    command = [sys.executable, str(Path(manage.__file__).resolve()), "--instance", str(root),
               "--config", str(args.config), "--web-dir", str(args.web_dir), "supervise"]
    with (root / "supervisor.log").open("ab") as log:
        options = {"creationflags": subprocess.DETACHED_PROCESS} if os.name == "nt" else {"start_new_session": True}
        process = subprocess.Popen(command, stdout=log, stderr=log, stdin=subprocess.DEVNULL,
                                   env=dict(os.environ, AISEC_START_GENERATION=generation), **options)
    deadline = time.monotonic() + sum(START.values()) + 25
    while time.monotonic() < deadline:
        if process.poll() is not None:
            info = read(root).get("services", {}).get("core", {})
            raise RuntimeError(f"Supervisor exited. {info.get('reason','')} Check supervisor.log")
        state = read(root)
        if state.get("run") == generation and state.get("state") in ("READY", "DEGRADED"):
            state = owner(root)
            core = state["services"]["core"]
            if core["state"] == "READY" or core.get("reason") == "first owner setup pending":
                show(state)
                if core["state"] != "READY":
                    print("Setup code valid for 15 minutes:", root / "setup.code")
                return
        time.sleep(.2)
    if read(root).get("run") == generation:
        stop(root)
    raise RuntimeError("Startup timeout")


def command(args):
    root, action = args.instance, args.action
    if action == "supervise":
        return supervise(args)
    if action == "doctor":
        print("Python", sys.version.split()[0])
        import shutil
        for tool in ("go", "flutter", "docker", "ollama"):
            print(tool, "found" if shutil.which(tool) else "missing")
        if not args.config.exists():
            print("No config. Run init or specify --config.")
            return
        env, ports = config(args)
        context(env)
        if "telegram" not in ports and env.get("TELEGRAM_BOT_TOKEN", "").strip():
            raise ValueError("Invalid Telegram service configuration")
        for name, path in manage.binaries(root).items():
            if name in ports:
                print(name, "installed" if path.is_file() else "needs build")
        print("Agent venv:", manage.venv_python().is_file(), "Web:", (args.web_dir / "index.html").is_file())
        if not locked(root):
            for port in ports.values():
                check_port(port)
        print("Configuration OK")
        return
    if action in ("status", "health"):
        if not locked(root):
            previous = read(root)
            if (root / "supervisor.pid").exists():
                raise RuntimeError("No verified supervisor; inspect old or stale PID marker")
            if previous.get("state") in ("STOPPED", "FAILED") and previous.get("services"):
                show(previous)
            else:
                print("Runtime STOPPED")
            if action == "health":
                raise RuntimeError("Runtime not ready")
            return
        state = owner(root)
        if time.time() - state["heartbeat"] > 15:
            raise RuntimeError("Supervisor heartbeat stale; inspect runtime")
        if action == "health":
            env, ports = config(args)
            if state["config"] != str(args.config) or state["ports"] != ports:
                raise RuntimeError("Use the running profile configuration")
            tls = context(env)
            for name, item in state["services"].items():
                if item.get("process"):
                    proc = item["process"]
                    if identity(proc["pid"]) != proc:
                        sample(item, False, "process exited")
                        continue
                elif name not in ("web", "ollama"):
                    continue
                sample(item, *probe(name, env, ports, tls))
            state["state"] = overall(state["services"])
        show(state)
        if action == "health" and state["services"]["core"]["state"] != "READY":
            raise RuntimeError("Core not ready")
        return
    if action == "stop":
        if not root.exists():
            print("Runtime STOPPED")
            return
        if locked(root):
            return stop(root)
        with exclusive(root / "command"):
            return stop(root)
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    with exclusive(root / "command"):
        if action == "restart":
            env, _ = config(args)
            context(env)
            if locked(root) and owner(root)["config"] != str(args.config):
                raise RuntimeError("Restart requires the original profile configuration")
            stop(root)
        start(args)
