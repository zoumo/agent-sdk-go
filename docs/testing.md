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

Run commands from the repository root with mise 2026.5.3+. General quality
and test scripts use Python 3.11+. [Formal verification](#run-formal-verification)
runs independently with Go, Java, TLC and Lean.
Prepare the pinned Go toolchain, linter, and module cache while online ([Tool versions](../mise.toml)):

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
| Local reference boundaries in harness Markdown files | `mise run validate-harness` |
| Source checks, normal tests, and builds | `mise run check` |
| Replay source contracts and documentation links | `mise run replay:check:source` |

Prefix a level task with `sdk:` or `replay:` to select one product (for example,
`mise run sdk:test:component-integration` or `mise run replay:test:system`).
Set `AGENT_SDK_TEST_MODE=race` to run a single offline task in race mode:

```sh
AGENT_SDK_TEST_MODE=race mise run replay:test:system
```

Offline tasks disable Go dependency downloads and installed Agent checks, using
local test data, controlled peers, and existing recordings without model
credentials or official SDK installs. Race runs require the host C toolchain
(Replay system tests use a race-built CLI; library-to-CLI compatibility checks
use a normal CLI). [Offline profile](../scripts/offline-test.sh) ·
[SDK test selection](../scripts/test-sdk.sh) · [Replay test selection](../scripts/test-replay.sh)

Use `mise run fmt:check`, `mise run lint`, `mise run quality`, or `mise run build`
to isolate engineering checks (`quality` verifies dependency boundaries, Codex
generation and protocol inventory, builtin material consistency, and `go vet`).
`mise run lint` defaults to `.artifacts/golangci-lint` in the current checkout.
Set `GOLANGCI_LINT_CACHE` to an absolute path to override it.

### Run formal verification

Follow the [tool setup](../verification/README.md#工具准备) to prepare Java 17+,
TLC and Lean once, then run the checks offline.

```sh
mise exec -- go test -count=1 ./verification/...
mise run verify:formal
mise run verify:formal:corelease
mise run verify:formal:mutations
```

The shared task checks bounded models, proof audits, Go replays and reviewed
source snapshots. Use the case task to isolate [CoreLease stop safety](../verification/corelease/README.md).
Mutation comparisons run separately. See the [verification guide](../verification/README.md)
for evidence, failure interpretation and source review.

### Place a new offline Go test

Choose the package matching the test's main assertion: provider `tests/componentintegration/`
or `client/tests/componentintegration/` for SDK handoffs, `tests/replay/componentintegration/`
for Replay library handoffs, and `tests/replay/system/library/` for complete Replay
library flows. New packages under these trees are discovered automatically.

Packages serving two layers (`agent/{claude,codex}` and `client/{claude,codex}`
default to component integration; Replay `application`, `lifecycle`, `mock`, and
`official` default to components) use explicit test lists in the runners when
private state is required—update those lists when moving tests, as runners reject
duplicate, empty, or missing entries. The Replay system task also checks
`replay/examples`.

### Find SDK assertions

Component integration runs adapter MCP mappings and the SDK-to-Replay EOF handoff.
The SDK system task runs the public native/unified matrices and offline examples in
`agent/examples` (the MCP example validates options only; real server connectivity
needs system integration evidence). [Codex adapter](../agent/codex) ·
[Claude adapter](../agent/claude) · [EOF handoff tests](../client/tests/componentintegration/replay) ·
[Public examples](../agent/examples)

### Build identity

Start with a clean commit for `mise run check`, `mise run test`, and
`mise run test:race`. These tasks check for uncommitted changes and untracked
files before running their checks. You can run a test that does not need build
identity with `mise exec -- go test` while editing.

SDK simulation, Replay tests that prepare builtin material, and Replay CLI
builds need Go VCS metadata from a clean commit. When running from a linked
worktree, use the [build checkout script](../scripts/replay/with-build-checkout.sh)
to build from a temporary checkout of that commit using local Git objects and
the module cache. The script removes the checkout on success and prints its path
on failure. Timings and simulation archives from the mise tasks stay in the
calling worktree.

Run the Codex strict EOF handoff test from a clean linked worktree.

```sh
mise exec -- bash scripts/replay/with-build-checkout.sh \
  go test -buildvcs=true -count=1 -v \
  -run '^TestReplayFinalResult$/^codex$/^strict-eof$' \
  ./client/tests/componentintegration/replay
```

Check that the output shows `PASS` for `TestReplayFinalResult/codex/strict-eof`.

## Check the TypeSpec contract and examples

Compile the [SDK contract](../harness/typespec/main.tsp) with warnings as errors
and verify example coverage for every event and content block branch:

```sh
npm exec --yes --package=@typespec/compiler@1.17.0 -- sh -c 'node scripts/check-event-examples.mjs "$(command -v tsp)"'
```

## Run the fixed recording gate

```sh
mise run sdk:test:system:simulation
```

`mise run sdk:test` already runs this gate once per mode; run it standalone to
inspect the gate alone. For single-case or external-capture invocations and
`coverage.json`/`summary.json` interpretation, see the
[simulation runbook](../tests/simulation/README.md),
[simulation design](../tests/simulation/docs/design.md#connection-ownership-and-order),
and [shared validation catalog](../harness/acceptance/validation-cases.md).

The gate executes in a short `/tmp` directory (keeping Claude's project key within
its limit) and archives output to `.artifacts/simulation/gates/gate.*` after
success, failure, or handled INT/TERM. Override the archive root with
`SDK_SIMULATION_ARCHIVE_ROOT` (relative paths resolve from the calling worktree)
or pass `-simulation.output` with a new absolute path. It logs the archive path
before removing the temporary run, or fails and reports the retained temporary
path if archiving fails.

## Opt-in real CLI checks

With explicit authorization for the selected scenario, run one installed Agent
check (blocked when `CI` is nonempty; executable vars require absolute paths):

```sh
CODEX_E2E_WEBSOCKET=1 CODEX_E2E_CLI=/absolute/path/to/codex \
  mise run sdk:test:system-integration -- codex websocket
```

| Provider and scenario | Opt-in and required configuration | Scope |
|---|---|---|
| `codex stdio` | `CODEX_E2E_STDIO=1`, `CODEX_E2E_CLI` | Installed Codex stdio lifecycle, history, and model turns. |
| `codex interactions` | `CODEX_E2E_INTERACTIONS=1`, `CODEX_E2E_CLI` | User interactions and interrupt during model work. |
| `codex websocket` | `CODEX_E2E_WEBSOCKET=1`, `CODEX_E2E_CLI`, Unix process groups | Authentication, reconnect, lifecycle, and model turns with process/network cleanup checks. |
| `claude initialization` | `CLAUDE_E2E=1`, `CLAUDE_E2E_CLI` | Startup and shutdown without a model turn. |
| `claude assigned-session`, `claude unified-open`, `claude subagent-relationship` | `CLAUDE_E2E=1`, `SDK_REAL_AGENT_E2E=1`, `CLAUDE_E2E_CLI`, `CLAUDE_E2E_MODEL` | Assigned native session identity, unified Open before input, or child identity/membership on Claude 2.1.341 (sends model input). |
| `claude max-turns` | `CLAUDE_E2E=1`, `SDK_REAL_AGENT_E2E=1`, `CLAUDE_E2E_CLI`, `CLAUDE_E2E_MODEL` | One real input reads an isolated file with `--max-turns 1`. Match the root failure and unified error to that submission before idle. |
| `claude resume` | `CLAUDE_E2E=1`, `SDK_REAL_AGENT_E2E=1`, `CLAUDE_RESUME_E2E_CLI`, `CLAUDE_RESUME_E2E_CONFIG_DIR`, `CLAUDE_RESUME_E2E_CWD`, `CLAUDE_RESUME_E2E_SESSION_ID` | Promptless resume of a caller-owned saved session using an isolated CLI (hooks/tools disabled; no credentials or model input). |
| `claude mcp` | `CLAUDE_E2E=1`, `SDK_REAL_AGENT_E2E=1`, `CLAUDE_E2E_CLI`, `CLAUDE_MCP_E2E_VERSION` | Installed Claude Code MCP calls against a controlled loopback model and fixture: external pure-modern and dual-protocol fixtures × stdio/Streamable HTTP × Open/Resume, plus SDK-hosted `initialize`/`tools/list`/`tools/call` over `mcp_message` on Open and Resume; checks the fixture's first method, protocol versions, argv exclusion, and tool result. |
| `antigravity mcp` | `ANTIGRAVITY_E2E=1`, `SDK_REAL_AGENT_E2E=1`, `ANTIGRAVITY_E2E_CLI`, `ANTIGRAVITY_MCP_E2E_VERSION` | Installed Antigravity ACP MCP calls against a controlled loopback Gemini model and fixture: pure-modern and dual-protocol fixtures × stdio/Streamable HTTP × Open/Resume (8 cells); checks the fixture's first method, protocol versions, and tool result. |
| `pi queue-modes`, `pi silent-inject` | `PI_E2E_CLI`, `PI_E2E_VERSION` | Installed Pi and a controlled loopback model. `queue-modes` also checks concurrent `prompt` on 1.8.0, 1.9.0, and 1.10.0. |
| `pi interactions`, `pi mcp`, `pi environment` | `AGENT_SDK_TEST_PI_CLI`, `PI_E2E_VERSION` | Installed Pi and controlled local endpoints. `environment` checks exact Resume and `ResumeWithReplay`. |
| `pi process-exit` | `AGENT_SDK_TEST_PI_CLI`, `PI_E2E_VERSION`, macOS or Linux | Kills one verified test child and checks Session exit and release. A second Pi Session completes a loopback turn, and a new process resumes the original Session ID. |

For each Pi run, set `PI_E2E_VERSION` to the exact expected CLI version. The
default test target is 1.10.0. The extension's runtime minimum is 1.10.0.
To check the extension's version boundary without starting Pi,
run `mise run sdk:test:pi-extension-version` with Node.js 22.15 or newer.

On macOS or Linux, check the live extension minimum and saved Session upgrades
with four installed Pi CLIs and a loopback model:

```sh
AGENT_SDK_TEST_PI_CLI=/absolute/path/to/pi-1.10.0 \
PI_E2E_LEGACY_1_9_CLI=/absolute/path/to/pi-1.9.0 \
PI_E2E_LEGACY_1_6_CLI=/absolute/path/to/pi-1.6.0 \
PI_E2E_LEGACY_1_8_CLI=/absolute/path/to/pi-1.8.0 \
  mise exec -- go test -v -count=1 ./agent/pi/tests/e2e \
  -run '^TestOfficialPiSession(ExtensionMinimum|Upgrade)$'
```

The minimum check rejects 1.8.0 and 1.9.0 when the Session needs the extension and
checks cleanup. The upgrade check saves a Session without the extension using
Pi 1.6.0 and 1.8.0, then resumes, replays, and continues the same Session with
1.10.0. Neither check calls a real model provider.

To check that Pi 1.10.0 resumes, replays and continues a Session saved by
Pi 1.9.0 against the same loopback model, run:

```sh
AGENT_SDK_TEST_PI_CLI=/absolute/path/to/pi-1.10.0 \
PI_E2E_LEGACY_1_9_CLI=/absolute/path/to/pi-1.9.0 \
  mise exec -- go test -v -count=1 ./agent/pi/tests/e2e \
  -run '^TestOfficialPiSessionUpgradeFrom19$'
```

The `claude mcp` and `antigravity mcp` scenarios require the exact CLI version in
`CLAUDE_MCP_E2E_VERSION` or `ANTIGRAVITY_MCP_E2E_VERSION`. They run the installed
binary against loopback model and MCP fixture servers; no real model call is
made. Each provider covers pure-modern and dual-protocol fixtures over both
transports and both Open and Resume. A pure-modern fixture rejects legacy
`initialize`; a dual-protocol fixture accepts it. Each harness asserts the
fixture observed `server/discover` (or another modern first request),
`2026-07-28` on the first request and `tools/call`, and the returned marker.

Existing Claude model probes isolate HOME/config and copy Anthropic auth
settings from the environment or `~/.claude/settings.json` without logging
credentials. Record the scenario, CLI version, endpoint type, assertions, and
cleanup result. Exit code `3` means `untriggered` (missing opt-in, active `CI`,
or Go skip); exit code `2` means missing required config.
[Scenario runner](../scripts/test-sdk-system-integration.py)

## Check Replay's official driver

Install the matching official driver and SDK on `PATH`, prepare a private
fixture ([Driver setup](../replay/drivers/README.md#官方-sdk-环境) ·
[Fixture preparation](../replay/docs/using-mock.md#准备材料与-fixture)), and
run `official-verify` (inspect `verification.json` per the
[verification contract](../harness/modules/replay/verification.md#official-verify))
or an authorized `official-record` (pass Agent args after the inner `--`; see
[recording instructions](../replay/drivers/README.md#按-case-录制)):

```sh
mise run replay:test:system-integration:official-verify -- --fixture-dir /absolute/prepared-fixture
mise run replay:test:system-integration:official-record -- --fixture-dir /absolute/prepared-fixture --cmd /absolute/path/to/agent
```

## External consumers

Validate a pushed SDK commit (40-character SHA) or a tagged Replay release
(checked out cleanly at that tag) in isolated temporary Go modules (requires
network access):

```sh
mise run sdk:test:acceptance:consumer -- "$SDK_SHA"
mise run replay:test:acceptance:consumer -- "$SDK_TAG"
```

The SDK task verifies the VCS origin, native/unified imports, public examples,
README snippets, and a separate Claude consumer; the Replay task checks the
public library and `go install` of `agent-replay`.
[SDK consumer task](../mise-tasks/sdk/test/acceptance/consumer) ·
[Replay consumer task](../mise-tasks/replay/test/acceptance/consumer)

## Read test timings

Timed tasks emit `Test timing |` lines and write JSON records under
`.artifacts/test-timing` (override per run with `SDK_TEST_TIMING_DIR` and reuse
the same directory when summarizing):

```sh
export SDK_TEST_TIMING_DIR="$PWD/.artifacts/test-timing/local-normal"
mise run test
mise run test:timing:summary
```

Run `test:timing:summary` even after failures to print the Markdown table and
write `summary.json` (failed tasks keep their exit code and elapsed time; skipped
real-CLI scenarios report `untriggered`). Compare normal and race runs only under
matching product, layer, `scope=layer`, revision, and runner conditions. Use the
aggregate record for total Replay wall time; SDK system time already includes the
fixed-recording gate, while standalone simulation or single-case runs report
`scope=scenario`. See [`scripts/test_timing.py`](../scripts/test_timing.py) for
the full JSON schema and record fields.

## Hosted gates

CI runs on Ubuntu 26.04 for pushes to `main`, PRs, and manual runs. SDK and
Replay report independently per mode. The branch ruleset still requires the
check names `ubuntu-24.04 / checks` for source, normal, pressure and SDK
formal jobs and `ubuntu-24.04 / race` for race jobs. Both checks run on Ubuntu
26.04. Fork PRs run these gates and skip the SDK external consumer.

| Job | Coverage and trigger | Timing artifact |
|---|---|---|
| Source quality and build | Ancestry, module/whitespace checks, `fmt:check`, `lint`, `validate-harness`, `quality`, `build`, TypeSpec contract & examples | |
| SDK formal verification | Go runner tests and `verify:formal` on every SDK checks run | `formal-results` |
| SDK normal | `sdk:test`, including `simulation-checks-ubuntu-26.04` | `sdk-checks-test-timings` |
| SDK race | Component and system together (uploads `simulation-race-component-system-ubuntu-26.04`), component integration separately | `sdk-race-{component-system,integration}-test-timings` |
| Replay normal | `replay:test` | `replay-checks-test-timings` |
| Replay race | Component and component integration together, system split between `replay:test:system:official` and `replay:test:system:core` | `replay-race-{component-integration,official,core}-test-timings` |
| SDK external consumer | Pushed head SHA on same-repo PRs, pushes, and manual runs | `sdk-consumer-test-timings` |
| Replay package | Source + installed candidate (sealed recordings with Codex, Claude, Pi drivers) on `main`, PRs, manual runs, and 4-target tag releases | `replay-<target>-test-timings` |
| Replay release consumer | Tagged module and `agent-replay` CLI install on `v*.*.*` tag push | `replay-consumer-test-timings` |

Replay CLI tests live in `tests/replay/e2e/`. They share synthetic peers and
fixture helpers under `internal/testsupport/replaytest/{conformance,fixturetest}`.

A same-repository PR targeting main runs 21 SDK checks jobs and one Replay
distribution job. The shared `test-build` job publishes two artifacts from one
checkout. Replay jobs download both normal and race CLIs from the same run’s
`replay-cli` artifact. Pressure jobs, including the optional manual candidate,
download `pressure-driver`. Each of four providers runs two parallel groups,
one for input and output and one for mixed10, mixed50 and ratio. Each group
runs its scenarios sequentially with two confirmations per scenario.
Rerunning `test-build` replaces both artifacts and reruns dependent jobs.

Timing summaries appear on each Actions run summary page, and jobs attempt to
upload timing and simulation artifacts even after failures.
[CI workflow](../.github/workflows/ci.yml) ·
[Replay package workflow](../.github/workflows/replay-package.yml) ·
[Release workflow](../.github/workflows/release.yml)

## Release preparation

One SDK tag versions the native clients, unified adapters, Replay library, and
`agent-replay` CLI. Before tagging, verify the target `main` SHA, imported
histories, required checks, SDK external consumer, simulation coverage in both
modes, and licenses/attribution (`NOTICE`). Version tag protection requires
`Release / verified main SHA`, recorded on `main` once both required checks and
the SDK external consumer pass.

### Build and validate the Replay release

Build a local CLI (default `.artifacts/replay/bin/agent-replay`; pass
`OUTPUT_BINARY [SDK_VERSION]` after `--` to customize):

```sh
mise run replay:check:source
mise run replay:build
```

For a native distribution, install driver build dependencies first
([Driver build dependencies](../replay/drivers/README.md#构建与测试)), then
build and validate into a new output directory (replace `--tag "$SDK_TAG"` with
`--allow-untagged` for untagged candidates):

```sh
dist=/absolute/new-dist
mise run replay:release -- --output "$dist" --tag "$SDK_TAG"
mise run replay:test:acceptance:package -- "$dist"
```

Pushing a `v*.*.*` tag runs the release workflow across Linux and macOS
(`amd64`/`arm64`) plus the Replay tag consumer, then publishes the four
`agent-replay_<tag>_<os>_<arch>.tar.gz` archives, Claude/Pi driver npm tarballs,
`manifest.json`, and `SHA256SUMS`. [Distribution workflow](../.github/workflows/release.yml)
