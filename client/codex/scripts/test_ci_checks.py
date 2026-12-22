"""Check hosted workflow contracts and exercise local gates in isolated Git fixtures."""

from itertools import product
import json
import os
import re
from pathlib import Path
import runpy
import shutil
import subprocess
import sys
import tempfile
import tomllib
import unittest
from textwrap import dedent
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]
REPO = ROOT.parent.parent


def fixture_environment(**overrides):
    return {**os.environ, **overrides, "GIT_TRACE2": "0", "GIT_TRACE2_PERF": "0", "GIT_TRACE2_EVENT": "0"}


class WorkflowCoverage(unittest.TestCase):
    @staticmethod
    def workflow(name):
        return (REPO / f".github/workflows/{name}.yml").read_text()

    def workflow_jobs(self, name="ci"):
        workflow = self.workflow(name).split("\njobs:\n", 1)[1]
        return dict(re.findall(
            r"(?ms)^  ([a-z0-9_-]+):\n(.*?)(?=^  [a-z0-9_-]+:\n|\Z)", workflow))

    def test_ci_keeps_triggers_and_exact_commit_release_gate(self):
        workflow = self.workflow("ci")
        self.assertIn("\non:\n  push:\n    branches: [main]\n  pull_request:\n  workflow_dispatch:\n",
                      workflow)
        self.assertIn("group: sdk-checks-${{ github.workflow }}-${{ github.event_name }}-${{ github.ref }}",
                      workflow)
        self.assertIn("cancel-in-progress: true", workflow)
        offline = self.workflow("offline-product-tests")
        for name in ("CODEX_E2E_STDIO", "CODEX_E2E_INTERACTIONS", "CODEX_E2E_WEBSOCKET",
                     "CLAUDE_E2E", "SDK_REAL_AGENT_E2E"):
            self.assertIn(f"\n  {name}: '0'\n", offline)
        for name in ("PI_E2E_CLI", "AGENT_SDK_TEST_PI_CLI"):
            self.assertIn(f"\n  {name}: ''\n", offline)
        jobs = self.workflow_jobs()
        self.assertCountEqual(jobs, ["test-build", "pressure", "pressure-candidate", "source", "formal", "sdk-normal", "replay-normal",
                                     "sdk-race", "replay-race", "checks", "race", "consumer", "release-readiness"])
        for name in ("test-build", "source", "formal", "consumer"):
            with self.subTest(job=name):
                self.assertIn("    runs-on: ubuntu-26.04\n", jobs[name])
                self.assertNotIn("\n    needs:", jobs[name])
                self.assertNotIn("continue-on-error:", jobs[name])
        self.assertEqual([name for name, job in jobs.items() if "\n    permissions:" in job],
                         ["release-readiness"])
        ready = jobs["release-readiness"]
        self.assertIn("needs: [checks, race, consumer]", ready)
        self.assertIn("    if: always() && github.event_name == 'push' && github.ref == 'refs/heads/main'\n",
                      ready)
        self.assertIn("checks: write", ready)
        self.assertIn("name='Release / verified main SHA'", ready)
        self.assertIn('head_sha="$GITHUB_SHA"', ready)
        for job in ("checks", "race", "consumer"):
            self.assertIn(f"${{{{ needs.{job}.result }}}}", ready)

    def test_pressure_group_completes_after_first_round_fails(self):
        runner = runpy.run_path(str(REPO / "tests/pressure/run.py"))
        with tempfile.TemporaryDirectory() as tmp:
            driver = Path(tmp) / "pressure"
            driver.write_text(dedent("""\
                #!/bin/sh
                while [ "$1" != "-report" ]; do shift; done
                echo '{}' > "$2"
                case "$2" in */input-1/sessions.json) exit 7 ;; esac
            """))
            driver.chmod(0o755)
            argv = ["run.py", "--provider", "codex", "--group", "input-output",
                    "--driver", str(driver), "--artifacts", tmp]
            with patch.object(sys, "argv", argv), patch.dict(runner["main"].__globals__, validate_driver=lambda _: None):
                self.assertEqual(runner["main"](), 1)
            rounds = json.loads((Path(tmp) / "summary.json").read_text())["rounds"]
            self.assertEqual([(r["scenario"], r["number"], r["passed"], r["exit_code"]) for r in rounds],
                             [("input", 1, False, 7), ("input", 2, True, 0),
                              ("output", 1, True, 0), ("output", 2, True, 0)])

    def test_pressure_driver_requires_clean_build(self):
        validate = runpy.run_path(str(REPO / "tests/pressure/run.py"))["validate_driver"]
        settings = {"GOOS": "linux", "GOARCH": "amd64", "vcs.revision": "abc"}
        for modified in (None, "true", "false"):
            if modified is not None:
                settings["vcs.modified"] = modified
            info = {"Path": "github.com/zoumo/agent-sdk-go/internal/testsupport/pressure",
                    "GoVersion": "go1.27.4",
                    "Settings": [{"Key": key, "Value": value} for key, value in settings.items()]}
            outputs = [json.dumps(info), "go1.27.4\nlinux\namd64", "abc"]
            with self.subTest(modified=modified), patch.object(subprocess, "check_output", side_effect=outputs):
                if modified == "false":
                    validate(Path(sys.executable))
                else:
                    with self.assertRaises(ValueError):
                        validate(Path(sys.executable))

    def test_pressure_runs_independent_linux_jobs_for_all_providers(self):
        caller = self.workflow_jobs()["pressure"]
        self.assertEqual(caller.strip(), "needs: test-build\n    uses: ./.github/workflows/sdk-pressure.yml")
        candidate = self.workflow_jobs()["pressure-candidate"]
        self.assertIn("    needs: test-build\n", candidate)
        self.assertIn("if: github.event_name == 'workflow_dispatch' && inputs.pressure_codex_output != ''", candidate)
        self.assertIn("uses: ./.github/workflows/sdk-pressure.yml", candidate)
        self.assertIn("candidate_output: ${{ inputs.pressure_codex_output }}", candidate)
        job = self.workflow_jobs("sdk-pressure")["baseline"]
        self.assertIn("runs-on: ubuntu-26.04\n", job)
        self.assertIn("fail-fast: false\n", job)
        providers = ["codex", "claude", "antigravity", "pi"]
        scenarios = ["output", "input", "mixed10", "mixed50", "ratio"]
        groups = runpy.run_path(str(REPO / "tests/pressure/run.py"))["GROUPS"]
        self.assertEqual(groups, {"input-output": ("input", "output"), "mixed": ("mixed10", "mixed50", "ratio")})
        self.assertCountEqual([scenario for group in groups.values() for scenario in group], scenarios)
        for matrix, values, only_candidate in (("provider", providers, "codex"), ("group", list(groups), "output")):
            all_values = json.dumps(values, separators=(",", ":"))
            self.assertIn(f"""{matrix}: ${{{{ fromJSON(inputs.candidate_output != '' && '["{only_candidate}"]' || '{all_values}') }}}}""", job)
        rates = json.loads((REPO / "tests/pressure/ci-2c4g.json").read_text())
        self.assertCountEqual(rates, providers)
        for provider, profile in rates.items():
            with self.subTest(provider=provider):
                self.assertCountEqual(profile, scenarios)
                for pair in profile.values():
                    self.assertEqual(len(pair), 2)
                    self.assertTrue(all(type(rate) is int and rate > 0 for rate in pair))
                self.assertEqual(profile["output"][0], 1)
                self.assertEqual(profile["input"][1], 1)
                self.assertEqual(profile["mixed10"][0], 10)
                self.assertEqual(profile["mixed50"][0], 50)
                self.assertEqual(profile["ratio"][0] * 5, profile["ratio"][1] * 2)
        for fragment in (
            "uses: actions/download-artifact@", "name: pressure-driver", "path: ${{ runner.temp }}/pressure-driver",
            "PRESSURE_GROUP: ${{ matrix.group }}", "PROVIDER: ${{ matrix.provider }}",
            "CANDIDATE_OUTPUT: ${{ inputs.candidate_output }}",
            'driver="$RUNNER_TEMP/pressure-driver/pressure"', 'chmod +x "$driver"',
            'args=(--ci-2c4g --driver "$driver")', 'if [[ -n "$CANDIDATE_OUTPUT" ]]; then',
            'args+=(--scenario output --candidate-output "$CANDIDATE_OUTPUT")',
            'args+=(--group "$PRESSURE_GROUP")',
            'python3 tests/pressure/run.py "${args[@]}" --provider "$PROVIDER" --artifacts "$RUNNER_TEMP/pressure"',
            "name: pressure-${{ matrix.provider }}-${{ matrix.group }}${{ inputs.candidate_output != '' && '-candidate' || '' }}",
            "if: always()",
        ):
            self.assertIn(fragment, job)
        self.assertNotIn("continue-on-error:", job)

    def test_source_job_verifies_ancestry_quality_and_build(self):
        config = (REPO / "mise.toml").read_text()
        self.assertIn('go = "1.27.4"', config)
        self.assertIn('golangci-lint = "2.15.0"', config)
        source = self.workflow_jobs()["source"]
        for dependency in ("ripgrep", "apt-get", "brew install", "go install"):
            self.assertNotIn(dependency, source)
        self.assertIn("python3 client/codex/scripts/check_whitespace.py", source)
        self.assertEqual(source.count("git merge-base --is-ancestor"), 2)
        self.assertIn("git diff --exit-code -- go.mod go.sum", source)
        self.assertIn("fetch-depth: 0", source)
        self.assertIn("version: '2026.5.3'", source)
        self.assertLess(source.index("mise exec -- go mod download"),
                        source.index("run: mise run --skip-tools"))
        self.assertEqual(re.findall(r"run: mise run --skip-tools (.+)", source),
                         ["fmt:check", "lint", "validate-harness", "sdk:test:pi-extension-version",
                          "quality", "build"])

    def test_formal_job_always_runs_all_models(self):
        job = self.workflow_jobs()["formal"]
        self.assertNotRegex(job, r"(?m)^    if:")
        self.assertNotIn("continue-on-error:", job)
        self.assertNotIn("python", job.lower())
        self.assertEqual(re.findall(r"run: mise run --skip-tools (.+)", job), ["verify:formal"])
        steps = job.split("\n      - ")[1:]
        for command in ('          bash verification/install.sh "$RUNNER_TEMP/formal"',
                        "        run: mise exec -- go test -count=1 ./verification/...",
                        "        run: mise run --skip-tools verify:formal"):
            selected = [step for step in steps if command in step.splitlines()]
            self.assertEqual(len(selected), 1, command)
            self.assertNotRegex(selected[0], r"(?m)^ *if:")
        self.assertIn("TLA2TOOLS: ${{ runner.temp }}/formal/tla2tools.jar", job)
        self.assertIn("LEAN_SYSROOT: ${{ runner.temp }}/formal/lean", job)
        tasks = tomllib.loads((REPO / "mise.toml").read_text())["tasks"]
        self.assertEqual(tasks["verify:formal"]["run"], "go run ./verification/cmd/verify-formal")
        self.assertEqual(tasks["verify:formal:mutations"]["run"],
                         "go run ./verification/cmd/verify-formal mutations")
        for path in (REPO / "mise-tasks/verify/formal").iterdir():
            self.assertIn(f'exec go run ./verification/cmd/verify-formal -case {path.name} "$@"',
                          path.read_text().splitlines())
            self.assertNotIn("python", path.read_text().lower())
        self.assertNotIn("python", (REPO / "verification/install.sh").read_text().lower())

    def test_shared_build_artifacts(self):
        job = self.workflow_jobs()["test-build"]
        self.assertEqual(job.count("uses: actions/checkout@"), 1)
        self.assertIn("persist-credentials: false", job)
        self.assertIn("mise exec -- go mod download", job)
        self.assertIn('mise exec -- go build -o "$RUNNER_TEMP/pressure" ./internal/testsupport/pressure', job)
        for flags, binary in (("", "agent-replay"), ("--race ", "agent-replay-race")):
            self.assertIn(f'mise exec -- bash scripts/replay/with-agent-replay.sh {flags}'
                          f'--build-output "$RUNNER_TEMP/{binary}" true', job)
        uploads = [step for step in job.split("\n      - ") if step.startswith("uses: actions/upload-artifact@")]
        self.assertEqual(len(uploads), 2)
        for upload, name, files in zip(uploads, ("pressure-driver", "replay-cli"),
                                       (["pressure"], ["agent-replay", "agent-replay-race"])):
            self.assertIn(f"name: {name}\n", upload)
            self.assertIn("overwrite: true", upload)
            self.assertIn("if-no-files-found: error", upload)
            self.assertEqual(re.findall(r"^ +\$\{\{ runner.temp \}\}/(.+)$", upload, re.M), files)

    def test_product_checks_call_the_offline_workflow_independently(self):
        jobs = self.workflow_jobs()
        groups = {"sdk": ["component-system", "integration"], "replay": ["component-integration", "official", "core"]}
        for product_name, mode in product(groups, ("normal", "race")):
            name = f"{product_name}-{mode}"
            with self.subTest(job=name):
                expected = [f"name: ubuntu-26.04 / {product_name} / {mode}"]
                if mode == "race":
                    expected[0] += " / ${{ matrix.group }}"
                if product_name == "replay":
                    expected.append("    needs: test-build")
                if mode == "race":
                    expected.extend(["    strategy:", "      fail-fast: false", "      matrix:",
                                     f"        group: [{', '.join(groups[product_name])}]"])
                expected.extend(["    uses: ./.github/workflows/offline-product-tests.yml", "    with:",
                                 f"      product: {product_name}", f"      mode: {mode}"])
                if mode == "race":
                    expected.append("      group: ${{ matrix.group }}")
                self.assertEqual(jobs[name].strip().splitlines(), expected)

    def test_same_repository_pr_job_count(self):
        jobs = self.workflow_jobs()
        single = set(jobs) - {"pressure-candidate", "release-readiness", "pressure", "sdk-race", "replay-race"}
        for name in single:
            self.assertNotIn("strategy:", jobs[name])
        pressure = self.workflow_jobs("sdk-pressure")["baseline"]
        providers, groups = re.findall(r"\|\| '(\[.*?\])'", pressure)
        pressure_count = len(json.loads(providers)) * len(json.loads(groups))
        race_count = sum(len(re.search(r"group: \[(.+)\]", jobs[name]).group(1).split(","))
                         for name in ("sdk-race", "replay-race"))
        package = self.workflow_jobs("replay-package")
        self.assertEqual(list(package), ["package"])
        self.assertNotIn("strategy:", package["package"])
        self.assertEqual(len(single) + pressure_count + race_count + len(package), 22)

    def test_offline_workflow_runs_mise_and_archives_by_product_and_mode(self):
        workflow = self.workflow("offline-product-tests")
        self.assertIn("\non:\n  workflow_call:\n", workflow)
        jobs = self.workflow_jobs("offline-product-tests")
        self.assertEqual(list(jobs), ["test"])
        job = jobs["test"]
        self.assertIn("runs-on: ubuntu-26.04\n", job)
        self.assertNotRegex(job, r"(?m)^    (if|strategy|continue-on-error):")
        self.assertIn("AGENT_SDK_TEST_MODE: ${{ inputs.mode }}\n", job)
        self.assertIn("CI_TEST_PRODUCT: ${{ inputs.product }}\n", job)
        self.assertIn("version: '2026.5.3'", job)
        self.assertIn("install_args: go", job)
        self.assertIn("MISE_DISABLE_TOOLS: golangci-lint", workflow)
        self.assertIn("CI_TEST_GROUP: ${{ inputs.group }}", job)
        self.assertIn("uses: actions/download-artifact@", job)
        self.assertIn("name: replay-cli\n          path: ${{ runner.temp }}/replay-cli", job)
        self.assertEqual(job.count("if: inputs.product == 'replay'"), 2)
        self.assertIn('cd "$RUNNER_TEMP/replay-cli"', job)
        self.assertIn("chmod +x agent-replay agent-replay-race", job)
        for mode, binary in (("NORMAL", "agent-replay"), ("RACE", "agent-replay-race")):
            self.assertIn(f'echo "AGENT_REPLAY_{mode}_BIN=$PWD/{binary}" >> "$GITHUB_ENV"', job)
        marker = "        env:\n          GOPROXY: 'off'\n          GOSUMDB: 'off'\n        run: |\n"
        self.assertLess(job.index("mise exec -- go mod download"), job.index(marker))
        script = dedent(job.split(marker, 1)[1].split("\n      - ", 1)[0])
        stub = 'mise() { echo "$@"; [[ "$3" != "$FAIL_TASK" ]]; }\n'
        for product_name, mode, group, tasks in (
            ("sdk", "normal", "", ["sdk:test"]),
            ("replay", "normal", "", ["replay:test"]),
            ("sdk", "race", "component-system", ["sdk:test:component", "sdk:test:system"]),
            ("sdk", "race", "integration", ["sdk:test:component-integration"]),
            ("replay", "race", "component-integration", ["replay:test:component", "replay:test:component-integration"]),
            ("replay", "race", "official", ["replay:test:system:official"]),
            ("replay", "race", "core", ["replay:test:system:core"]),
        ):
            for failure in ["", *tasks]:
                with self.subTest(product=product_name, mode=mode, group=group, failure=failure):
                    env = fixture_environment(CI_TEST_PRODUCT=product_name, AGENT_SDK_TEST_MODE=mode,
                                              CI_TEST_GROUP=group, FAIL_TASK=failure)
                    result = subprocess.run(["bash", "-eo", "pipefail", "-c", stub + script],
                                            env=env, capture_output=True, text=True)
                    self.assertEqual(result.stdout.splitlines(), [f"run --skip-tools {task}" for task in tasks])
                    self.assertEqual(result.returncode, int(bool(failure)), result.stderr)
        scope = "${{ inputs.mode == 'normal' && 'checks' || format('race-{0}', inputs.group) }}"
        self.assertIn(f"CI_TEST_ARTIFACT_SCOPE: {scope}\n", job)
        self.assertIn(f"SDK_TEST_TIMING_DIR: .artifacts/test-timing/${{{{ inputs.product }}}}-{scope}\n", job)
        self.assertIn(
            "name: ${{ env.CI_TEST_PRODUCT }}-${{ env.CI_TEST_ARTIFACT_SCOPE }}-test-timings\n"
            "          path: ${{ env.SDK_TEST_TIMING_DIR }}/\n",
            job,
        )
        self.assertRegex(
            job, r"(?s)- name: Preserve simulation coverage and diagnostics\n"
                 r"        if: always\(\) && inputs\.product == 'sdk' && inputs\.group != 'integration'\n.*?"
                 r"          name: simulation-\$\{\{ env\.CI_TEST_ARTIFACT_SCOPE \}\}-ubuntu-26\.04\n"
                 r"          path: \.artifacts/simulation/gates/",
        )

    def test_required_checks_fail_closed_on_each_dependency(self):
        jobs = self.workflow_jobs()
        required = {
            "checks": {
                "SOURCE_RESULT": "source",
                "SDK_RESULT": "sdk-normal",
                "REPLAY_RESULT": "replay-normal",
                "PRESSURE_RESULT": "pressure",
                "FORMAL_RESULT": "formal",
            },
            "race": {"SDK_RESULT": "sdk-race", "REPLAY_RESULT": "replay-race"},
        }
        statuses = ("success", "failure", "cancelled", "skipped", "")
        for name, dependencies in required.items():
            job = jobs[name]
            needs = ", ".join(dependencies.values())
            self.assertIn(f"    name: ubuntu-24.04 / {name}\n    if: always()\n    needs: [{needs}]\n",
                          job)
            self.assertNotIn("continue-on-error:", job)
            self.assertEqual(len(re.findall(r"^      - name:", job, re.MULTILINE)), 1)
            for variable, dependency in dependencies.items():
                self.assertIn(f"          {variable}: ${{{{ needs.{dependency}.result }}}}\n", job)
            (script,) = re.findall(r"(?m)^        run: \|\n((?:          [^\n]*\n)+)", job)
            missing = [tuple(None if variable == absent else "success" for variable in dependencies)
                       for absent in dependencies]
            for results in [*product(statuses, repeat=len(dependencies)), *missing]:
                with self.subTest(job=name, results=results):
                    environment = dict(os.environ)
                    for variable, status in zip(dependencies, results):
                        if status is None:
                            environment.pop(variable, None)
                        else:
                            environment[variable] = status
                    result = subprocess.run(["bash", "-e", "-o", "pipefail", "-c", dedent(script)],
                                            env=environment, capture_output=True, text=True)
                    self.assertEqual(result.returncode == 0, all(status == "success" for status in results),
                                     result.stdout + result.stderr)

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
        timed = [self.workflow_jobs("offline-product-tests")["test"], sdk["consumer"],
                 self.workflow_jobs("replay-package")["package"], self.workflow_jobs("release")["consumer"]]
        for job in timed:
            with self.subTest(job=job.splitlines()[0]):
                self.assertIn(
                    "Summarize test layer timings\n"
                    "        if: always()\n"
                    '        run: mise run --skip-tools test:timing:summary >> "$GITHUB_STEP_SUMMARY"',
                    job,
                )
                self.assertRegex(job, r"Preserve test layer timings\n        if: always\(\)")
                self.assertIn("include-hidden-files: true", job)
        for name in ("ci", "offline-product-tests", "release", "replay-package"):
            workflow = self.workflow(name)
            self.assertNotIn("official-record", workflow)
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
        for rel in ("scripts/offline-test.sh", "scripts/test-sdk.sh", "scripts/test-replay.sh",
                    "scripts/test_timing.py", "scripts/test-timing.sh", "scripts/check-test-selection.go",
                    "scripts/replay/with-agent-replay.sh", "scripts/replay/with-build-checkout.sh"):
            target = self.repo / rel
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(REPO / rel, target)
        self.offline_examples = sorted(
            path.parent.relative_to(REPO) for owner in ("agent", "client/claude", "client/codex")
            for path in (REPO / owner).glob("examples/*-offline/main.go")
        )
        for example in self.offline_examples:
            (self.repo / example).mkdir(parents=True)
        commands = self.repo / ".artifacts/bin"
        commands.mkdir()
        self.go = commands / "go"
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
            record = {"args": args, "env": {key: os.environ.get(key) for key in keys}}
            if operation == "test":
                record["replay_binaries"] = {
                    key: os.environ.get(key)
                    for key in ("AGENT_REPLAY_BIN", "AGENT_REPLAY_NORMAL_BIN", "AGENT_REPLAY_RACE_BIN")
                }
            with open(os.environ["SDK_CI_TEST_JOURNAL"], "a") as journal:
                journal.write(json.dumps(record) + "\n")
            if args == ["env", "GOVERSION"]:
                print("go1.26.10")
            elif operation == "list" and args[-1] == "./tests/replay/e2e/...":
                for suffix in ("", "/official", "/official/subpackage", "/newcomponent"):
                    print("github.com/zoumo/agent-sdk-go/tests/replay/e2e" + suffix)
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
            elif operation == "run" and "./scripts/check-test-selection.go" in args:
                if os.environ.get("SDK_CI_TEST_FAILURE") == "selection":
                    print("injected stale test selection", file=sys.stderr)
                    sys.exit(1)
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
        self.go.chmod(0o755)
        environment = fixture_environment()
        subprocess.run(["git", "init", "-q"], cwd=self.repo, env=environment, check=True)
        subprocess.run(["git", "add", "."], cwd=self.repo, env=environment, check=True)
        subprocess.run(["git", "-c", "user.email=test@example.invalid", "-c", "user.name=CI",
                        "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
                        "commit", "-qm", "test fixture"], cwd=self.repo, env=environment, check=True)

    def environment(self, mode, failure):
        environment = fixture_environment(
            GO=str(self.go), PYTHON=sys.executable,
            AGENT_SDK_TEST_MODE=mode, SDK_TEST_TIMING_DIR=str(self.timings),
            SDK_CI_TEST_JOURNAL=str(self.journal), SDK_CI_TEST_FAILURE=failure,
            GOPROXY="https://example.invalid", GOSUMDB="sum.golang.org",
            CODEX_E2E_STDIO="1", CLAUDE_E2E="1", SDK_REAL_AGENT_E2E="1",
            PI_E2E_CLI="/unused/pi", AGENT_SDK_TEST_PI_CLI="/unused/pi")
        for name in ("AGENT_REPLAY_BIN", "AGENT_REPLAY_NORMAL_BIN", "AGENT_REPLAY_RACE_BIN",
                     "SDK_TEST_TIMING_PARENT", "SDK_TEST_TIMING_TARGET_REVISION"):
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

    def run_summary(self):
        result = subprocess.run([sys.executable, "scripts/test_timing.py", "summary"],
                                cwd=self.repo, env=self.environment("normal", ""),
                                text=True, capture_output=True, check=True, timeout=10)
        return result.stdout, json.loads((self.timings / "summary.json").read_text())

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
                for package in ("./agent", "./agent/examples/..."):
                    command, = [args for args in tests if package in args]
                    self.assertNotIn("-run", command)
                    self.assertNotIn("-skip", command)
                example_run, = [args for args in tests if "./client/codex/examples/..." in args]
                self.assertIn("./agent/examples/...", example_run)
                self.assertTrue(all("^Example" not in args and "^Test" not in args for args in tests))
                runs = [row["args"] for row in commands if row["args"][0] == "run"]
                checks = [args for args in runs if "./scripts/check-test-selection.go" in args]
                self.assertEqual(len(checks), 3)
                self.assertTrue(all(args[args.index("./scripts/check-test-selection.go") + 1] == mode
                                    for args in checks))
                self.assertCountEqual([args[-1] for args in runs if args not in checks],
                                      [f"./{example}" for example in self.offline_examples])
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

    def test_sdk_provider_packages_select_their_registered_layers(self):
        result, commands, _ = self.run_entry("test-sdk", "all")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        tests = self.go_tests(commands)

        for path, *identities in (
            ("./agent/claude", "TestChildFramesDoNotSettleMainUsage"),
            ("./agent/codex", "TestInteractionSettlementWaitsForAdmittedAnswer"),
            ("./client/claude", "TestTraceContextValidate", "TestResumeStagingRejectsExcessEventsAndBytes"),
            ("./client/codex", "TestLineFrameReadContract"),
        ):
            with self.subTest(package=path):
                component, integration = [args for args in tests if args[-1] == path]
                selection = component[component.index("-run") + 1]
                self.assertLessEqual(set(identities), set(selection[2:-2].split("|")))
                self.assertEqual(integration[integration.index("-skip") + 1], selection)
                self.assertNotIn("-run", integration)

        for package in (
            "./mcp", "./agent/pi", "./agent/pi/tests/component/...", "./client/codex/tests/component/...",
            "./agent/pi/tests/system/...",
            "./agent/opencode", "./client/opencode", "./agent/opencode/tests/e2e", "./client/opencode/tests/e2e",
            "./agent/claude/tests/componentintegration/...", "./agent/codex/tests/componentintegration/...",
            "./client/claude/tests/componentintegration/...", "./client/codex/tests/componentintegration/...",
            "./agent/claude/tests/e2e", "./agent/pi/tests/e2e", "./client/claude/tests/e2e",
            "./client/codex/tests/e2e", "./client/pi/tests/e2e",
        ):
            with self.subTest(package=package):
                call, = [args for args in tests if package in args]
                self.assertNotIn("-run", call)
                self.assertNotIn("-skip", call)

    def test_stale_selection_fails_before_running_the_layer(self):
        for script in ("test-sdk", "test-replay"):
            with self.subTest(script=script):
                result, commands, records = self.run_entry(script, "component", failure="selection")
                self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
                self.assertIn("injected stale test selection", result.stderr)
                self.assertEqual(self.go_tests(commands), [])
                record, = records
                self.assertEqual((record["layer"], record["result"], record["exit_code"]),
                                 ("component", "failed", 1))

    def test_replay_implementation_packages_default_to_components(self):
        result, commands, _ = self.run_entry("test-replay", "all")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        tests = self.go_tests(commands)
        for package, identity in (
            ("application", "TestApplicationRecordPreflightOwnsTargetAndFixtureInputs"),
            ("lifecycle", "TestRecordTransactionCommitsFinalCapture"),
            ("mock", "TestReplayOutcomeReceiptWriteFailurePreservesCause"),
            ("official", "TestReadPeerReferenceAcceptsCompleteEvidence"),
        ):
            with self.subTest(package=package):
                component, integration = [
                    args for args in tests if args[-1] == f"./replay/internal/{package}"
                ]
                selection = integration[integration.index("-run") + 1]
                self.assertIn(identity, selection[2:-2].split("|"))
                self.assertEqual(component[component.index("-skip") + 1], selection)
                self.assertNotIn("-run", component)
        example, = [args for args in tests if args[-1] == "./replay/examples/..."]
        self.assertNotIn("-run", example)
        fuzz_seeds, = [args for args in tests if "./replay/internal/protocol/rawjson" in args]
        self.assertNotIn("-run", fuzz_seeds)
        self.assertNotIn("-skip", fuzz_seeds)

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
                normal_binary = builds[0][builds[0].index("-o") + 1]
                race_binary = builds[1][builds[1].index("-o") + 1] if mode == "race" else ""
                smoke, = [row for row in commands if row["args"][0] == "test" and
                          row["args"][-1] == "./tests/replay/system/..."]
                self.assertNotIn("-run", smoke["args"])
                parity, = [row for row in commands if row["args"][0] == "test" and
                           row["args"][-1] == "./tests/replay/build"]
                self.assertNotIn("-skip", parity["args"])
                self.assertNotIn("./tests/replay/build", smoke["args"])
                self.assertNotIn(smoke["args"][-1], parity["args"])
                binaries = smoke["replay_binaries"]
                self.assertEqual(binaries["AGENT_REPLAY_NORMAL_BIN"], normal_binary)
                self.assertEqual(binaries["AGENT_REPLAY_RACE_BIN"] or "", race_binary)
                self.assertEqual(binaries["AGENT_REPLAY_BIN"], race_binary or normal_binary)
                cli, = [args for args in self.go_tests(commands) if "./replay/internal/corpus/conformance" in args]
                self.assertEqual("-race" in cli, mode == "race")
                listing, = [row["args"] for row in commands if row["args"][0] == "list"]
                self.assertEqual(listing[-1], "./tests/replay/e2e/...")
                self.assertEqual("-race" in listing, mode == "race")
                self.assertIn("./tests/replay/e2e/official/...", cli)
                root_package = "github.com/zoumo/agent-sdk-go/tests/replay/e2e"
                packages = [arg for args in self.go_tests(commands) for arg in args if arg.startswith(root_package)]
                self.assertCountEqual(packages, [root_package, root_package + "/newcomponent"])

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

    def test_sdk_simulation_and_eof_select_exact_identities(self):
        component_names = {
            "TestAdmissionMatrixMatchesSharedPolicy", "TestNativeLifecycle", "TestNativeResumeEffort",
            "TestRegressionEvidence", "TestCommittedBehaviorSurvivesAdmissionChanges",
            "TestReplayRegressionRequiresCurrentSDKExecution", "TestCoverageSeparatesAdmissionAndCapabilityResults",
            "TestCoverageRequiresExactBuiltinMaterialIdentity",
            "TestReadHistoricalCoveragePreservesResultsWithoutQualifyingRelease",
            "TestProviderAssertionSidecarSelectsExactBehavior",
            "TestAdmissionSlotsCarryExactCurrentWaiverPolicy",
            "TestAdmissionWaiverPreservesExecutionFactsAndCounts",
            "TestAdmissionWaiverKeepsBaselineRealGapBlocked",
            "TestWaivedOnlyAdmissionCanPassPolicyGate",
            "TestPlannedWaiverStopsOnEvidenceIndexError",
            "TestWaiverDoesNotOverrideCandidateMaterialEvidence",
            "TestOrdinaryAdmissionRowWithErrorCannotPassGate",
            "TestCoverageReadbackRecomputesAndRejectsUnsupportedWaivers",
        }
        system_names = {
            "TestSimulationCase", "TestAdoptedMaterialsRunCurrentSDKAndRetainFailures",
            "TestPiAdmissionReplaysControlledConnections",
            "TestCodexRemoteCaseRunsDeclaredMainAndProbe", "TestSDKRequestUsesLibraryOwnedStdio",
            "TestSourceSuppressPolicyStillRunsAndComparesBothPolicies",
            "TestSelectedRunsRetainProcessAndFinishFailures",
        }
        selections = {}
        for mode in ("normal", "race"):
            with self.subTest(mode=mode):
                result, commands, _ = self.run_entry("test-sdk", "all", mode=mode)
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                tests = self.go_tests(commands)
                eof, = [args for args in tests
                        if args[-1] == "./client/tests/componentintegration/..."]
                self.assertNotIn("-run", eof)
                roots, = [args for args in tests if args[-2:] == ["./agent/tests", "./client/tests"]]
                self.assertLess(tests.index(eof), tests.index(roots))
                self.assertFalse(any(arg.startswith("./tests/replay") for args in tests for arg in args))

                simulation = [args for args in tests if args[-1] == "./tests/simulation"]
                self.assertEqual(len(simulation), 4)
                run = lambda args: args[args.index("-run") + 1] if "-run" in args else ""
                gate, = [args for args in simulation if run(args) == "^TestSimulationGate$"]
                system, = [args for args in simulation if "TestSimulationCase" in run(args)]
                component, = [args for args in simulation if "TestAdmissionMatrixMatchesSharedPolicy" in run(args)]
                integration, = [args for args in simulation if not run(args)]
                self.assertEqual(set(run(system)[2:-2].split("|")), system_names)
                self.assertEqual(set(run(component)[2:-2].split("|")), component_names)
                skipped = set(integration[integration.index("-skip") + 1][2:-2].split("|"))
                self.assertEqual(skipped, system_names | component_names | {"TestSimulationGate"})
                self.assertIn("-timeout=600s", gate)
                selections[mode] = [
                    [arg for arg in args if not arg.startswith("-timeout=") and arg != "-race"]
                    for args in tests
                ]
        self.assertEqual(selections["normal"], selections["race"])

    def test_summary_uses_full_layer_runs_and_recorded_revisions(self):
        self.timings.mkdir()
        first, second = "a" * 40, "b" * 40
        runs = (
            ("sdk", "system", "scenario", "sdk:test:system:simulation", "normal", "passed", first),
            ("sdk", "system-integration", "scenario", "sdk:test:system-integration", "real-agent", "untriggered",
             second),
            ("replay", "acceptance", "scenario", "replay:test:acceptance:package", "installed-package", "passed",
             first),
            ("sdk", "component", "layer", "sdk:test:component", "normal", "passed", first),
            ("sdk", "component", "layer", "sdk:test:component", "race", "failed", second),
            ("sdk", "component-integration", None, "legacy-task", "normal", "passed", None),
        )
        records = []
        for index, (product_name, layer, scope, task, mode, outcome, revision) in enumerate(runs):
            identifier = f"{index:032x}"
            record = dict(id=identifier, product=product_name, layer=layer, task=task, mode=mode,
                          result=outcome, elapsed_ns=1_000_000_000)
            if scope is not None:
                record.update(scope=scope, revision=revision)
            (self.timings / f"{identifier}.json").write_text(json.dumps(record))
            records.append(record)

        output, summary = self.run_summary()
        layers = {(row["product"], row["layer"]): row for row in summary["layers"]}
        for product_name, layer in (("sdk", "system"), ("sdk", "system-integration"),
                                    ("replay", "acceptance"), ("sdk", "component-integration")):
            self.assertEqual(layers[product_name, layer]["result"], "not-executed")
            self.assertEqual(layers[product_name, layer]["record_ids"], [])
            self.assertIn(f"| {product_name} | {layer} | layer |  |  | not executed |", output)
        component = layers["sdk", "component"]
        self.assertEqual((component["scope"], component["result"]), ("layer", "recorded"))
        self.assertEqual(component["record_ids"], [row["id"] for row in records[3:5]])
        self.assertNotIn("revision", summary)
        self.assertEqual(summary["records"], records)
        for record in records:
            with self.subTest(task=record["task"], mode=record["mode"]):
                self.assertIn(
                    f'| {record["product"]} | {record["layer"]} | {record.get("scope", "unknown")} | '
                    f'`{record["task"]}` | {record["mode"]} | {record["result"]} | 1.000s | '
                    f'{record.get("revision", "unknown")} |', output)

    def test_sdk_consumer_timing_distinguishes_checkout_and_target_revisions(self):
        task = "mise-tasks/sdk/test/acceptance/consumer"
        (self.repo / task).parent.mkdir(parents=True)
        shutil.copyfile(REPO / task, self.repo / task)
        (self.repo / task).chmod(0o755)
        claude = self.repo / "client/claude/scripts/check-managed-consumer.sh"
        claude.parent.mkdir(parents=True)
        claude.write_text('printf "Claude checked %s\\n" "$1"\n')
        (self.repo / "scripts/check-consumers.sh").write_text(
            'printf "SDK checked %s\\n" "$1"\nexit "${SDK_CI_TEST_FAILURE:-0}"\n')
        environment = fixture_environment()
        candidate = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=self.repo,
                                            env=environment, text=True).strip()
        subprocess.run(["git", "-c", "user.email=test@example.invalid", "-c", "user.name=CI",
                        "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null",
                        "commit", "--allow-empty", "-qm", "different local checkout"],
                       cwd=self.repo, env=environment, check=True)
        checkout = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=self.repo,
                                           env=environment, text=True).strip()
        for args, failure, code, target in (
            ([candidate], "", 0, candidate),
            ([candidate], "23", 23, candidate),
            ([], "", 2, None),
            (["invalid"], "", 2, None),
            ([candidate, "extra"], "", 2, None),
        ):
            with self.subTest(args=args, exit_code=code):
                shutil.rmtree(self.timings, ignore_errors=True)
                result = subprocess.run([task, *args], cwd=self.repo, env=self.environment("normal", failure),
                                        text=True, capture_output=True, timeout=10)
                self.assertEqual(result.returncode, code, result.stdout + result.stderr)
                record, = (json.loads(path.read_text()) for path in self.timings.glob("*.json"))
                self.assertEqual((record["revision"], record["target_revision"], record["exit_code"]),
                                 (checkout, target, code))
                self.assertEqual((record["scope"], record["layer"]), ("scenario", "acceptance"))
                if code == 0:
                    self.assertIn(f"SDK checked {candidate}", result.stdout)
                    self.assertIn(f"Claude checked {candidate}", result.stdout)
                    output, summary = self.run_summary()
                    self.assertIn(f"| {checkout} | {candidate} |", output)
                    self.assertEqual(summary["records"], [record])

    def test_timing_write_failure_preserves_command_exit_status(self):
        self.timings.write_text("A file cannot be a timing directory.\n")
        for code in (0, 23):
            with self.subTest(exit_code=code):
                result = subprocess.run(
                    [sys.executable, "scripts/test_timing.py", "run", "sdk", "component", "layer",
                     "sdk:test:component", "normal", "go1.26.10", "--",
                     sys.executable, "-c", f"raise SystemExit({code})"],
                    cwd=self.repo, env=self.environment("normal", ""), capture_output=True, text=True,
                    timeout=10,
                )
                self.assertEqual(result.returncode, code, result.stdout + result.stderr)
                self.assertIn("Could not save test timing", result.stderr)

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
                    output, report = self.run_summary()
                    self.assertIn("| sdk | system | layer |  |  | not executed |", output)
                    self.assertEqual(sum(row["result"] == "not-executed" for row in report["layers"]), 9)

    def test_replay_invalid_mode_is_timed_as_failure(self):
        result, commands, records = self.run_entry("test-replay", "component", mode="invalid")
        self.assertEqual(result.returncode, 2, result.stdout + result.stderr)
        self.assertIn("AGENT_SDK_TEST_MODE must be normal or race", result.stderr)
        self.assertEqual(self.go_tests(commands), [])
        record, = records
        self.assertEqual((record["task"], record["result"], record["exit_code"]),
                         ("replay:test:component", "failed", 2))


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

    def run_cmd(self, *args, env=None, **kwargs):
        return subprocess.run(args, cwd=self.repo, env=fixture_environment(**(env or {})), text=True, input="",
                              capture_output=True, **kwargs)

    def commit(self):
        self.run_cmd("git", "add", ".", check=True)
        self.run_cmd("git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture", check=True)
        return self.run_cmd("git", "rev-parse", "HEAD", check=True).stdout.strip()

    def whitespace(self, name, event):
        path = self.repo / ".git/event.json"
        path.write_text(json.dumps(event))
        return self.run_cmd(sys.executable, str(ROOT / "scripts/check_whitespace.py"),
                            env={"GITHUB_EVENT_NAME": name, "GITHUB_EVENT_PATH": str(path)})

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
