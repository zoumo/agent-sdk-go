"""Exercise the real gates against isolated committed Git fixtures."""
import json
import os
import re
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from textwrap import dedent

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parent.parent


class WorkflowCoverage(unittest.TestCase):
    @staticmethod
    def workflow(name):
        return (REPO / f".github/workflows/{name}.yml").read_text()

    def workflow_jobs(self, name="ci"):
        workflow = self.workflow(name).split("\njobs:\n", 1)[1]
        return dict(re.findall(
            r"(?ms)^  ([a-z0-9_-]+):\n(.*?)(?=^  [a-z0-9_-]+:\n|\Z)", workflow))

    def test_ci_jobs_keep_required_names_and_depend_on_linux_only(self):
        jobs = self.workflow_jobs()
        self.assertCountEqual(jobs, ["checks", "race", "consumer", "release-readiness"])
        for name, job in jobs.items():
            with self.subTest(job=name):
                self.assertIn("    runs-on: ubuntu-24.04", job)
                self.assertNotIn("    matrix:", job)
        self.assertIn("name: ubuntu-24.04 / checks", jobs["checks"])
        self.assertIn("name: ubuntu-24.04 / race", jobs["race"])
        self.assertNotIn("    needs:", jobs["race"])
        ready = jobs["release-readiness"]
        self.assertIn("needs: [checks, race, consumer]", ready)
        self.assertIn("github.event_name == 'push' && github.ref == 'refs/heads/main'", ready)
        self.assertIn("checks: write", ready)
        self.assertIn("name='Release / verified main SHA'", ready)
        self.assertIn('head_sha="$GITHUB_SHA"', ready)

    def test_offline_jobs_prepare_dependencies_and_keep_separate_artifacts(self):
        jobs = self.workflow_jobs()
        config = (REPO / "mise.toml").read_text()
        self.assertIn('go = "1.26.10"', config)
        self.assertIn('golangci-lint = "2.12.2"', config)
        checks = jobs["checks"]
        for dependency in ("ripgrep", "apt-get", "brew install", "go install"):
            self.assertNotIn(dependency, checks)
        self.assertIn("python3 client/codex/scripts/check_whitespace.py", checks)
        self.assertEqual(checks.count("git merge-base --is-ancestor"), 2)
        self.assertIn("git diff --exit-code -- go.mod go.sum", checks)
        for name, command in [("checks", "check"), ("race", "test:race")]:
            with self.subTest(job=name):
                job = jobs[name]
                self.assertIn("version: '2026.5.3'", job)
                self.assertLess(job.index("mise exec -- go mod download"),
                                job.index(f"run: mise run --skip-tools {command}"))
                self.assertIn(f"name: simulation-{name}-ubuntu-24.04", job)
                self.assertRegex(
                    job, r"(?s)- name: Preserve simulation coverage and diagnostics\n"
                         r"        if: always\(\)\n.*?path: \.artifacts/simulation/gates/")
                self.assertNotIn("sdk:test:system:simulation", job)
        self.assertIn("install_args: go", jobs["race"])
        self.assertIn("MISE_DISABLE_TOOLS: golangci-lint", jobs["race"])

    def test_same_repository_pr_consumers_fetch_published_head(self):
        consumer = self.workflow_jobs()["consumer"]
        self.assertIn("    name: External consumer (pushed commit)", consumer)
        self.assertIn("    if: github.event_name != 'pull_request' || "
                      "github.event.pull_request.head.repo.full_name == github.repository", consumer)
        revision = "${{ github.event.pull_request.head.sha || github.sha }}"
        self.assertIn("      SDK_CONSUMER_SHA: " + revision, consumer)
        self.assertIn("          ref: " + revision, consumer)
        self.assertIn("MISE_DISABLE_TOOLS: golangci-lint", consumer)
        self.assertIn('mise run --skip-tools sdk:test:acceptance:consumer -- "$SDK_CONSUMER_SHA"', consumer)
        task = (REPO / "mise-tasks/sdk/test/acceptance/consumer").read_text()
        self.assertIn('bash scripts/check-consumers.sh "$1"', task)
        self.assertIn('bash client/claude/scripts/check-managed-consumer.sh "$1"', task)

    def test_external_consumer_retrieves_exact_commit_through_configured_proxy(self):
        script = (REPO / "scripts/check-consumers.sh").read_text()
        self.assertIn(
            'export GOPROXY="${SDK_CONSUMER_GOPROXY:-https://proxy.golang.org,direct}"',
            script,
        )
        self.assertIn(
            'go mod download -json "github.com/zoumo/agent-sdk-go@$revision"',
            script,
        )
        self.assertNotIn("GOPROXY=direct", script)
        self.assertIn("module.get('Origin', {}).get('Hash') == sys.argv[2]", script)

    def test_replay_ci_keeps_native_matrix_and_release_gates(self):
        package = self.workflow_jobs("replay-package")["package"]
        for name in ("replay-package", "release"):
            self.assertIn("MISE_DISABLE_TOOLS: golangci-lint", self.workflow(name))
        self.assertIn("mise run --skip-tools replay:check:source", package)
        for command in ("--tag", "--allow-untagged"):
            self.assertRegex(package, rf"mise run --skip-tools replay:release .*{command}")
        self.assertIn("mise run --skip-tools replay:test:acceptance:package", package)
        self.assertIn("if: github.ref_type == 'tag'", package)
        release = self.workflow_jobs("release")
        self.assertCountEqual(
            re.findall(r"target: ([a-z0-9-]+), runner:", release["native"]),
            ["linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"],
        )
        self.assertIn("uses: ./.github/workflows/replay-package.yml", release["native"])
        self.assertIn("mise run --skip-tools replay:test:acceptance:consumer", release["consumer"])
        publish = release["publish"]
        self.assertIn("needs: [native, consumer]", publish)
        self.assertIn("contents: write", publish)
        self.assertIn("mise run --skip-tools replay:release:collect", publish)
        self.assertIn("sha256sum --check SHA256SUMS", publish)
        self.assertIn("--verify-tag", publish)

    def test_timings_are_summarized_and_uploaded_on_failure(self):
        sdk = self.workflow_jobs()
        timed = [sdk["checks"], sdk["race"], sdk["consumer"],
                 self.workflow_jobs("replay-package")["package"], self.workflow_jobs("release")["consumer"]]
        for job in timed:
            with self.subTest(job=job.splitlines()[0]):
                self.assertRegex(job, r"Summarize test layer timings\n        if: always\(\)")
                self.assertRegex(job, r"Preserve test layer timings\n        if: always\(\)")
                self.assertIn("include-hidden-files: true", job)
        for name in ("ci", "release", "replay-package"):
            workflow = self.workflow(name)
            self.assertNotRegex(workflow, r"check-offline\.sh|run: make |official-record")
            self.assertRegex(workflow, r"permissions:\n  contents: read")


class OfflineScheduling(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.repo = Path(self.temp.name)
        self.journal = self.repo / ".artifacts/commands.jsonl"
        self.timings = self.repo / ".artifacts/timing"
        self.journal.parent.mkdir()
        (self.repo / ".gitignore").write_text("/.artifacts/\n")
        for rel in ("scripts/check-offline.sh", "scripts/check-source.sh",
                    "scripts/offline-test.sh", "scripts/test-sdk.sh", "scripts/test-replay.sh",
                    "scripts/test_timing.py", "scripts/test-timing.sh",
                    "scripts/replay/with-agent-replay.sh", "scripts/replay/with-build-checkout.sh"):
            target = self.repo / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(REPO / rel, target)
        for rel in ("scripts/check-boundaries.sh", "scripts/check-removed-cli-surfaces.sh",
                    "client/codex/scripts/check_generated.sh"):
            target = self.repo / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text("exit 0\n")
        commands = self.repo / ".artifacts/bin"
        commands.mkdir()
        self.go = commands / "go"
        self.python = commands / "python"
        self.python.write_text(f'#!/bin/sh\ncase "$1" in */test_timing.py) exec "{sys.executable}" "$@";; esac\n')
        self.go.write_text(f"#!{sys.executable}\n" + dedent(r"""
            import json
            import os
            from pathlib import Path
            import subprocess
            import sys

            keys = (
                "GOPROXY", "GOSUMDB", "GOENV", "GOWORK", "CODEX_E2E_STDIO",
                "CLAUDE_E2E", "SDK_REAL_AGENT_E2E", "PI_E2E_CLI", "AGENT_SDK_TEST_PI_CLI",
            )
            args = sys.argv[1:]
            operation = args[0]
            with open(os.environ["SDK_CI_TEST_JOURNAL"], "a") as journal:
                journal.write(json.dumps({"args": args, "env": {key: os.environ.get(key) for key in keys}}) + "\n")
            if args == ["env", "GOVERSION"]:
                print("go1.26.10")
            elif operation == "build" and "-o" in args:
                output = Path(args[args.index("-o") + 1])
                mode = "race" if "-race" in args else "normal"
                output.write_text("#!/bin/sh\n# " + mode + "\necho agent-replay devel\n")
                output.chmod(0o755)
            elif operation == "version":
                revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
                print("path github.com/zoumo/agent-sdk-go/cmd/agent-replay")
                print("build vcs.revision=" + revision)
                print("build vcs.modified=false")
                if "# race" in Path(args[2]).read_text():
                    print("build -race=true")
            elif operation == "test":
                kind = "race" if "-race" in args else "test"
                if "./replay/internal/corpus/conformance" in args:
                    kind = "cli-" + kind
                elif "^TestSimulationGate$" in args:
                    kind = "gate-" + kind
                elif "^TestSimulationCase$" in args:
                    kind = "case"
                if os.environ.get("SDK_CI_TEST_FAILURE") == kind:
                    print("injected failure: " + kind, file=sys.stderr)
                    sys.exit(23)
        """))
        for executable in (self.go, self.python):
            executable.chmod(0o755)
        subprocess.run(["git", "init", "-q"], cwd=self.repo, check=True)
        subprocess.run(["git", "add", "."], cwd=self.repo, check=True)
        subprocess.run(["git", "-c", "user.email=test@example.invalid", "-c", "user.name=CI",
                        "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
                        "commit", "-qm", "test fixture"], cwd=self.repo, check=True)

    def environment(self, mode, failure):
        environment = dict(os.environ, GO=str(self.go), PYTHON=str(self.python),
                           AGENT_SDK_TEST_MODE=mode, SDK_TEST_TIMING_DIR=str(self.timings),
                           SDK_CI_TEST_JOURNAL=str(self.journal), SDK_CI_TEST_FAILURE=failure,
                           GOPROXY="https://example.invalid", GOSUMDB="sum.golang.org",
                           CODEX_E2E_STDIO="1", CLAUDE_E2E="1", SDK_REAL_AGENT_E2E="1",
                           PI_E2E_CLI="/unused/pi", AGENT_SDK_TEST_PI_CLI="/unused/pi")
        for name in ("AGENT_REPLAY_BIN", "AGENT_REPLAY_NORMAL_BIN", "AGENT_REPLAY_RACE_BIN",
                     "SDK_TEST_TIMING_PARENT"):
            environment.pop(name, None)
        return environment

    def run_entry(self, script, *args, mode="normal", failure=""):
        self.journal.unlink(missing_ok=True)
        shutil.rmtree(self.timings, ignore_errors=True)
        result = subprocess.run(["bash", f"scripts/{script}.sh", *args], cwd=self.repo,
                                env=self.environment(mode, failure), text=True, capture_output=True, timeout=60)
        commands = [json.loads(line) for line in self.journal.read_text().splitlines()]
        records = [json.loads(path.read_text()) for path in self.timings.glob("*.json")]
        return result, commands, records

    @staticmethod
    def go_tests(commands):
        return [row["args"] for row in commands if row["args"][0] == "test"]

    def test_sdk_aggregate_runs_system_examples_and_gate_once(self):
        selections = {}
        for mode in ("normal", "race"):
            with self.subTest(mode=mode):
                result, commands, records = self.run_entry("test-sdk", "all", mode=mode)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertCountEqual([row["layer"] for row in records],
                                      ["component", "component-integration", "system"])
                self.assertTrue(all(row["scope"] == "layer" and row["mode"] == mode for row in records))
                tests = self.go_tests(commands)
                gate = [args for args in tests if "^TestSimulationGate$" in args]
                self.assertEqual(len(gate), 1)
                self.assertEqual(gate[0][-1], "./tests/simulation")
                self.assertEqual(sum("^Example" in args for args in tests), 1)
                self.assertEqual(sum(row["args"][0] == "run" for row in commands), 5)
                self.assertTrue(all(("-race" in args) == (mode == "race") for args in tests))
                selections[mode] = [[arg for arg in args if not arg.startswith("-timeout=") and arg != "-race"]
                                    for args in tests]
                for row in commands:
                    if row["args"][0] in ("test", "run"):
                        self.assertEqual(row["env"], {
                            "GOPROXY": "off", "GOSUMDB": "off", "GOENV": "off", "GOWORK": "off",
                            "CODEX_E2E_STDIO": "0", "CLAUDE_E2E": "0", "SDK_REAL_AGENT_E2E": "0",
                            "PI_E2E_CLI": "", "AGENT_SDK_TEST_PI_CLI": "",
                        })
        self.assertEqual(selections["normal"], selections["race"])

    def test_replay_aggregate_shares_cli_and_keeps_each_layer_under_total(self):
        for mode in ("normal", "race"):
            with self.subTest(mode=mode):
                result, commands, records = self.run_entry("test-replay", "all", mode=mode)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                root, = [row for row in records if row["scope"] == "aggregate"]
                children = [row for row in records if row["parent_id"] == root["id"]]
                self.assertEqual(len(records), 1 + len(children))
                self.assertCountEqual([row["layer"] for row in children if row["scope"] == "layer"],
                                      ["component", "component-integration", "system"])
                preparations = [row["task"] for row in children if row["scope"] == "preparation"]
                self.assertCountEqual(preparations, ["replay:test:cli:normal"] +
                                      (["replay:test:cli:race"] if mode == "race" else []))
                builds = [row["args"] for row in commands if row["args"][0] == "build"]
                self.assertEqual(["-race" in args for args in builds], [False] + ([True] if mode == "race" else []))
                cli, = [args for args in self.go_tests(commands) if "./replay/internal/corpus/conformance" in args]
                self.assertEqual("-race" in cli, mode == "race")

    def test_standalone_simulation_and_case_select_one_suite(self):
        for lane, test, arg in (
            ("simulation", "TestSimulationGate", "-simulation.jobs=2"),
            ("case", "TestSimulationCase", "-simulation.recording=/tmp/external capture"),
        ):
            with self.subTest(lane=lane):
                result, commands, records = self.run_entry("test-sdk", lane, arg)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                args, = self.go_tests(commands)
                self.assertEqual(args[-4:], ["-run", f"^{test}$", "./tests/simulation", arg])
                record, = records
                self.assertEqual((record["layer"], record["scope"], record["task"]),
                                 ("system", "scenario", f"sdk:test:system:{lane}"))
                self.assertIsNone(record["parent_id"])

    def test_failures_keep_exit_status_and_later_layers_are_absent(self):
        for script, args, mode, failure, task in (
            ("test-sdk", ["all"], "normal", "test", "sdk:test:component"),
            ("test-sdk", ["simulation"], "normal", "gate-test", "sdk:test:system:simulation"),
            ("test-sdk", ["case"], "normal", "case", "sdk:test:system:case"),
            ("test-replay", ["all"], "normal", "cli-test", "replay:test:system"),
            ("test-replay", ["all"], "race", "cli-race", "replay:test:system"),
        ):
            with self.subTest(task=task, mode=mode):
                result, _, records = self.run_entry(script, *args, mode=mode, failure=failure)
                self.assertEqual(result.returncode, 23, result.stdout + result.stderr)
                record, = [row for row in records if row["task"] == task]
                self.assertEqual((record["result"], record["exit_code"]), ("failed", 23))
                self.assertGreater(record["elapsed_ns"], 0)
                self.assertIn("failed (23)", result.stdout)
                if task == "sdk:test:component":
                    self.assertEqual(len(records), 1)
                    env = self.environment(mode, failure)
                    summary = subprocess.run([sys.executable, "scripts/test_timing.py", "summary"],
                                             cwd=self.repo, env=env, text=True, capture_output=True, check=True)
                    self.assertIn("| sdk | system |  |  | not executed |", summary.stdout)
                    report = json.loads((self.timings / "summary.json").read_text())
                    self.assertEqual(sum(row["result"] == "not-executed" for row in report["layers"]), 9)

    def test_replay_invalid_mode_is_timed_as_failure(self):
        result, commands, records = self.run_entry("test-replay", "component", mode="invalid")
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn("AGENT_SDK_TEST_MODE must be normal or race", result.stderr)
        self.assertEqual(self.go_tests(commands), [])
        record, = records
        self.assertEqual((record["task"], record["result"], record["exit_code"]),
                         ("replay:test:component", "failed", 2))

    def test_transitional_entries_keep_checks_race_and_simulation(self):
        for arguments, mode_count in (([], 2), (["parallel"], 2), (["checks"], 1), (["test"], 1), (["race"], 1)):
            with self.subTest(arguments=arguments):
                result, commands, records = self.run_entry("check-offline", *arguments)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertEqual(sum("^TestSimulationGate$" in args for args in self.go_tests(commands)), mode_count)
                replay = [row for row in records if row["task"] == "replay:test"]
                expected = ["normal", "race"] if mode_count == 2 else (["race"] if arguments == ["race"] else ["normal"])
                self.assertCountEqual([row["mode"] for row in replay], expected)
        result, commands, _ = self.run_entry("check-offline", "e2e")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        test, = self.go_tests(commands)
        self.assertIn("^TestSimulationGate$", test)

    def test_transitional_failures_reach_the_caller(self):
        for lane, failure in (("all", "test"), ("parallel", "test"), ("checks", "cli-test"),
                              ("test", "test"), ("race", "cli-race"), ("e2e", "gate-test")):
            with self.subTest(lane=lane):
                result, _, _ = self.run_entry("check-offline", lane, failure=failure)
                self.assertEqual(result.returncode, 1 if lane == "parallel" else 23, result.stdout + result.stderr)
                self.assertIn("injected failure: " + failure, result.stdout + result.stderr)
                if lane == "parallel":
                    self.assertIn("===== test (failed) =====", result.stdout)


class CIGates(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.repo = Path(self.temp.name)
        self.run_cmd("git", "init", "-q", check=True)
        self.run_cmd("git", "config", "user.name", "CI fixture")
        self.run_cmd("git", "config", "user.email", "fixture@example.invalid")
        self.run_cmd("git", "config", "commit.gpgsign", "false")
        (self.repo / "sample").write_text("clean\n")
        self.initial = self.commit()

    def run_cmd(self, *args, **kwargs):
        return subprocess.run(args, cwd=self.repo, text=True, input="",
                              capture_output=True, **kwargs)

    def commit(self):
        self.run_cmd("git", "add", ".", check=True)
        self.run_cmd("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture", check=True)
        return self.run_cmd("git", "rev-parse", "HEAD", check=True).stdout.strip()

    def whitespace(self, name, event):
        path = self.repo / ".git/event.json"
        path.write_text(json.dumps(event))
        return self.run_cmd(sys.executable, str(ROOT / "scripts/check_whitespace.py"),
                            env={**os.environ, "GITHUB_EVENT_NAME": name,
                                 "GITHUB_EVENT_PATH": str(path)})

    def test_push_manual_and_pr_detect_committed_whitespace(self):
        # A clean checkout must still reject a commit with trailing whitespace.
        (self.repo / "sample").write_text("bad trailing space \n")
        head = self.commit()
        self.assertEqual(self.run_cmd("git", "diff", "--check").returncode, 0)
        events = [("push", {"before": self.initial}),
                  ("workflow_dispatch", {}),
                  ("pull_request", {"pull_request": {
                      "base": {"sha": self.initial}, "head": {"sha": head}}})]
        for name, event in events:
            with self.subTest(event=name):
                result = self.whitespace(name, event)
                self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn("trailing whitespace", result.stdout)

    def test_push_checks_the_entire_multi_commit_range(self):
        (self.repo / "sample").write_text("bad earlier commit \n")
        self.commit()
        (self.repo / "later").write_text("clean later commit\n")
        self.commit()
        # The latest commit is clean, but the push still introduces bad whitespace.
        self.assertEqual(self.whitespace("workflow_dispatch", {}).returncode, 0)
        result = self.whitespace("push", {"before": self.initial})
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("trailing whitespace", result.stdout)

    def test_initial_push_and_root_manual(self):
        for name, event in [("push", {"before": "0" * 40}), ("workflow_dispatch", {})]:
            self.assertEqual(self.whitespace(name, event).returncode, 0)
        # Include bad whitespace in a newly created branch's whole tree.
        (self.repo / "sample").write_text("bad \n")
        self.commit()
        result = self.whitespace("push", {"before": "0" * 40})
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("trailing whitespace", result.stdout)

    def test_pr_uses_merge_base_not_new_base_changes(self):
        self.run_cmd("git", "checkout", "-qb", "topic", check=True)
        (self.repo / "topic").write_text("clean topic\n")
        head = self.commit()
        self.run_cmd("git", "checkout", "--detach", self.initial, check=True)
        (self.repo / "base-only").write_text("existing base whitespace \n")
        base = self.commit()
        result = self.whitespace("pull_request", {"pull_request": {
            "base": {"sha": base}, "head": {"sha": head}}})
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn(self.initial + " -> " + head, result.stdout)

    def test_missing_or_invalid_push_base_fails_closed(self):
        for base in ["f" * 40, "--all"]:
            self.assertNotEqual(self.whitespace("push", {"before": base}).returncode, 0)

    def test_generation_reproduces_and_rejects_committed_drift(self):
        paths = ["scripts/generate_protocol.py", "scripts/check_generated.sh",
                 "types/schema.json", "types/types_generated.go",
                 "types/schema_generated_test.go"]
        for rel in paths:
            dest = self.repo / rel
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(ROOT / rel, dest)
        self.commit()
        result = self.run_cmd("bash", "scripts/check_generated.sh")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        # Commit the drift: generation must change HEAD's file and fail git diff.
        for rel in ["types/types_generated.go", "types/schema_generated_test.go"]:
            with self.subTest(output=rel):
                target = self.repo / rel
                target.write_text(target.read_text() + "// committed drift\n")
                self.commit()
                result = self.run_cmd("bash", "scripts/check_generated.sh")
                self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn("committed drift", result.stdout)
                self.commit()  # commit the regenerated baseline for the next case


if __name__ == "__main__":
    unittest.main()
