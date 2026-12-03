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

# Single built-in provider and case
mise run sdk:test:system:case -- \
  -simulation.provider=claude -simulation.case=SDK-CASE-007 -simulation.output=/absolute/new-case

# Single external capture directory
mise run sdk:test:system:case -- \
  -simulation.recording=/absolute/external-capture -simulation.output=/absolute/new-capture
```

The tasks also accept `-simulation.timeout` to adjust the simulation timeout.
In a linked worktree, commit the source before running the tasks. `TestMain`
builds the SDK driver and starts each driver in its own environment, workspace,
and process group.

The test uses a short private directory for the run and archives evidence
afterward. See [the fixed recording gate](../../docs/testing.md#run-the-fixed-recording-gate)
for the default archive location, cleanup, and failure handling.

## Reading reports

Look up a case's tier and category in the story files in the [Replay case
catalog](../../replay/data/scenarios/index.json). The `tier` field identifies
admission and capability cases. The `category` field identifies the type of
behavior. The current fixed recording gate uses the provider requirements in
the SDK acceptance matrix. The [18 admission contracts](../../harness/acceptance/validation-cases.md#准入清单)
include cases 043–047. The bindings identify native SDK paths for 19 of
the 20 provider and case combinations. Antigravity 043 is planned.
Preparation reports its missing history adapter. All 20 combinations
need an official recording and verification, adoption of the exact
material, and public Go SDK checks.

Cases 048–061 define capability checks. Each has explicit provider bindings
and no adopted material for the new case ID. Reuse a frozen recording only if
its evidence covers the specific check. Report the 048 receipt separately
from the 005 write, the 049 URL decisions separately from the 042 form
decisions, and the 050 document result separately from the 004 image result.

When rechecking an existing recording, use the catalog's `expect.checks`.
For case 005, find the complete native write of the second prompt after
observed progress. For case 031, check Session Close and Core Stop,
including repeated Stop and rejected operations after Stop. For case 033,
check discovery and metadata. Report the creation and runtime phases of
027 separately, and report the turn grant, session grant, and denial of 041
separately. Keep the original material and report when a check needs new
evidence.

- **`coverage.json`**: Reports source verification, route, requirement, and SDK
  simulation status (`passed`, `failed`, or `unverified`) for each provider and
  case in the [SDK acceptance matrix](coverage.go)
  ([Shared validation cases](../../harness/acceptance/validation-cases.md#stories-sdk-用户故事)).
  Missing required coverage or corrupt sources fail the gate; optional business
  failures are retained. Passing `-simulation.recording` to
  `sdk:test:system:simulation` still evaluates the full matrix (leaving other
  rows `unverified`); use `sdk:test:system:case` to check one capture. Only
  qualifying native recordings fill required coverage.
- **`summary.json`**: Keeps SDK business results separate from protocol,
  evidence, bridge, and cleanup failures. A business pass stays visible even
  when a later protocol or cleanup check fails the run.

## Antigravity ACP

The fixed recording gate uses `agent/antigravity` and `client/antigravity.Attach`
for cases 001, 010, 011, 013, and 030. Case 001 uses two connections in one
execution and checks that the resumed session retains its ACP session ID and
conversation context. Each adopted case from 001 through 015, plus 021, 022,
023, 024, 027, 030, 031, and 039, can run through the Go SDK on demand.

```sh
mise run sdk:test:system:case -- \
  -simulation.provider=antigravity -simulation.case=SDK-CASE-012
```

To check the official driver, run `agent-replay prepare --agent antigravity`
with the case ID and a new fixture directory, then run `agent-replay official
verify` on that fixture. Use official verification for case 040, which checks
child-session identity through native ACP. Both verification paths check
business outcomes, complete frame consumption, client EOF, and cleanup.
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
