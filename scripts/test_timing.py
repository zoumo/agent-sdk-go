"""Record wall-clock test results and summarize the layers covered by a run."""

import argparse
import json
import os
from pathlib import Path
import platform
import subprocess
import sys
import time
import uuid


LAYERS = ("component", "component-integration", "system", "system-integration", "acceptance")


def timing_directory():
    return Path(os.environ.get("SDK_TEST_TIMING_DIR") or ".artifacts/test-timing").absolute()


def git_revision():
    result = subprocess.run(["git", "rev-parse", "HEAD"], capture_output=True, text=True)
    return result.stdout.strip() if result.returncode == 0 else None


def run_command(command, env):
    try:
        code = subprocess.call(command, env=env)
        return code if code >= 0 else 128 - code
    except OSError as error:
        print(error, file=sys.stderr)
        return 127 if isinstance(error, FileNotFoundError) else 126


def measure(product, layer, scope, task, mode, go_version, action):
    directory = timing_directory()
    identifier = uuid.uuid4().hex
    parent = os.environ.get("SDK_TEST_TIMING_PARENT")
    env = dict(os.environ, SDK_TEST_TIMING_DIR=str(directory), SDK_TEST_TIMING_PARENT=identifier)
    revision = git_revision()
    target_revision = env.pop("SDK_TEST_TIMING_TARGET_REVISION", None) or None

    start = time.monotonic_ns()
    code = 1
    try:
        code = action(env)
    finally:
        elapsed = time.monotonic_ns() - start
        saved = write_record(directory, identifier, parent, revision, target_revision, product, layer,
                             scope, task, mode, go_version, code, elapsed)
    return code or (0 if saved else 1)


def write_record(directory, identifier, parent, revision, target_revision, product, layer,
                 scope, task, mode, go_version, code, elapsed):
    result = "passed" if code == 0 else "failed"
    if task == "sdk:test:system-integration" and code == 3:
        result = "untriggered"
    record = {
        "schema_version": 1,
        "id": identifier,
        "parent_id": parent,
        "product": product,
        "layer": None if layer == "-" else layer,
        "task": task,
        "scope": scope,
        "mode": mode,
        "result": result,
        "exit_code": code,
        "elapsed_ns": elapsed,
        "revision": revision,
        "target_revision": target_revision,
        "environment": {
            "os": platform.system(),
            "arch": platform.machine(),
            "go_version": go_version,
            "github_workflow": os.environ.get("GITHUB_WORKFLOW"),
            "github_job": os.environ.get("GITHUB_JOB"),
            "github_run_id": os.environ.get("GITHUB_RUN_ID"),
            "github_run_attempt": os.environ.get("GITHUB_RUN_ATTEMPT"),
            "github_ref_type": os.environ.get("GITHUB_REF_TYPE"),
        },
    }
    layer = record["layer"] or scope
    print(f"Test timing | {product} {layer} | {task} | {mode} | "
          f"{result} ({code}) | {elapsed / 1e9:.3f}s", flush=True)
    try:
        directory.mkdir(parents=True, exist_ok=True)
        pending = directory / f"{identifier}.tmp"
        pending.write_text(json.dumps(record, sort_keys=True) + "\n")
        pending.replace(directory / f"{identifier}.json")
    except OSError as error:
        print(f"Could not save test timing in {directory}: {error}", file=sys.stderr)
        return False
    return True


def print_summary_row(row):
    print(f'| {row["product"]} | {row.get("layer") or ""} | {row.get("scope") or "unknown"} | '
          f'`{row["task"]}` | {row["mode"]} | {row["result"]} | {row["elapsed_ns"] / 1e9:.3f}s | '
          f'{row.get("revision") or "unknown"} | {row.get("target_revision") or ""} |')


def summarize():
    directory = timing_directory()
    directory.mkdir(parents=True, exist_ok=True)
    records = [json.loads(path.read_text()) for path in sorted(directory.glob("[0-9a-f]" * 32 + ".json"))]
    layers = []
    print("## Test timings")
    print()
    print("| Product | Layer | Scope | Task | Mode | Result | Wall time | Revision | Target revision |")
    print("| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for product in ("sdk", "replay"):
        for layer in LAYERS:
            runs = [row for row in records if row["product"] == product
                    and row.get("layer") == layer and row.get("scope") == "layer"]
            layers.append({"product": product, "layer": layer, "scope": "layer",
                           "result": "recorded" if runs else "not-executed",
                           "record_ids": [row["id"] for row in runs]})
            if not runs:
                print(f"| {product} | {layer} | layer |  |  | not executed |  |  |  |")
            for row in runs:
                print_summary_row(row)
    for row in sorted(records, key=lambda item: (item["product"], item["mode"], item["task"])):
        if row.get("scope") != "layer" or row.get("layer") not in LAYERS:
            print_summary_row(row)
    (directory / "summary.json").write_text(
        json.dumps({"schema_version": 2, "layers": layers, "records": records}, indent=2) + "\n")
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="action", required=True)
    commands.add_parser("summary")
    run = commands.add_parser("run")
    run.add_argument("product", choices=("sdk", "replay"))
    run.add_argument("layer", choices=(*LAYERS, "-"))
    run.add_argument("scope", choices=("layer", "scenario", "aggregate", "preparation"))
    run.add_argument("task")
    run.add_argument("mode")
    run.add_argument("go_version")
    run.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    if args.action == "summary":
        return summarize()
    if not args.command:
        parser.error("expected -- COMMAND [ARG ...]")
    return measure(args.product, args.layer, args.scope, args.task, args.mode, args.go_version,
                   lambda env: run_command(args.command, env))


if __name__ == "__main__":
    sys.exit(main())
