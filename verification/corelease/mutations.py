"""Compare the original package tests and CoreLease replays with temporary Go overlays."""

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import time


ROOT = Path(__file__).resolve().parents[2]
PACKAGE = "agent/internal/corelease"
CORE = ROOT / PACKAGE / "corelease.go"
CONNECTION = CORE.with_name("connection.go")
REPLAY = CORE.with_name("lifecycle_test.go")
SETTLE = "\n\tl.opening--\n\tif err != nil"
DISCARD = "if err == nil && l.recovery != nil {"
BUSY = "l.opening != 0 || len(l.sessions) != 0"
REUSED = "return true, l.stopErr"
IN_TIME = "time.Now().Before(deadline)"
CHANGES = {
    "M1": (CORE, [(SETTLE, "\n\tif err != nil"), (DISCARD, "l.opening--\n\t" + DISCARD)]),
    "M2": (CORE, [(SETTLE, "\n\tl.opening = 0\n\tif err != nil")]),
    "M3": (CORE, [(BUSY, "len(l.sessions) != 0")]),
    "M4": (CORE, [(BUSY, "l.opening != 0")]),
    "M5": (CORE, [(REUSED, "if l.release != nil { _ = l.release(ctx, l.resource) }\n\t\t" + REUSED)]),
    "M6": (CONNECTION, [("lease.state == stateRecovering && " + IN_TIME, IN_TIME)]),
}

EARLY = "busy Stop=<nil> releases=1"
REPLAY_FAILURE = {
    "M1": ("TestCoreLeaseRecovery/DuringReconnect", EARLY),
    "M2": ("TestCoreLeasePending/TwoOpens", EARLY),
    "M3": ("TestCoreLeasePending/Open", EARLY),
    "M4": ("TestCoreLeaseRegistered", EARLY),
    "M5": ("TestCoreLeaseReleaseOnce/Success", "repeated Stop reused=true releases=2"),
    "M6": ("TestCoreLeaseRecovery/LateCandidate", "after Stop Resource=<nil> rejected=0 opened=true"),
}
REQUIRED_REPLAYS = {name for name, _ in REPLAY_FAILURE.values()} | {
    "TestCoreLeasePending/Use",
    "TestCoreLeaseRecovery/AfterReconnect",
    "TestCoreLeaseReleaseOnce/Failure",
}
EXISTING_FAILURE = {
    "M3": ("TestStopRejectsInFlightOpenWithoutRelease", "An error is expected but got nil"),
    "M4": ("TestOpenRegistersSessionsUntilEachIdentityCloses", "An error is expected but got nil"),
    "M5": ("TestSuccessfulStopIsTerminalAndReleasesOnce", r"expected: 1\s+actual\s+: 2"),
}


def mutate(case, directory):
    source, edits = CHANGES[case]
    text = source.read_text()
    for before, after in edits:
        if text.count(before) != 1:
            raise ValueError(f"{case}: review changed source in {source} at {before!r}")
        text = text.replace(before, after)
    replacement = directory / source.name
    replacement.write_text(text)
    return {str(source): str(replacement)}


def classify(result, case, suite, expected_tests):
    if "timed out" in result.stdout:
        return "timeout"
    if "[build failed]" in result.stdout or '"Action":"build-fail"' in result.stdout:
        return "compile-error"
    if result.returncode not in (0, 1) or "panic:" in result.stdout or "DATA RACE" in result.stdout:
        return "tool-error"
    events = [json.loads(line) for line in result.stdout.splitlines()]
    tests = {event["Test"] for event in events if event["Action"] == "run"}
    if not tests or any(event["Action"] == "skip" for event in events):
        return "not-covered"
    if suite == "existing" and any(name.startswith("TestCoreLease") for name in tests):
        return "unexpected-replay"
    if suite == "restored":
        if tests != expected_tests["existing"] | expected_tests["replay"]:
            return "not-covered"
    elif case == "M0":
        expected_tests[suite] = tests
        if suite == "replay" and not REQUIRED_REPLAYS <= tests:
            return "not-covered"
    elif tests != expected_tests[suite]:
        return "not-covered"
    if case == "M0":
        return "pass" if result.returncode == 0 else "baseline-failure"
    if result.returncode == 0:
        return "missed"
    signatures = EXISTING_FAILURE if suite == "existing" else REPLAY_FAILURE
    if case in signatures:
        name, pattern = signatures[case]
        matching = [event for event in events if event.get("Test") == name]
        output = "".join(event.get("Output", "") for event in matching)
        if any(event["Action"] == "fail" for event in matching) and re.search(pattern, output):
            return "caught"
    return "unexpected-failure"


def run_tests(case, suite, output, directory, changes, expected_tests):
    command = ["go", "test", "-json", "-count=1", "-timeout=30s"]
    if suite == "existing":
        changes = {**changes, str(REPLAY): ""}
    if suite == "replay":
        command.extend(["-run", "^TestCoreLease"])
    if changes:
        overlay = directory / "overlay.json"
        overlay.write_text(json.dumps({"Replace": changes}))
        command.extend(["-overlay", str(overlay)])
    start = time.monotonic()
    log = output / f"{case}-{suite}.log"
    try:
        result = subprocess.run(
            [*command, "./" + PACKAGE], cwd=ROOT, env=dict(os.environ, GOPROXY="off", GOWORK="off"),
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=150,
        )
        log.write_text(result.stdout)
        status = classify(result, case, suite, expected_tests)
    except subprocess.TimeoutExpired as error:
        log.write_bytes(error.stdout or b"")
        status = "timeout"
    except (OSError, json.JSONDecodeError) as error:
        print(f"{case} {suite}: {error}")
        status = "tool-error"
    return status, f"{time.monotonic() - start:.3f}"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, nargs="?")
    parser.add_argument("case", choices=CHANGES, nargs="?")
    args = parser.parse_args()
    output = (args.output or Path(tempfile.mkdtemp(prefix="corelease-go-"))).resolve()
    if output.is_relative_to(ROOT):
        parser.error("store verification results outside the checkout")
    output.mkdir(parents=True, exist_ok=True)
    print(f"Go results: {output}", flush=True)
    rows = ["case\texisting\treplay\texisting_seconds\treplay_seconds"]
    expected_tests = {}
    passed = True
    for case in ["M0", *([args.case] if args.case else CHANGES)]:
        with tempfile.TemporaryDirectory(prefix="corelease-overlay-") as temporary:
            directory = Path(temporary)
            changes = {} if case == "M0" else mutate(case, directory)
            old, old_time = run_tests(case, "existing", output, directory, changes, expected_tests)
            new, new_time = run_tests(case, "replay", output, directory, changes, expected_tests)
        rows.append("\t".join([case, old, new, old_time, new_time]))
        print(rows[-1], flush=True)
        if case == "M0" and (old, new) != ("pass", "pass"):
            raise SystemExit("unmodified CoreLease failed")
        if case != "M0" and (old not in ("caught", "missed") or new != "caught"):
            passed = False
    restored, elapsed = run_tests("M0", "restored", output, None, {}, expected_tests)
    print(f"restored {restored} {elapsed}s")
    (output / "go.tsv").write_text("\n".join(rows) + "\n")
    if not passed or restored != "pass":
        raise SystemExit("incomplete Go mutation verification")


if __name__ == "__main__":
    main()
