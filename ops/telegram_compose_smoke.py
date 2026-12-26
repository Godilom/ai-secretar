"""Verify Docker Compose isolation and readiness for the optional Telegram microservice."""
import json
import secrets
import subprocess
import tempfile
from pathlib import Path
from manage import ROOT, run


def verify_telegram_compose() -> None:
    web = ROOT / ".local/web"
    if not (web / "index.html").is_file():
        raise FileNotFoundError("Build .local/web first (./secretary.ps1 build-web)")
    project = "aisec-tg-" + secrets.token_hex(4)
    with tempfile.TemporaryDirectory(prefix="aisec-tg-compose-") as tmp:
        t = Path(tmp)
        env_file = t / "tg.env"
        tg_service_key = secrets.token_hex(32)
        env_file.write_text(
            f"OWNER_LOGIN=tg-owner\n"
            f"AGENT_API_KEY={secrets.token_hex(32)}\n"
            f"CALENDAR_API_KEY={secrets.token_hex(32)}\n"
            f"MAIL_CREDENTIALS_KEY={secrets.token_hex(32)}\n"
            f"TELEGRAM_SERVICE_KEY={tg_service_key}\n"
            f"TELEGRAM_BOT_TOKEN=123456:SYNTHETIC_DEMO_TOKEN\n"
            f"TELEGRAM_BOT_USERNAME=ai_secretary_demo_bot\n"
            f"TELEGRAM_ADAPTER_URL=http://telegram:8096\n"
            f"TELEGRAM_API_BASE_URL=http://127.0.0.1:1\n"
            f"TELEGRAM_PROXY_MODE=direct\n"
            f"WEB_PORT=0\n"
            f"WEB_BUILD_DIR='{web.as_posix()}'\n"
            f"SNAPSHOT_DIR='{t.as_posix()}'\n",
            encoding="utf8",
        )
        base_cmd = ["docker", "compose", "-p", project, "--env-file", str(env_file), "-f", str(ROOT / "compose.yaml"), "--profile", "telegram"]
        run([*base_cmd, "config", "--quiet"])
        run([*base_cmd, "build", "core", "telegram"])
        try:
            pw = secrets.token_hex(16)
            run([*base_cmd, "run", "--rm", "--no-deps", "core", "create-user", "tg-owner"], input=f"{pw}\n{pw}\n", text=True)
            run([*base_cmd, "up", "-d", "--wait", "core", "telegram"])

            # Inspect telegram container security boundaries!
            cid = subprocess.check_output([*base_cmd, "ps", "-q", "telegram"], text=True).strip()
            info = json.loads(subprocess.check_output(["docker", "inspect", cid], text=True))[0]

            # 1. Zero host port bindings on telegram container.
            ports = info["HostConfig"].get("PortBindings") or {}
            assert ports == {}, f"telegram must not publish host ports: {ports}"

            # 2. Strict network isolation: ONLY telegram_internal + egress (NO private, NO calendar_internal).
            nets = set(info["NetworkSettings"]["Networks"].keys())
            assert any(n.endswith("telegram_internal") for n in nets), f"missing telegram_internal: {nets}"
            assert not any(n.endswith("calendar_internal") for n in nets), f"telegram must NOT attach to calendar_internal: {nets}"
            assert not any(n.endswith("_private") for n in nets), f"telegram must NOT attach to private: {nets}"

            assert nets == {project + "_telegram_internal", project + "_telegram_egress"}, nets
            # 3. Strict volume isolation: ONLY telegram_data (NO core_data, NO calendar_data).
            mounts = [m.get("Name", "") for m in info.get("Mounts", [])]
            assert any(m.endswith("telegram_data") for m in mounts), f"missing telegram_data mount: {mounts}"
            assert not any(m.endswith("core_data") or m.endswith("calendar_data") for m in mounts), f"telegram must NOT mount core/calendar data: {mounts}"

            # 4. Strict secret isolation: telegram env must NOT contain AGENT_API_KEY, CALENDAR_API_KEY, MAIL_CREDENTIALS_KEY.
            env_keys = {e.partition("=")[0] for e in info["Config"].get("Env", [])}
            for forbidden in ("AGENT_API_KEY", "CALENDAR_API_KEY", "MAIL_CREDENTIALS_KEY"):
                assert forbidden not in env_keys, f"forbidden secret {forbidden} present in telegram container!"

            # 5. Core env must NOT contain TELEGRAM_BOT_TOKEN or TELEGRAM_PROXY_URL!
            core_cid = subprocess.check_output([*base_cmd, "ps", "-q", "core"], text=True).strip()
            core_info = json.loads(subprocess.check_output(["docker", "inspect", core_cid], text=True))[0]
            core_env_keys = {e.partition("=")[0] for e in core_info["Config"].get("Env", [])}
            for forbidden in ("TELEGRAM_BOT_TOKEN", "TELEGRAM_PROXY_URL"):
                assert forbidden not in core_env_keys, f"forbidden telegram secret {forbidden} present in core container!"

            # 6. Core /api/status reports telegram=ok via internal network!
            core_port = subprocess.check_output([*base_cmd, "port", "core", "8080"], text=True).strip().rsplit(":", 1)[-1]
            import urllib.request
            with urllib.request.urlopen(f"http://127.0.0.1:{core_port}/api/status", timeout=5) as resp:
                status = json.loads(resp.read())
            assert status.get("telegram") == "ok", f"expected core status telegram=ok, got {status}"
            print("COMPOSE_TELEGRAM_BOUNDARIES_OK", status)
        finally:
            subprocess.run([*base_cmd, "down", "--remove-orphans"], check=False)


if __name__ == "__main__":
    verify_telegram_compose()
