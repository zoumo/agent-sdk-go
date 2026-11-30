---
type: Guide
title: Test execution guide
description: "Explains how to run SDK and Replay test layers, validate release candidates, and read evidence and timings."
tags: [testing, offline, simulation, release]
sources:
  - id: test-standards
    resource: "testing-standards.md"
    title: "SDK testing standards"
  - id: replay-development
    resource: "../replay/docs/development.md"
    title: "Replay development standards"
---

# Test execution guide

Run the commands from the repository root. Use mise 2026.5.3 or later and
Python 3.11 or later. Prepare the pinned Go toolchain, linter, and module cache
while you have network access. [Tool versions](../mise.toml)

```sh
mise install
mise exec -- go mod download
```

The [test layer design](../harness/principles/testing.md) defines each level and its pass criteria for both SDK and Replay.

## Run the offline checks

| To check | Run |
|---|---|
| SDK and Replay component tests | `mise run test:component` |
| SDK and Replay component integration tests | `mise run test:component-integration` |
| SDK and Replay system tests | `mise run test:system` |
| The first three levels for one product | `mise run sdk:test` or `mise run replay:test` |
| The first three levels for both products | `mise run test` |
| The same offline selection with the race detector | `mise run test:race` |
| Local reference boundaries in Git-tracked and non-ignored untracked harness Markdown files | `mise run validate-harness` |
| Source checks, normal tests, and builds | `mise run check` |
| Replay source contracts and documentation links | `mise run replay:check:source` |

Prefix a level task with `sdk:` or `replay:` to select one product. For
example, run `mise run sdk:test:component-integration` for SDK transport,
adapter, and resource handoffs. Run `mise run replay:test:system` for complete
Replay library and CLI flows. Set `AGENT_SDK_TEST_MODE=race` to run a single
offline task in race mode.

```sh
AGENT_SDK_TEST_MODE=race mise run replay:test:system
```

The offline tasks disable Go dependency downloads and the installed Agent
checks. They use local test data, controlled peers, and existing recordings.
You can run them without model credentials or official SDK installations.
The race run needs the host C toolchain. In race mode, the Replay system
suite uses a race-built CLI, and the library-to-CLI compatibility
comparisons use a normal CLI. [Offline profile](../scripts/offline-test.sh) ·
[SDK test selection](../scripts/test-sdk.sh) · [Replay test selection](../scripts/test-replay.sh)

Use `mise run fmt:check`, `mise run lint`, `mise run quality`, or
`mise run build` to isolate an engineering check. The quality task checks
dependency boundaries, Codex generation and protocol inventory, builtin
material consistency, and vet.

### Place a new offline Go test

Use the test's main assertion to choose a package already covered by the layer.
For an SDK handoff, use the provider's `tests/componentintegration/` tree or
`client/tests/componentintegration/` for a cross-provider check. For a Replay
library handoff, use `tests/replay/componentintegration/`. Put complete Replay
library flows under `tests/replay/system/library/`. The runners include new Go
packages under these trees automatically.

Some packages serve two layers. The Claude and Codex adapter and native roots
default to component integration. The Replay `application`, `lifecycle`,
`mock`, and `official` packages default to components. Use the exact lists in
the runners for tests that need private state. Remove an entry when the test moves
to its layer's directory. The runner rejects duplicate registrations, empty
selections, and names missing from the active Go test files. The Replay system task checks the commands in `replay/examples`.

### Find SDK assertions

The component integration task runs the adapter MCP mappings and the
SDK-to-Replay EOF handoff. Look for the native test name and its package in
the task log. The SDK system task runs the public native and unified
matrices and the offline Go examples in `agent/examples`. The MCP example
validates the declared server options. Real server connectivity needs its own
system integration evidence.
[Codex adapter](../agent/codex) · [Claude adapter](../agent/claude) ·
[EOF handoff tests](../client/tests/componentintegration/replay) · [Public examples](../agent/examples)

### Build identity

Commit the source you want to check before running tasks that require VCS
identity. These include SDK simulation, Replay library and CLI tests that
prepare builtin material, and the Replay CLI build. A standard checkout
supplies the build identity directly. Where Go omits VCS metadata in a linked
worktree, the task builds from a temporary independent checkout and verifies
its HEAD and tree against the caller's clean commit. The build uses local Git
objects and the prepared module cache. On success the checkout is removed.
On failure read the reported location for the retained checkout and command
log. Timing records and simulation archives remain in the calling worktree
or the configured directory. [Build checkout](../scripts/replay/with-build-checkout.sh)

## Check the TypeSpec contract and examples

From the repository root, run the same compiler and example check as CI.
It compiles the [SDK contract](../harness/typespec/main.tsp) with warnings treated as errors and checks the examples for each event and content block branch.

```sh
npm exec --yes --package=@typespec/compiler@1.17.0 -- sh -c 'node scripts/check-event-examples.mjs "$(command -v tsp)"'
```

## Run the fixed recording gate

```sh
mise run sdk:test:system:simulation
```

The SDK system task already runs this gate once per mode. Run the standalone
task to inspect the gate alone. To select one case or an external capture,
use [the simulation guide](../tests/simulation/README.md).

Read `coverage.json` for each provider and case's requirement, material
qualification, source verification, and SDK result. Read a run's
`summary.json` for business, protocol, evidence, and cleanup results. The Go
test builds a separate SDK driver, checks public SDK behavior and strict
full consumption, and reads the typed Replay report before removing its
fixture. Missing required material fails the gate. Report optional cases
with missing evidence as unverified. [Acceptance matrix](../tests/simulation/coverage.go) ·
[Replay integration contract](../tests/simulation/docs/design.md#connection-ownership-and-order)

The test uses a short physical directory under `/tmp` to keep Claude's
project key within its limit. By default it archives output under
`.artifacts/simulation/gates/gate.*`. Set `SDK_SIMULATION_ARCHIVE_ROOT` to
change the archive root. Relative values resolve from the calling worktree.
For an explicit output directory, pass `-simulation.output` with a new
absolute path whose parent exists.

The test archives the output after success, failure, or handled INT or TERM.
It logs the archive location before removing the temporary run. The archive
keeps the original execution paths. If archiving fails, the test fails and
reports the retained temporary path.

## Opt-in real CLI checks

With explicit authorization for the selected scenario, run one installed
Agent check. A nonempty `CI` prevents the task from running it. Set executable
variables to absolute paths.

```sh
CODEX_E2E_WEBSOCKET=1 CODEX_E2E_CLI=/absolute/path/to/codex \
  mise run sdk:test:system-integration -- codex websocket
```

| Provider and scenario | Opt-in and required configuration | Scope |
|---|---|---|
| `codex stdio` | `CODEX_E2E_STDIO=1`, `CODEX_E2E_CLI` | Installed Codex stdio lifecycle, history, and model turns. |
| `codex interactions` | `CODEX_E2E_INTERACTIONS=1`, `CODEX_E2E_CLI` | User interactions and interrupt during model work. |
| `codex websocket` | `CODEX_E2E_WEBSOCKET=1`, `CODEX_E2E_CLI`, Unix process groups | Authentication, reconnect, lifecycle, and model turns. Process cleanup uses the handle and network checks. |
| `claude initialization` | `CLAUDE_E2E=1`, `CLAUDE_E2E_CLI` | Startup and shutdown without a model turn. |
| `claude assigned-session`, `claude unified-open`, `claude subagent-relationship` | `CLAUDE_E2E=1`, `SDK_REAL_AGENT_E2E=1`, `CLAUDE_E2E_CLI`, `CLAUDE_E2E_MODEL` | Assigned native session identity, unified Open before input, or child identity and membership on Claude 2.1.293. Each selected scenario sends model input. |
| `claude resume` | `CLAUDE_E2E=1`, `SDK_REAL_AGENT_E2E=1`, `CLAUDE_RESUME_E2E_CLI`, `CLAUDE_RESUME_E2E_CONFIG_DIR`, `CLAUDE_RESUME_E2E_CWD`, `CLAUDE_RESUME_E2E_SESSION_ID` | Promptless resume of a caller-owned saved session. The check verifies native session and transcript identity. |
| `pi queue-modes`, `pi silent-inject` | `PI_E2E_CLI` | Installed Pi 1.6.0 and a controlled loopback model. |
| `pi interactions`, `pi mcp`, `pi environment` | `AGENT_SDK_TEST_PI_CLI` | Installed Pi 1.6.0 and controlled local endpoints. |

Provide the required authentication and environment for Codex and Claude model
scenarios. Claude model probes use temporary HOME and config directories.
They copy Anthropic endpoint and authentication settings from the environment
or `~/.claude/settings.json` without logging credential values. For Claude
resume, use an isolated CLI entrypoint with hooks and tools disabled and
supply the owned workspace and saved native config. The resume probe reads no
credential files and sends no model input.

Record the selected scenario, CLI version, model endpoint type, assertions,
and cleanup result. An exit status of 3 means `untriggered`. For example, the
task reports it when an opt-in is missing, CI is active, or Go skips the
selected test. Missing required configuration exits with status 2.
[Scenario definitions and result handling](../scripts/test-sdk-system-integration.py)

## Check Replay's official driver

Install the matching official driver and SDK. Put the driver on `PATH` and
prepare a private fixture with the recording you want to verify.
[Driver installation](../replay/drivers/README.md#官方-sdk-环境) ·
[Prepare or import the fixture](../replay/docs/using-mock.md#准备材料与-fixture)

```sh
mise run replay:test:system-integration:official-verify -- \
  --fixture-dir /absolute/prepared-fixture
```

`official-verify` uses the installed driver against Replay mock and produces
an offline verification receipt. Read `verification.json` and its linked
execution and business results. Check the actual driver and SDK versions,
material and execution identities, strict protocol result, and cleanup.
The Replay offline system suite runs conformance with synthetic official
drivers. The SDK fixed gate separately runs the current Go client against
the qualifying recording. [Official verification contract](../harness/modules/replay/verification.md#official-verify)

For an authorized capture, prepare the selected case and supply its actual
Agent CLI. Provide the provider's required flags and credentials for that case.

```sh
mise run replay:test:system-integration:official-record -- \
  --fixture-dir /absolute/prepared-fixture --cmd /absolute/path/to/agent
```

Put any required Agent arguments after the inner `--` separator. Check the
business report, capture completeness, and cleanup. Record which Agent and
model the capture used. Preserve the original material and provenance
before qualification and adoption. [Provider recording instructions](../replay/drivers/README.md#按-case-录制)

## External consumers

For an already-pushed SDK candidate, pass its full 40-character commit SHA.
You can run the SDK consumer task from a different checkout revision.
For a published Replay version, check out a clean tree at the exact candidate
tag and pass that tag.

```sh
mise run sdk:test:acceptance:consumer -- "$SDK_SHA"
mise run replay:test:acceptance:consumer -- "$SDK_TAG"
```

Both tasks download the specified version into independent temporary Go modules.
They require network access for module retrieval. The SDK task checks the
downloaded VCS origin and exercises native and unified imports, public examples,
documentation snippets, and offline configuration. It includes a separate
Claude consumer. The Replay task checks the public library and installs
`agent-replay` with `go install`. Read the resolved commit and the consumer
results in the log. [SDK consumer task](../mise-tasks/sdk/test/acceptance/consumer) ·
[Replay consumer task](../mise-tasks/replay/test/acceptance/consumer)

## Read test timings

Look for `Test timing |` in the terminal or job log. Each record includes
product, layer or scope, task, mode, outcome, exit code, and wall time.
The default directory is `.artifacts/test-timing`. Set `SDK_TEST_TIMING_DIR`
to use a fresh directory for each run. Set it to the same directory when
you generate the summary.

```sh
export SDK_TEST_TIMING_DIR="$PWD/.artifacts/test-timing/local-normal"
mise run test
mise run test:timing:summary
```

Run the summary even if the test command fails. It prints a Markdown table
and writes `summary.json` with `schema_version: 2`. The `layers` list reports
full layers by product. Each layer's `record_ids` references its `scope=layer`
timing records. A layer with no such records shows `not executed`. The table
and the JSON `records` list include every run, including individual scenarios.
A failed task keeps its exit code and elapsed time. If a timing file cannot be
written, the task reports the write error and keeps the command's exit code.
A skipped SDK Agent scenario has a distinct `untriggered` result.

Each record stores the checkout SHA in `revision`. For SDK consumer
acceptance, `target_revision` holds the valid 40-character SHA requested for
verification. The summary reads version information from each record and
shows missing checkout revisions and scopes as `unknown` in the table.
Individual JSON records also include `elapsed_ns`, Go version, OS,
architecture, and available GitHub run fields.

Compare normal and race records with the same product, layer, scope, revision,
and runner conditions. Each timer includes the task's setup, execution, and
cleanup. Tool installation and module downloads before the task have separate
steps. Use `scope=layer` to compare standalone runs with other standalone
runs, or layers within one aggregate configuration.

A standalone Replay layer includes its own CLI preparation when applicable.
In a Replay aggregate, shared CLI preparation and layer records use
`parent_id` to point to the aggregate record. Use the aggregate for total
wall time. SDK system-layer time already includes fixed-recording simulation.
Standalone simulation and single-case runs have `scope=scenario` and measure
a narrower scope. On-demand modes are `real-agent`, `official-driver`,
`external-consumer`, and `installed-package`. The installed package's
official driver record is a child of its package acceptance record.
[Timing record format](../scripts/test_timing.py)

## Hosted gates

The SDK checks workflow runs on main pushes, pull requests, and manual runs.
Its jobs use Ubuntu 24.04. SDK and Replay report results independently in
each test mode, even if the other product fails.

| Job | Coverage and trigger | Timing artifact |
|---|---|---|
| Source quality and build | Checks ancestry, module files, and committed whitespace. Runs `fmt:check`, `lint`, `validate-harness`, `quality`, and `build`. Compiles the SDK TypeSpec contract and checks that every event and content block branch has an example. | |
| SDK normal | Runs `sdk:test` in normal mode, including the fixed-recording gate. | `sdk-checks-test-timings` |
| Replay normal | Runs `replay:test` in normal mode. | `replay-checks-test-timings` |
| SDK race | Runs `sdk:test` in race mode, including the fixed-recording gate. | `sdk-race-test-timings` |
| Replay race | Runs `replay:test` in race mode. | `replay-race-test-timings` |
| SDK external consumer | Validates the pushed head SHA for same-repository PRs and the current SHA for pushes and manual runs. Fork PRs skip this job. | `sdk-consumer-test-timings` |
| Replay package | Validates source and the installed candidate on main pushes, PRs targeting main, and manual runs. Tag releases reuse it for each of four native targets. | `replay-<target>-test-timings` |
| Replay release consumer | Verifies the tagged module and CLI install on a version tag push. | `replay-consumer-test-timings` |

The required `ubuntu-24.04 / checks` check passes only when the source job
and both normal test jobs succeed. The required `ubuntu-24.04 / race` check
passes only when both race jobs succeed. Fork PRs run all five validation
jobs and both required checks.

Read timing summaries on each run's GitHub Actions summary page. Download the
job's timing artifact for the individual JSON records and `summary.json`.
The jobs keep each timing directory under `.artifacts/test-timing/` and
attempt the summary and upload after failures. The SDK normal and race jobs
also attempt to upload `.artifacts/simulation/gates/` after failures. Download
`simulation-checks-ubuntu-24.04` for normal mode and
`simulation-race-ubuntu-24.04` for race mode. The default workflows use
controlled peers and sealed recordings without real Agent sessions or model
calls. The Replay package checks run the installed Codex, Claude, and Pi
drivers against selected sealed recordings.
[SDK workflow](../.github/workflows/ci.yml) ·
[Replay package workflow](../.github/workflows/replay-package.yml) ·
[Release workflow](../.github/workflows/release.yml)

## Release preparation

One SDK tag versions the native clients, unified adapters, Replay library,
and `agent-replay` CLI. Before an authorized release, verify the intended main
SHA and both imported histories. Inspect the required checks, the external
consumer result, and the SDK simulation coverage for both modes. Review
licenses and source attribution. Record the exact SHA, CI run URLs, and
remaining gaps in the release review. Resolve any failed or skipped required
checks before tagging.

Version tag protection requires `Release / verified main SHA`. On a main
push, the check records success on the exact commit when both required checks
and the SDK external consumer succeed. Use the check details to find the
verifying run.

### Build and validate the Replay release

To build the CLI for local use, run `mise run replay:build`. The task writes
`.artifacts/replay/bin/agent-replay` by default. To choose an output path and
optionally set the version, use `mise run replay:build -- OUTPUT_BINARY [SDK_VERSION]`.
To validate the source first, run the Replay source check.

```sh
mise run replay:check:source
mise run replay:build
```

Prepare the official driver dependencies before building a native distribution.
Use a new output directory and test the distribution on its target platform.
For a tag build, use the local tag at clean `HEAD`. For an untagged candidate,
replace `--tag "$SDK_TAG"` with `--allow-untagged`.
[Driver build dependencies](../replay/drivers/README.md#构建与测试)

```sh
dist=/absolute/new-dist
mise run replay:release -- --output "$dist" --tag "$SDK_TAG"
mise run replay:test:acceptance:package -- "$dist"
```

Read the package check output for archive identity, file hashes, installed CLI
lifecycle, and driver verification. A push of a `v*.*.*` tag starts the release
workflow. The release waits for Linux and macOS checks on amd64 and arm64 and
the independent Replay tag consumer. It then collects the four distributions
and verifies `SHA256SUMS` before publication.

Each `agent-replay_<tag>_<os>_<arch>.tar.gz` contains `agent-replay`, the Codex
driver, the builtin material manifest, and the usage and license files. The
Claude and Pi driver tarballs keep their npm names and versions. Use
`manifest.json` to verify the SDK tag and commit, builtin material identity,
and artifact hashes. Check the downloaded files against `SHA256SUMS`.
[Distribution workflow](../.github/workflows/release.yml)
