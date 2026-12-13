"""Check the CoreLease model, proof, Go replays and reviewed source snapshot."""

import argparse
import csv
import hashlib
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

import mutations
import tlc


def reviewed_sources():
    skill = Path(".agents/skills/verify-corelease/SKILL.md").read_text()
    commit = re.search(r"^Sync commit: `([0-9a-f]{40})`$", skill, re.MULTILINE)
    expected = re.findall(r"^[0-9a-f]{64}  agent/.*\.go$", skill, re.MULTILINE)
    files = [*Path(mutations.PACKAGE).glob("*.go"), Path("agent/codex/core.go")]
    current = [
        f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {path}"
        for path in sorted(files) if not path.name.endswith("_test.go") and path.is_file()
    ]
    if not commit or current != expected:
        print("Review required: use /maintain-formal-verification-skill before moving the sync commit")
        print(*current, sep="\n")
        return False
    print("Reviewed sources match", commit[1])
    return True


def run(output, name, *command):
    start = time.monotonic()
    log = output / f"{name}.log"
    with log.open("w") as stream:
        try:
            result = subprocess.run(command, stdout=stream, stderr=subprocess.STDOUT, timeout=600)
            status = "pass" if result.returncode == 0 else "tool-error"
        except subprocess.TimeoutExpired:
            status = "timeout"
    elapsed = f"{time.monotonic() - start:.3f}"
    text = log.read_text()
    if "TimeoutExpired" in text:
        status = "timeout"
    elif name.endswith("-tlc") and status != "pass":
        if "Model checking completed. No error has been found." in text:
            status = "missed" if not name.startswith("M0") else "incomplete"
        elif "Error: Invariant " in text:
            status = "unexpected-failure"
        elif "Parsing or semantic analysis failed" in text:
            status = "compile-error"
    record(output, f"{name} {status} {elapsed}s")
    if status != "pass" or name in ("lean", "M0-tlc"):
        print(text)
    return status, elapsed


def record(output, message):
    print(message, flush=True)
    with (output / "run.log").open("a") as stream:
        print(message, file=stream)


def matrix(output):
    go, _ = run(output, "mutations", sys.executable, tlc.HERE / "mutations.py", output)
    if not (output / "go.tsv").exists():
        return False
    with (output / "go.tsv").open() as stream:
        results = {row["case"]: row for row in csv.DictReader(stream, delimiter="\t")}
    cases = list(mutations.CHANGES)
    if cases != list(tlc.EXPECTED)[1:] or len(cases) != 6:
        raise SystemExit("Review the six Go/TLC mutation pairs")
    rows = ["case\trule\texisting\treplay\ttlc\tlean\texisting_s\treplay_s\ttlc_s"]
    extra = []
    found = {"existing": 0, "replay": 0, "tlc": 0}
    for case in cases:
        row = results[case]
        status, elapsed = run(output, f"{case}-tlc", sys.executable, tlc.HERE / "tlc.py", case)
        if status == "pass":
            status = "caught"
        old, replay = row["existing"], row["replay"]
        found["existing"] += old == "caught"
        found["replay"] += replay == "caught"
        found["tlc"] += status == "caught"
        if old == "missed" and replay == status == "caught":
            extra.append(case)
        rows.append("\t".join([case, tlc.EXPECTED[case], old, replay, status, "witness",
                               row["existing_seconds"], row["replay_seconds"], elapsed]))
    (output / "summary.tsv").write_text("\n".join(rows) + "\n")
    print(*rows, sep="\n")
    record(output, " ".join(f"{tool} {count}/6" for tool, count in found.items())
           + " Lean 6/6 supplied witnesses")
    record(output, f"Incremental findings {len(extra)}/6 " + " ".join(extra))
    return go == "pass" and found["tlc"] == 6


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=["mutations"], nargs="?")
    args = parser.parse_args()
    if not os.getenv("TLA2TOOLS"):
        parser.error("Set TLA2TOOLS to the pinned jar. See docs/testing.md")
    if "CORELEASE_RESULTS" in os.environ:
        output = Path(os.environ["CORELEASE_RESULTS"]).resolve()
        if output.is_relative_to(mutations.ROOT):
            parser.error("choose a new results directory outside the checkout")
        output.mkdir()
    else:
        output = Path(tempfile.mkdtemp(prefix="corelease-"))
    print(f"Evidence: {output}", flush=True)
    with (output / "run.log").open("w") as log:
        for command in (["git", "rev-parse", "HEAD"], ["git", "status", "--short"],
                        ["go", "version"], ["java", "-version"], [sys.executable, "--version"]):
            subprocess.run(command, stdout=log, stderr=subprocess.STDOUT, check=True)
    print((output / "run.log").read_text())
    aligned = reviewed_sources()
    model, _ = run(output, "M0-tlc", sys.executable, tlc.HERE / "tlc.py", "M0")
    proof, _ = run(output, "lean", "bash", tlc.HERE / "check-lean.sh")
    replay, elapsed = mutations.run_tests("M0", "replay", output, None, {}, {})
    record(output, f"M0-replay {replay} {elapsed}s")
    if not aligned or model != "pass" or proof != "pass" or replay != "pass":
        raise SystemExit("CoreLease baseline incomplete or source review required")
    record(output, "in sync: NoEarlyStop, NoLiveStop, ReleaseOnce, Terminal")
    if args.mode and not matrix(output):
        raise SystemExit("Incomplete CoreLease mutation verification")


if __name__ == "__main__":
    main()
