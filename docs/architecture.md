---
type: Architecture
title: SDK architecture and dependency boundaries
status: stable
description: "Defines repository module and dependency boundaries, code layout, and coding conventions for the native and unified SDKs."
tags: [architecture, dependencies, development]
---

# Architecture standards

These rules describe the agreed repository boundaries. For document ownership and
navigation, see the [documentation index](index.md). Package ownership and
provider onboarding are defined in [ADR 0007](../harness/adr/0007-sdk-replay-package-ownership.md);
SDK behavior lives in the [native behavior contract](../harness/modules/client/design.md)
and [Session module design](../harness/modules/client/session.md).

## Module and dependency boundaries

- Use a single Go module, `github.com/zoumo/agent-sdk-go`, with one root
  `go.mod`/`go.sum`, no nested modules, no `go.work`, and no root `*.go` files.
- Keep native SDKs (`client/codex`, `client/claude`, `client/pi`) mutually
  isolated: they must not import each other, `agent`, MASS, OpenTelemetry, or
  recording/replay tooling. Preserve original native answer handles and
  native-specific options; do not add old-path forwarding packages, a shared
  native answer state machine, or restored `TreeRecord`/`TreeEvent` APIs.
- Keep `agent` as an optional, adapter-neutral upper-layer contract rather than
  a root client or replacement for native APIs. Adapters (`agent/codex`,
  `agent/claude`, `agent/pi`) may import only their own `client/<provider>`,
  `agent`, `mcp`, `processenv`, and reviewed SDK-internal mechanics—never another adapter or
  another native client.
- Share `mcp` (external MCP config, validation, and caller-filesystem resolution)
  across `agent`, `agent/*` (including `agent/pi`), `client/codex`, and
  `client/claude` (including `client/claude/types`). `client/pi` does not import
  `mcp`; Pi external MCP is wired in `agent/pi`.
- Share `processenv` with native process clients and adapters. Its resolver
  also supports `mcp` without depending on MCP servers or native clients.
- Limit OpenTelemetry Go trace/metric APIs to the unified adapters and
  `agent/internal/telemetry` (which owns shared instruments including
  `agent.sdk.event.published` and `agent.unsupported_native_event`). Native
  clients use W3C carriers via `internal/tracecontext` (Codex and Claude) and
  stay independent of OpenTelemetry. `go.opentelemetry.io/otel/sdk` and exporters
  are test-only; the host owns provider setup, sampling, and export.
- Keep third-party primitives behind narrow internal boundaries: `internal/uuidv4`
  is the sole production importer of `github.com/google/uuid`, and `internal/queue`
  is the sole production importer of `github.com/zoumo/channx` (no
  `golib/*` package may enter SDK production builds).

The table below summarizes the allowed layers. [`scripts/check-boundaries.sh`](../scripts/check-boundaries.sh)
is the enforced source of truth for exact package import allowlists.

| Layer / package | Role | Allowed non-stdlib production dependencies |
|---|---|---|
| `client/{codex,claude,pi,antigravity}` | Native protocol clients, codecs, transport, lifecycle | Own `types` (Codex/Claude), `client/internal/*`, `internal/queue`, `processenv`; Codex and Claude also use `mcp` and `internal/tracecontext`, Codex alone uses `internal/codexbridge` (no `agent`, no cross-provider imports) |
| `client/{codex,claude}/types` | Native wire types and strict codecs | `client/internal/strictjson`; Claude `types` also uses `mcp` |
| `mcp` | Shared MCP configuration and validation | `processenv` |
| `processenv` | Shared process environment declaration, named-value resolution, and snapshot | None (standard library only) |
| `client/internal/strictjson` | Strict JSON validation | None (standard library only) |
| `client/internal/lineage` | Confirmed relationship facts ([contract](../harness/modules/client/child-observation.md#lineage-shared-relationship-rules)) | Standard library only (no native SDKs or answer authority) |
| `agent` | Adapter-neutral unified contract, options, errors, `Tracer` | `mcp`, `internal/tracecontext` |
| `agent/{codex,claude,pi,antigravity}` | Provider adapters for `agent` | `agent`, `mcp`, `processenv`, own `client/<provider>` (and `types`), `agent/internal/*`, `internal/{queue,uuidv4}`, OTel `trace`/`metric` APIs, `internal/codexbridge` (Codex only) |
| `internal/codexbridge` | Internal Codex stream injection and recovery coordination | Standard library only |
| `agent/internal/*` | Shared adapter mechanics (`corelease`, `eventstream`, `eventenvelope`, `historyreader`, `interactionledger`, `interrupt`, `submissiontrace`, `telemetry`) | `agent` plus narrow per-package primitives (`internal/queue` for `eventstream`, `internal/uuidv4` for `eventenvelope`/`interactionledger`, OTel APIs for `telemetry`); never native SDKs or adapters |
| `agent/internal/sessionstatus` | Shared live background snapshots and cancellation authority for the four provider adapters | `agent` |
| `internal/{queue,tracecontext,uuidv4}` | Concurrent FIFO ([delivery](../harness/modules/client/session.md#delivery-event-delivery)), W3C carrier check, UUIDv4 | `github.com/zoumo/channx` (`queue`), `google/uuid` (`uuidv4`), none (`tracecontext`) |
| `internal/testsupport/mocktest`, `tests/simulation` | Test-only Replay bridge and SDK simulation host | Public `replay` package only (never `replay/*` or `internal/replay/*`); excluded from SDK production |

Testing and source placement follow the [testing standards](testing-standards.md)
and [code layout](#layout-code-layout-standards).

<a id="layout-code-layout-standards"></a>

## Code layout standards

Follow [ADR 0007](../harness/adr/0007-sdk-replay-package-ownership.md) for
dependency direction, private visibility, and test placement. Move assets with
their owning packages, and update imports, embeds, scripts, examples, CI, and
documentation links whenever paths change.

<a id="layout-simulation-data-and-integration-fixtures"></a>

### Simulation data and integration fixtures

SDK simulation runs caller-owned fixtures in-process through
`internal/testsupport/mocktest` and public `replay` operations, keeping
persistent simulation evidence outside immutable recordings. Material
provenance, qualification, builtin selection, and downstream boundaries are
defined in [Simulation design](../tests/simulation/docs/design.md) and the
[Simulation runbook](../tests/simulation/README.md); story and case scope lives
in the [case catalog](../harness/acceptance/validation-cases.md). Synthetic
protocol inputs for code integration tests live under `internal/testsupport/`
with semantic names and must never be labeled as real recording evidence.

## Coding conventions

- Use clear names and idiomatic Go; write comments to explain why rather than
  repeating the code.
- Partition packages by real responsibility, prefer unexported declarations, and
  use domain-scoped `internal/` packages when splitting implementations.
- Extract shared helpers only to remove actual duplication, and optimize only
  for demonstrated requirements. Document the purpose, version, and provenance
  of every third-party dependency.
- Follow existing repository tooling and linter configuration; keep lint
  exceptions narrow and justified. Linting does not replace compilation, tests,
  or race runs.
- Keep logs separate from protocol stdout, never log credentials or secrets, and
  never mutate global logging or telemetry configuration from reusable packages.
