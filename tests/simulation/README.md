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

The [Replay case catalog](../../replay/data/scenarios/index.json) defines 61
cases across eight behavior categories. The `tier` field identifies 18
admission cases and 43 capability cases. The `category` field identifies the
behavior. The fixed recording gate applies the same
[18 admission cases](../../harness/acceptance/validation-cases.md#准入清单)
to Codex, Claude, Pi, and Antigravity, for 72 admission results and 172
capability results.

Cases 048–061 define capability checks. Each has explicit provider bindings
and no adopted material for the new case ID. Reuse a frozen recording only if
its evidence covers the specific check. Report the 048 receipt separately
from the 005 write, the 049 URL decisions separately from the 042 form
decisions, and the 050 document result separately from the 004 image result.

When rechecking an existing recording, use the catalog's `expect.checks`.
For case 005, find the complete native write of the second prompt after
observed progress. For case 031, check Session Close and Core Stop,
including repeated Stop and rejected operations after Stop. For case 033,
check discovery and metadata. Check main-session messages separately in
043. Report the creation and runtime phases of 027 separately, and report
the turn grant, session grant, and denial of 041 separately. Keep the frozen
plan, material, and original report. Record each conclusion for the current
contract with its own evidence.

- **`coverage.json`** records the tier, effective provider binding, source
  verification and adoption, exact material hashes, and Go SDK replay result
  for each provider and [shared validation case](../../harness/acceptance/validation-cases.md#验证-case).
  Check each admission row against the provider binding and the adopted
  material in [the recording index](../../replay/data/index.json).
  Compare the material descriptor hash from the index and the plan,
  manifest, and recording hashes from the report. Read `admission.blockers`
  for the provider and case of each failure. Use the case output to identify
  missing material, invalid hashes, incomplete consumption, or cleanup
  failures.
  The `capabilityCounts` object counts `supported`, `planned`, `unsupported`,
  `unverified`, and `failed`. The `cases` array retains evidence for each result.
  A case qualifies for admission or capability support when the current SDK
  fully consumes the verified and adopted builtin material and completes cleanup.
  Use `sdk:test:system:case` to check one external capture. Passing
  `-simulation.recording` to the gate replays the selected capture for diagnosis.
  Every admission slot still requires its own builtin evidence.
- **`summary.json`** keeps SDK business results separate from protocol,
  evidence, bridge, and cleanup failures. A business pass stays visible even
  when a later protocol or cleanup check fails the run.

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
after stop. Child-session MCP approval has adopted official evidence under
`SDK-CASE-040`. Its Go execution path is unavailable.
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
