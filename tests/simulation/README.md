# SDK simulation

Use this runbook to run the Go SDK against fixed native recordings. The SDK's Go
drivers call public SDK operations and check application behavior, while the
linked Replay library prepares fixtures, matches protocol traffic, and produces
typed results. For architecture, material ownership, connection call order, and
evidence rules, see [Simulation design](docs/design.md).

<a id="fixtures-仿真录制与测试输入"></a>

## Running simulations

Run commands from the repository root after preparing the toolchain and
dependencies. [Test execution guide](../../docs/testing.md)

Default simulation runs offline with no model calls or new recordings. Real
recordings, official verification evidence, and synthetic code-integration
inputs under `internal/testsupport/` are kept strictly separate—never rewrite
frames, IDs, unknown fields, numeric lexemes, or provenance to obtain a pass.
See [Material ownership](docs/design.md#material-ownership) and
[Evidence and errors](docs/design.md#evidence-and-errors) for provenance rules.

Set `-simulation.output` to a new absolute archive directory whose parent
exists.

```sh
# Strict full-matrix system gate
mise run sdk:test:system:simulation -- \
  -simulation.jobs=2 -simulation.output=/absolute/new-gate

# Strict full-matrix system gate with the race detector
AGENT_SDK_TEST_MODE=race mise run sdk:test:system:simulation -- \
  -simulation.jobs=2 -simulation.output=/absolute/new-race-gate

# Single built-in behavior and variant
mise run sdk:test:system:case -- \
  -simulation.provider=codex -simulation.case=tools.call-external-mcp \
  -simulation.variant=stdio -simulation.output=/absolute/new-case

# Single external capture directory
mise run sdk:test:system:case -- \
  -simulation.recording=/absolute/external-capture -simulation.output=/absolute/new-capture
```

A single-case run uses the same behavior selector as Replay. Its `behaviorStatus`
reports whether it obtained every named assertion. A passed behavior result
includes the SDK revision, material hashes, and the execution ID for each
observation. Older summaries can still describe the frozen driver's run.
The current behavior remains unverified if its assertion evidence is missing.

The tasks also accept `-simulation.timeout` to adjust the simulation timeout.
In a linked worktree, commit the source before running the tasks. `TestMain`
builds the SDK driver and starts each driver in its own environment, workspace,
and process group.

The test uses a short private directory for the run and archives evidence
afterward. See [the fixed recording gate](../../docs/testing.md#run-the-fixed-recording-gate)
for the default archive location, cleanup, and failure handling.

## Reading reports

Start with the [SDK behavior catalog](../../replay/docs/behavior-catalog.md) to
find the target behavior and variant. To render provider coverage for a
specific SDK commit, use the Replay CLI from the same catalog checkout.

```sh
agent-replay catalog --agent codex --sdk-revision "$SDK_SHA" \
  --coverage /absolute/gate/coverage.json
```

Add `--query` with a behavior name, key, or variant to narrow the view. The
SDK column shows unverified when a matching full-matrix result is unavailable.
The table links to the versioned report and names each row's archived summary.
Use that archive to inspect the actual assertions and Replay executions.

Check `scope`, `schemaVersion`, `sdkRevision`, `contractVersion`,
`admissionVersion`, and `admissionSHA256` before using a report. The current
full-matrix report can qualify a release when both `admission.status` and
`regression.status` are `passed` and all of those values match the intended
run. The release obligations and any versioned exceptions come from the
[admission manifest](../../replay/data/behavior/admission-v2.json).

The [commitment list](commitments.json) preserves provider, behavior, variant
and assertion IDs across changes to admission. Review additions to support
commitments alongside the catalog. A committed item outside admission counts
toward `matrix.regressionSlots`. Inspect `regression.blockers` for missing
evidence, binding downgrades and failed assertions. The full matrix enforces
both verdicts in normal and race CI.

- **`coverage.json`** lists each provider, behavior, and variant. The `caseId`
  identifies the original fixture. Each entry in `assertions` names the required
  check and links observations to their Replay execution IDs. Read
  `admission.blockers` for the exact provider, behavior, variant, and assertion
  that blocked release. `admission.passed` counts execution items and
  `admission.assertionsPassed` counts individual checks that have complete SDK,
  Replay, and cleanup evidence.
- **`summary.json`** lists SDK business results, material and descriptor hashes,
  and the Replay verdict for each policy run. Read `replay.fullConsumption`,
  `replay.clientEOF`, and `replay.cleanupComplete` for the strict replay
  requirements. Follow the case's `artifact` directory in `coverage.json` to
  the archived summary and execution evidence.
- **`officialMaterial`** records the selected builtin material's source
  qualification. Compare its descriptor, plan, manifest, and recording hashes
  with the material that the SDK consumed. A source can retain official
  qualification while the current behavior lacks SDK evidence.

Use the `single-case` and `external-recording` scopes to diagnose individual
runs. Historical coverage reports retain their original counts and case IDs.
Their results describe the contract and SDK build used at the time.

An admission waiver is a versioned, exact exception recorded in the manifest,
not evidence that the behavior or assertion passed. A matching planned
execution with no candidate material and one assertion keeps the whole row as
unverified fact, with that sole assertion `waived`. The assertion repeats the
current waiver metadata, and the row has no artifact, run, session, material,
source, or observation.

A waiver on a multi-assertion `live-selected-path` must first run its exact
verified and admitted official material through strict replay. Every sibling
assertion must pass for every expected execution, including full consumption,
client EOF, cleanup, the original execution ID, and the exact descriptor,
plan, manifest, recording, connection, and source identity. Only then may the
one policy-named assertion with no observation become `waived`; the row keeps
its passed simulation, available material, and replay qualification facts
while `coverageEligible` stays false. A valid
observation for the named assertion wins: the row remains `passed` and does not
consume the waiver. A missing sibling, candidate observation, wrong material,
duplicate run, error, or non-full scope cannot be waived.

`admission.waived` and `admission.assertionsWaived` count these exceptions
separately. They are never added to `admission.passed` or
`admission.assertionsPassed`.

Admission status becomes `passed` only when empirically passed and validly
waived items and assertions cover the complete non-empty matrix and no blocker
remains. The gate log reports both passed and waived counts. Regression does
not consume admission waivers: a committed item must pass independently.
Removing a waiver or changing it invalidates reuse of an old report. Failed
materials, evidence lookups, simulation, protocol, bridge checks, or cleanup
cannot be waived.

## Antigravity ACP

Select an Antigravity behavior by its catalog key. For MCP, include the
`stdio` or `streamable-http` variant.

```sh
mise run sdk:test:system:case -- \
  -simulation.provider=antigravity '-simulation.case=tools.call-external-mcp[stdio]'
```

Read `behavior` in `summary.json` for the SDK revision, execution ID,
and individual assertions. Follow each observation to `sdk/deliveries.jsonl`.
Read `evidence.json` for full frame consumption, client EOF, and cleanup.
The follow-up, history, resume, and system instruction flows can use two ACP
connections in the same execution. When selecting either system instruction
behavior, Replay consumes both connections and reports the selected phase.

To check the ACP driver, use the same key with `agent-replay prepare --agent
antigravity --case`, then run `agent-replay official verify` on that fixture.
The official driver verifies native connection release. Run `session.stop-core`
in the Go simulation to verify `Core.Stop`, repeated stop, and rejected operations
after stop.

For `decision.approve-mcp-tool[child]` (`SDK-CASE-040`), the Go native client
approves the original child tool request on `main`. A fresh ACP connection
(`probe`) loads the saved child session and checks the tool ID, marker, and
message to the root. Earlier single-connection recordings require opening
two sessions on one client and support only the official driver replay.
[Install the official driver](../../replay/drivers/README.md#安装-antigravity-driver)

## Replaying Pi extensions through the unified Go SDK

The fixed recording gate replays official Pi cases through the native Go SDK.
[Shared cases](../../harness/acceptance/validation-cases.md)
Use this on-demand entry point for controlled captures made through the unified
Client. On a Unix host with a writable `/tmp`, build the driver from the
repository root with the same-module Replay library:

```sh
GOWORK=off mise exec -- go build \
  -o /absolute/go-simulation-driver ./tests/simulation/driver
```

Supply the unchanged Replay consumer export directory for the selected case
(`material.json`, `plan.json`, and `raw/raw.jsonl`), captured from the unified
flow on official Pi 1.6.0 with a controlled loopback model (recording
`get_commands` during session open and `streamingBehavior: steer` on explicit
prompts). Write `/absolute/request.json` with an absolute path to the export and
a new output directory whose parent already exists:

```json
{
  "case": "012",
  "material": "/absolute/pi-extension-captures/012/export",
  "output": "/absolute/new-replay-012"
}
```

```sh
/absolute/go-simulation-driver --pi-extension-replay /absolute/request.json
```

Run each case from `008` through `014` and from `037` through `038` with its own
export and output directory. The driver starts a local mock backed by the Replay
Go library and maps the recorded temporary extension path to the SDK session's
generated extension and configuration on disk. Run replays of the same export
serially because they reserve the same temporary path.

Read `observations.jsonl` for SDK events, acknowledgments, and session close.
The execution report binds the source hash and matched frame count to the strict
replay result, full consumption, and client EOF. Use the source capture report
to verify native Pi cleanup and the loopback model requests.
