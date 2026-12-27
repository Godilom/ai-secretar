"""Run required suites. A skipped test or empty selection is a failure."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
import zipfile
import zoneinfo

from manage import ALL_GO_MODULES, ROOT


def run_suite(suite):
    result = unittest.TextTestRunner(verbosity=2).run(suite)
    return bool(result.testsRun and result.wasSuccessful() and not result.skipped)


def check_go(events):
    passed = skipped = 0
    for event in events:
        if event.get("Action") == "skip":
            skipped += 1
            print("SKIP", event.get("Package"), event.get("Test"), file=sys.stderr)
        if event.get("Action") == "pass" and event.get("Test") and "/" not in event["Test"]:
            passed += 1
    print(f"Go: {passed} top-level passed, {skipped} skipped")
    if not passed or skipped:
        raise RuntimeError("Missing or skipped mandatory Go tests")


def go_suite(module, race):
    cmd = ["go", "test", "-json", "-count=1"]
    if race:
        cmd.extend(["-race", "-timeout=30m"])
    result = subprocess.run(cmd + ["./..."], cwd=ROOT / module, stdout=subprocess.PIPE)
    if result.returncode:
        sys.stdout.buffer.write(result.stdout)
        result.check_returncode()
    check_go(json.loads(line) for line in result.stdout.splitlines())


def python_suite(name):
    os.chdir(ROOT / name)
    with tempfile.TemporaryDirectory(prefix="aisec-test-zoneinfo-") as tmp:
        if name == "agent" and os.name == "nt":
            # Windows may lack IANA zone files. Use the installed Go SDK for tests only.
            try:
                zoneinfo.ZoneInfo("America/New_York")
            except zoneinfo.ZoneInfoNotFoundError:
                goroot = subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()
                with zipfile.ZipFile(Path(goroot) / "lib/time/zoneinfo.zip") as zones:
                    zones.extractall(tmp)
                zoneinfo.reset_tzpath([tmp])
        if name == "ops":
            import test_protected_backup
            required = unittest.defaultTestLoader.loadTestsFromTestCase(test_protected_backup.ProtectedBackupTests)
            if required.countTestCases() < 5:
                raise RuntimeError("Missing mandatory protected backup tests")
        if not run_suite(unittest.defaultTestLoader.discover(".")):
            raise SystemExit("Required tests failed, missing or skipped")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("suite", choices=["go", "ops", "agent"])
    parser.add_argument("component", nargs="?", choices=list(ALL_GO_MODULES.values()))
    parser.add_argument("--race", action="store_true")
    args = parser.parse_args()
    if args.suite == "go":
        for module in [args.component] if args.component else ALL_GO_MODULES.values():
            print(module, flush=True)
            go_suite(module, args.race)
    else:
        python_suite(args.suite)
