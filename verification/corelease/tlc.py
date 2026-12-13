import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile


HERE = Path(__file__).resolve().parent
TLC_SHA256 = "936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"
EXPECTED = {
    "M0": None,
    "M1": "NoEarlyStop",
    "M2": "NoEarlyStop",
    "M3": "NoEarlyStop",
    "M4": "NoLiveStop",
    "M5": "ReleaseOnce",
    "M6": "Terminal",
}
WITNESSES = (
    "NeverReleased",
    "NeverRetriedDiscard",
    "NeverRepeatedError",
    "NeverRefusedUse",
    "NeverRefusedSession",
    "NeverReconnected",
    "NeverDiscardedCandidate",
)


def check(jar, config, expected, witness=False):
    with tempfile.TemporaryDirectory(prefix="corelease-tlc-") as folder:
        shutil.copyfile(HERE / "CoreLease.tla", Path(folder) / "CoreLease.tla")
        (Path(folder) / "CoreLease.cfg").write_text(config)
        result = subprocess.run(
            ["java", "-XX:+UseParallelGC", "-cp", str(jar), "tlc2.TLC",
             "-workers", "1", "-fp", "0", "CoreLease"],
            cwd=folder, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            text=True, timeout=60,
        )
    log = result.stdout
    actions = re.findall(r"^State \d+: <(\w+) line ", log, re.MULTILINE)
    if expected:
        valid = (
            result.returncode == 12
            and f"Error: Invariant {expected} is violated." in log.splitlines()
            and actions
        )
    else:
        valid = (
            result.returncode == 0
            and "Model checking completed. No error has been found." in log
            and re.search(r"\b[1-9]\d* distinct states found, 0 states left on queue\.", log)
        )
    if not witness or not valid:
        print(log, end="")
    if not valid:
        raise SystemExit(f"TLC exit {result.returncode}, expected {expected or 'complete search'}")
    if expected:
        label = "Reachability witness" if witness else "Expected counterexample"
        print(f"{label} {expected} ({len(actions)} steps) {' -> '.join(actions)}")


def main():
    parser = argparse.ArgumentParser(description="Check CoreLease with TLC 2.19 (tla2tools.jar)")
    parser.add_argument("variant", choices=EXPECTED, default="M0", nargs="?")
    variant = parser.parse_args().variant
    jar = Path(os.environ["TLA2TOOLS"]).resolve()
    if hashlib.sha256(jar.read_bytes()).hexdigest() != TLC_SHA256:
        raise SystemExit("TLC 2.19 checksum mismatch")
    config = (HERE / "CoreLease.cfg").read_text()
    if config.split() != (
        "CONSTANT Mutation = 0 INIT Init NEXT Next "
        "INVARIANT NoEarlyStop NoLiveStop ReleaseOnce Terminal"
    ).split():
        raise SystemExit("Unexpected CoreLease.cfg, review bounds and required checks")
    config = re.sub(r"Mutation\s*=\s*0", f"Mutation = {variant[1]}", config)
    check(jar, config, EXPECTED[variant])
    if variant == "M0":
        for rule in WITNESSES:
            check(jar, f"{config}\nINVARIANT {rule}\n", rule, witness=True)


if __name__ == "__main__":
    main()
