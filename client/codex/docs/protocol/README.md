# Pinned protocol provenance

The [native protocol design](../../../../harness/modules/codex/native-protocol.md)
defines the sources, maintenance process, and compatibility scope.

The [canonical compatibility record](../../README.md#compatibility) distinguishes
implementation from test evidence. Its machine-readable matrix is
[capabilities.json](capabilities.json). All source records in
[sources.json](sources.json) point to the same immutable official Codex revision,
`092d3acd6bec3e3a14bdc7e7a2810ab628ab759d` (workspace version `0.162.1`).

## What was inspected

1. `app-server-protocol/src/protocol/common.rs`: declared client request, server
   request, and notification registries, including source-only legacy/internal
   entries.
2. `app-server-protocol/src/rpc.rs`: envelopes, optional W3C request trace
   context (`W3cTraceContext`), string-or-i64 IDs, error payloads, and the
   absent `jsonrpc` member.
3. Stable aggregate schema and experimental precomputed export archive:
   parameter/result definitions, schema membership, and native types.
4. `app-server-protocol/src/export.rs`: exclusions in generated aggregates and
   experimental variant/field gating.
5. Official stdio, WebSocket, local control socket, and transport dispatch
   source: framing, EOF, WebSocket controls, and managed-daemon shutdown.
6. Official Rust, TypeScript, and Python test sources, inspected for
   independently applied test-design patterns only (exact hashes in
   [sources.json](sources.json); Go tests are independently authored).

The inventory records the source-registry union (`in_stable_schema`,
`in_experimental_schema`, `experimental_gate`, and non-exhaustive
`field_experimental_gates`). Schema membership is not an SDK support or
server-runtime availability guarantee.

## Generated material

[types/schema.json](../../types/schema.json) holds the definition closure
selected by [generate_protocol.py](../../scripts/generate_protocol.py), which
verifies the pinned `0.162.1` experimental archive's Git blob and extracts
`json_schema["codex_app_server_protocol.schemas.json"]` before generating Go
bindings and synthetic round-trip tests. Exact paths, Git blob IDs, and raw-byte
SHA-256 digests are recorded in [sources.json](sources.json). The stable schema
is kept as an inspected source only.

**Schema pin (`0.162.1`) vs. `thread/inject_items` runtime check (`0.166.0`)**:
The generated schema pin remains Codex `0.162.1` (`092d3acd...`), whose archive
already declares `ThreadInjectItemsParams` and `ThreadInjectItemsResponse`.
Separately, runtime source inspection at Codex `0.166.0`
(`6ff1e1ca3b30fc8b914720681fcf5fe62e95f856`, core session injection and
app-server `thread_inject_items` tests) was used solely to confirm the
server-side idle history-only path versus the running-turn pending-input path.
RPC success proves acceptance only, not consumption or durable recording.

Handwritten `types.W3cTraceContext` follows the optional trace fields in pinned
`app-server-protocol/src/rpc.rs` (outside the generated parameter/result closure)
and is emitted as top-level `trace` on `turn/start` envelopes via
`codex.WithTraceContext`.

## Server request resolution

- **Request registry**: [common.rs L1780–L1850](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-protocol/src/protocol/common.rs#L1780-L1850)
  declares `item/commandExecution/requestApproval`,
  `item/fileChange/requestApproval`, `item/permissions/requestApproval`,
  `item/tool/requestUserInput`, and deprecated `applyPatchApproval` /
  `execCommandApproval` (v1 definitions in [v1.rs L141–L181](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-protocol/src/protocol/v1.rs#L141-L181); no current production sender verified for legacy methods).
- **Resolution notification**: [v2/notification.rs L71–L77](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-protocol/src/protocol/v2/notification.rs#L71-L77)
  carries only `threadId` and `requestId`. Emitted by
  [thread_lifecycle.rs L887–L911](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/request_processors/thread_lifecycle.rs#L887-L911)
  and [bespoke_event_handling.rs L1637–L1689](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/bespoke_event_handling.rs#L1637-L1689)
  when a pending request no longer needs an answer (including error or
  interrupted-turn transitions). The registry defines no generic client
  cancellation method.

## Remote transport and authentication

- **WebSocket framing**: pinned [websocket.rs L290–L389](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-transport/src/transport/websocket.rs#L290-L389)
  uses one complete text message per JSON envelope; binary frames are
  unsupported (the official [test client](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/tests/suite/v2/connection_handling_websocket.rs#L907-L928)
  also rejects them). An independently authored guard enforces
  [RFC 6455 sections 5.1–5.2](https://www.rfc-editor.org/rfc/rfc6455#section-5.1)
  server masking and canonical length rules before decoding.
- **Upgrade auth**: pinned [upgrade handler](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-transport/src/transport/websocket.rs#L89-L125)
  rejects browser `Origin` headers and invokes
  [websocket-auth/src/lib.rs L286–L318](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/websocket-auth/src/lib.rs#L286-L318)
  at upgrade time only.

## Session and descendant source evidence

Source bytes inspected on 2026-10-25 at the pinned
`092d3acd6bec3e3a14bdc7e7a2810ab628ab759d` commit (source findings only, not
live runtime certification):

| ID | Official source (same commit) | SHA-256 and finding |
| --- | --- | --- |
| C1 | [v2/thread.rs](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-protocol/src/protocol/v2/thread.rs) | `553d99d01eed0c7a9073f481938f7dd68ef633879be0e1ffd8373778c937b158`; lines 236–332 settings/model/effort/notification, 1394–1465 ancestor/source/archive/page, 1551 response cursor. |
| C2 | [v2/turn.rs](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-protocol/src/protocol/v2/turn.rs) | `eb1a99cc72a65af84f933073881bfc0440288fb629de7ec92b7c1b50d3530779`; `turn/start` and `turn/steer` (with `expectedTurnId`) are distinct requests. |
| C3 | [turn_processor.rs](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/request_processors/turn_processor.rs#L931) | `50bc2dd50ba86c569a81abbe527000735ae90280dcaf8502e9e8c1641864f7b7`; settings submits `Op::ThreadSettings` and returns an empty response; does not prove active execution switched. |
| C4 | [thread_processor.rs](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/request_processors/thread_processor.rs#L2524) | `2c40a6db590c9823a6775b28c2e125544583246318ce038166d28fb57a10ab29`; `DirectChildrenOf`/`DescendantsOf`, mutually exclusive filters, and storage errors; best-effort auto-attach from line 3607 is not proof of complete observation. |
| C5 | [thread_lifecycle.rs](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/request_processors/thread_lifecycle.rs) | `967cbda6493c971232d5434af690e0c86a318589492d3c14344ee249a7267457`; resume returns `Thread` and warm resume can resend pending requests; not a side-effect-free auto-subscription. |

Additional lifecycle and descendant references at the same commit:

- **Disconnect / warm resume**: [unload state machine](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/request_processors/thread_lifecycle.rs#L20-L104),
  [single-client stdio shutdown](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/lib.rs#L1163-L1187),
  and [warm resume](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/request_processors/thread_lifecycle.rs#L714-L836).
- **A (auto-attach / lag)**: [lib.rs L1291–L1319](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/lib.rs#L1291-L1319)
  and [thread_processor.rs L3607–L3639](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/request_processors/thread_processor.rs#L3607-L3639).
- **C/I (collab & items)**: [v2/item.rs](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-protocol/src/protocol/v2/item.rs).
- **V (spawn / Started)**: [spawn.rs L185–L239](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/core/src/tools/handlers/multi_agents_v2/spawn.rs#L185-L239),
  [multi_agents_v2.rs L45–L54](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/core/src/tools/handlers/multi_agents_v2.rs#L45-L54),
  and [turn_start.rs L4493–L4593](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/tests/suite/v2/turn_start.rs#L4493-L4593).
- **T (Thread data)**: [v2/thread_data.rs L204–L271](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-protocol/src/protocol/v2/thread_data.rs#L204-L271).
- **N/R (registries)**: [common.rs](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server-protocol/src/protocol/common.rs).
- **L (turn complete / idle)**: [bespoke_event_handling.rs L186–L203](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/bespoke_event_handling.rs#L186-L203)
  and [thread_status.rs L148–L158](https://github.com/openai/codex/blob/092d3acd6bec3e3a14bdc7e7a2810ab628ab759d/codex-rs/app-server/src/thread_status.rs#L148-L158).

Local regression coverage: [Session regression tests](../../tests/componentintegration/session_native_regression_test.go) ·
[Replay index](../../../../replay/data/index.json).

## Licensing

Original SDK code is licensed under Apache-2.0. Derived official protocol names,
schema material, generated bindings, and the method inventory come from OpenAI
Codex under Apache-2.0 ([LICENSE](../../LICENSE), [NOTICE](../../NOTICE)). No
competing Go SDK implementation or test source is incorporated.

The WebSocket transport dependency is
[`github.com/coder/websocket` v1.8.15](https://github.com/coder/websocket/releases/tag/v1.8.15)
(commit `9c8faadccd1b679e811a79ce506f8a10237251ad`, ISC; unmodified notice in
[third-party/coder-websocket-LICENSE.txt](third-party/coder-websocket-LICENSE.txt)).
Module checksums, license SHA-256, source links, and CI action pins are recorded
in [dependencies.json](dependencies.json) and root `go.sum`.

## Rechecking this record

Run the offline consistency check from `client/codex/`:

```sh
python3 docs/protocol/verify_inventory.py
```

To verify every inspected upstream file and registry against an official
checkout at the exact revision, pass its checkout directory:

```sh
python3 docs/protocol/verify_inventory.py path/to/official-codex-checkout
```

The offline check validates inventory counts, local test paths, and the
generated schema digest; with the pinned checkout it also verifies source
SHA-256 digests, Git blob IDs, registry membership, source lines, and schema
memberships. Run the [SDK checks](../../../../docs/testing.md) for current test
results.
