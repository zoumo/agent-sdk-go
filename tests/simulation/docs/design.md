---
type: Guide
title: SDK-owned simulation with Replay
status: stable
description: "How SDK simulation prepares fixtures, connects in-process streams, checks business assertions, and reports evidence."
tags: [simulation, replay, acceptance]
---

# SDK simulation

The SDK owns simulation, its Go driver, business assertions, policy comparison,
parallelism, cancellation, coverage and the authenticated loopback bridge used
for remote close. The same-module Replay library owns case and
binding contracts, official drivers, recording/verification, material
qualification, strict replay, history materialization, preparation, export and
typed execution evidence.

SDK test and simulation processes link the Replay library in-process through
the test-only `internal/testsupport/mocktest` bridge. Replay reads the SDK
version and revision or dependency checksum from Go build information, and the
bridge checks the fixture against the linked build while preserving original
material provenance.
[Identity resolver](../../../replay/internal/version/identity.go) ·
[Replay library](../../../replay/README.md) ·
[Connection ownership and order](#connection-ownership-and-order)

## Lifecycle and configuration

Simulation prepares one caller-owned fixture per provider/policy and case or
external recording. Policy comparison runs in separate SDK host processes, but
each stdio host owns its in-process mock. Remote-close instead owns both mocks in
the simulation process behind the authenticated bridge. Each host receives a
new absolute output directory and never mutates a recording or prepared source.

The preparation result must be schema 7 with an embedded module identity,
material source identity, enabled mock route, execution environment, workspace,
protocol cwd and declared connection set. Validate all of those values and the
linked SDK build identity before protocol I/O. A missing or mismatched value fails
closed.

For each declared connection, follow [connection ownership and order](#connection-ownership-and-order).

The driver performs typed public Session/Client/history operations and retains
native answer handles. It emits business results and deliveries. A policy
comparison happens only after both independent hosts complete.

Remote-close uses the SDK-owned authenticated loopback main/probe forwarding.
The bridge adapts WebSocket frames to the same directional stream endpoints.
The mock remains in the simulation process. Extra connections are rejected;
both owned connections are closed, drained and checked against their reports so
main and probe provide independent evidence of disconnect and service
availability.

## Connection ownership and order

1. Prepare or open a fixture and register cleanup. The caller owns the prepared
   and exported directories. The bridge creates two directional streams and
   keeps diagnostics separate from the protocol.
2. Start `StartMockAgent` and read `run.Start` before creating the SDK client.
   Once Replay claims the connection, it owns the fixture-side endpoints. The
   SDK takes the opposite endpoints after opening. If startup fails before an
   SDK client takes ownership, the bridge reclaims its endpoints and settles any
   started run.
3. Construct the provider stream session with the execution overlay, complete
   replacement environment and validated native arguments from `run.Start`:
   - Codex uses `codexstream.NewClient` for native flows and `codexstream.NewCore`
     for unified admission. Both use `ProtocolCwd`, validate `NativeArgs`, and
     run the native `initialize` and `initialized` exchange before business RPCs.
     Only the internal test host can supply directional streams. No process is launched.
   - Claude: `claude.OpenStreams`, using `Workspace` and the execution's
     configuration scope.
   - Pi: `pi.Attach`, attaching the directional RPC protocol streams directly
     (with saved history scoped to the execution's session directory and project).

   Keep the environment in the transport and omit its values from reports and
   logs. Explicitly join any additional declared connection to the same
   execution ID.
   [Bridge](../../../internal/testsupport/mocktest/library.go) ·
   [Codex streams](../../../internal/testsupport/codexstream/stream.go) ·
   [Claude streams](../../../client/claude/stream.go) ·
   [Pi streams](../../../client/pi/session.go)
4. Consume output while watching `FullConsumption()` and `Done()`. When Replay
   signals full consumption, call `CloseInput()` to close only the SDK write
   end. Keep reading through output EOF. If the mock stops before full
   consumption, use `Wait` to read its terminal result.
5. Close the SDK client or Session and settle every mock run with `Wait`. On
   cancellation or failure, use a separate bounded cleanup context. Abort
   unfinished runs to release blocked I/O. `Wait` settles the current
   connection. Read the typed execution report for the exact ID after all
   declared connections settle. Export any required material before removing the
   fixture.

### Library integration acceptance

- Run through the internal Codex stream adapter and public Claude and Pi APIs using the
  linked Replay library in-process. The dependency gate excludes Replay from
  production packages.
- Read the [execution report](../../../harness/modules/replay/mock.md#executionreport)
  for the joined execution and assert the public SDK result separately. For SDK
  half-close coverage, verify the client can still read the final server frames.
- Bind each report to the fixture, exact execution and exported material. Treat
  identity or material mismatches and incomplete terminal evidence as failures.
  Read execution evidence before removing the caller-owned fixture.
  [Evidence rules](#evidence-and-errors) ·
  [Offline gate](../../../docs/testing.md#run-the-fixed-recording-gate) ·
  [Bridge tests](../../../internal/testsupport/mocktest/peer_test.go)

<a id="内置材料与下游直接使用"></a>

## Material ownership

Prepare is the only material source entry. Export to a new directory outside
the prepared fixture is the only assertion-input source. Validate the complete
export inventory, plan/source-plan relation, native-stream hashes, manifest-bound
saved history, report, official origin and connection set.

SDK assertion projections are INTERNAL SDK data derived from the public export.
The projection may decode a synthetic envelope or copy an
`agent-mock-jsonl` source, but it retains both source and projected hashes.
Runtime paths remain distinct from exported paths. Opaque history IDs never
become filesystem paths.

Although `replay/` lives in the same module, SDK simulation does not duplicate
recordings, scenarios or official drivers into SDK packages, and never traverses
Replay's private material or execution storage. It calls only Replay's public
prepare, open, export, stream-session and typed report operations. An external
recording is passed only to those public operations.

## Strict replay

After the host settles its connections, read the [Replay execution report](../../../harness/modules/replay/mock.md#executionreport) for the execution used by this case. Record its verdict alongside the SDK business assertions. For an intentional disconnect, assert the expected failure and cleanup evidence. The [strict replay contract](../../../harness/modules/replay/mock.md#严格回放) defines protocol matching and failure.

<a id="story-数据格式与存储"></a>

## Evidence and errors

Persist the embedded module version/sum/revision and Go build identity, SDK
source/build identity, prepared schema-7 identity, source and export hashes,
runtime/export separation, projection provenance, SDK results and deliveries,
typed connection reports and cleanup results outside recordings.

The business result and the protocol/evidence result remain separate. A business
pass stays visible when later replay, evidence, bridge or cleanup validation
fails, while the overall run fails. A business result does not erase a protocol
failure.

Typed reports bind the fixture, execution, material and every declared
connection. Evidence validation must bind exactly the execution that used the
exported material, even if SDK projection files are later unavailable. Never
weaken strict matching or change production SDK behavior to make a fixture pass.

Cleanup uses a separate bounded context and removes every successful prepared
fixture, including after export/projection failure, business failure and
cancellation. Missing, corrupt or mismatched evidence fails closed.

The gate expands the [admission manifest](../../../replay/data/behavior/admission-v2.json)
into required provider, behavior, and variant combinations. The catalog supplies
the binding and assertions for every combination. A missing capture leaves an
unverified row. An unmet admission assertion produces a blocker with the
provider, behavior, variant, assertion ID, and reason.

## Versioned admission waivers

A manifest waiver is an exceptional release-policy decision for one exact
provider, behavior, variant, and assertion. It does not remove the Required
entry or act as execution evidence. The gate copies the manifest entry into the
matching admission slot. It supports two distinct scopes. A planned binding
must still have one assertion and no candidate material. A
`live-selected-path` binding must have multiple assertions and an exact
verified, admitted official baseline material. Evidence lookup failures take
precedence over both branches. External recordings, single-case runs,
capability items, changed bindings, and other material identities follow the
strict path.

The row and its sole assertion become `waived`, and the assertion retains the
versioned policy metadata. The original facts remain explicit: simulation and
source verification are `unverified`, official adoption is `missing`, material
status is `not-evaluated`, and replay qualification is false. A waived row has
no artifact, run, session, material, source selection, error, or observation.
The admission summary counts empirically passed and separately waived execution
items and assertions. Waived values never enter the passed counts.

Admission policy is satisfied only when passed plus waived covers the complete
non-empty item and assertion totals and no blockers remain. A waiver-only
admission matrix can therefore satisfy admission policy while its empirical
pass count remains zero. This result says the policy accepted a known exception,
not that the native behavior worked. Regression is evaluated independently and
never consumes admission waivers.

For a material-backed binding, the gate executes the frozen official material
before considering the waiver. The descriptor, plan, manifest, recording,
source identity, driver profile, provider, case, and connections must match the
current baseline and builtin evidence. Each expected execution must pass its
sibling assertions and the complete strict replay contract, including business
success, full consumption, client EOF, cleanup, and one stable execution ID.
The policy-named assertion must have no candidate observation. Only then does
that assertion become `waived`; the row keeps its actual simulation, material,
verification, and replay facts, and `coverageEligible` remains false. If the
named assertion has a valid observation, the row remains `passed` and does not
use the waiver. A missing sibling, duplicate run, invalid candidate,
material mismatch, or execution, evidence, protocol, bridge, or cleanup error
keeps the row blocked.

The coverage reader recomputes aggregates from the rows and current policy. It
accepts a planned waived row only with the original empty and unverified facts,
and a material-backed waived row only with the exact material, source, replay,
run, sibling observation, and policy facts above. Missing rows, duplicate rows,
stale schema versions, removed or changed waivers, unauthorized waived markers,
fabricated or orphan observations, wrong material values, incomplete replay,
and any failure field make the report ineligible. Report-supplied aggregates
have no authority. Archived reports remain readable with their historical facts
and do not qualify a new release.

The [regression policy](../commitments.json) preserves commitments independently
of the current bindings and available recordings. Removing a committed binding
or assertion invalidates the matrix. Moving a committed item out of admission
moves its checks to the regression verdict. Both verdicts use the same replay,
cleanup and per-execution assertion checks.

When a live binding has an adopted builtin material, the gate checks the
descriptor, plan, manifest, and recording hashes against the builtin snapshot.
A pass requires SDK business success, full replay consumption, client EOF, and
cleanup. The report binds these results to the SDK commit, the behavior contract,
and the admission manifest. A single-case run or external capture can provide
diagnostic evidence for its own scope.

### Provider assertion observations

A provider's SDK driver can write `behavior-assertions.json` in the SDK output
directory. Write an array of objects with `case`, optional `variant`, `id`, and
`observation` fields. Use the catalog assertion ID and a reference to the
observed SDK operation or result. The runner chooses the behavior and variant,
ties each observation to the validated Replay execution ID, and independently
checks each required assertion.

A provider can also register a collector with `registerBehaviorObserver` in
the simulation package. The collector reads the SDK evidence for the selected
behavior. When the run contains the driver file, the runner uses its entries.

## Adoption and regression gates

For SDK host setup and evidence collection, follow [connection ownership and order](#connection-ownership-and-order).
The offline simulation gate enforces the provenance and coverage rules above.
It also rejects retired process-oriented implementation and documentation
interfaces.

A synthetic fixture, a protocol peer or a code integration test cannot fill a
real-material slot. The gate preserves failure evidence and leaves the source
index unchanged.

## Tests and dependencies

`internal/testsupport/mocktest` is the shared test-only bridge. It imports the public Replay
library, prepares and opens fixtures, creates directional streams and exposes
typed evidence. It contains no protocol matcher, imports no native SDK and
does not depend on `os/exec`.

Native tests use `codexstream.NewClient`, `claude.OpenStreams`, and `pi.Attach`.
Synthetic capture input remains SDK-owned and is passed to library prepare.
Existing synthetic protocol peers remain valid for non-replay contract tests
but are not simulation evidence.

The module-graph gate proves that production packages stay independent of Replay.
The bridge checks embedded fixture identity against the current SDK build. The removed-surface gate scans code and SDK documentation
for retired process contracts.

Real Agent/model execution and new recording remain explicit opt-in work outside
default validation.
