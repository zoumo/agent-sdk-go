# Pinned protocol provenance

The [native protocol design](../../../../harness/modules/codex/native-protocol.md)
defines the sources, maintenance process, and compatibility scope.

The [canonical compatibility record](../../README.md#compatibility) distinguishes
implementation from test evidence. Its machine-readable matrix is
[capabilities.json](capabilities.json). All source records in
[sources.json](sources.json) point to the same immutable official Codex revision,
`58a34cdec07973026e933ce8ee6d436df11d22b9` (workspace version `0.177.3`).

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
verifies the pinned `0.177.3` experimental archive's Git blob and extracts
`json_schema["codex_app_server_protocol.schemas.json"]` before generating Go
bindings and synthetic round-trip tests. The generator follows the snapshot's
references directly, including the flat `ThreadTurnsListTurn` entries and
their metadata records. Exact paths, Git blob IDs, and raw-byte
SHA-256 digests are recorded in [sources.json](sources.json). The stable schema
is kept as an inspected source only.

Regenerate from the official checkout at the pinned commit. Run these commands
from `client/codex/` with `CODEX_SOURCE` set to that checkout.

```sh
python3 scripts/generate_protocol.py "$CODEX_SOURCE/codex-rs/app-server-protocol/schema/precomputed/app-server-exports-experimental.json.zst"
gofmt -w types/types_generated.go types/schema_generated_test.go
```

The source pin identifies the schema input. Runtime check reports identify the
binary and transport exercised. The [recording index](../../../../replay/data/index.json)
retains the actual CLI and driver identity for each capture.

Earlier source inspection for `thread/inject_items` used Codex `0.166.0`
(`6ff1e1ca3b30fc8b914720681fcf5fe62e95f856`). It confirmed the idle history-only
path and the running-turn pending-input path. An RPC success confirms acceptance.
Consumption and durable recording require their own evidence.

Handwritten `types.W3cTraceContext` follows the optional trace fields in pinned
`app-server-protocol/src/rpc.rs` (outside the generated parameter/result closure)
and is emitted as top-level `trace` on `turn/start` envelopes via
`codex.WithTraceContext`.

## Server request resolution

The [request registry](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server-protocol/src/protocol/common.rs#L1971)
includes command, file, and permission approvals, user input, and the deprecated
`applyPatchApproval` and `execCommandApproval` requests. The
[`serverRequest/resolved` notification](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server-protocol/src/protocol/v2/notification.rs#L74)
carries `threadId` and `requestId`. The pinned registry defines no generic
client request to cancel a pending server request.

## Remote transport and authentication

The App Server accepts one JSON envelope per WebSocket text message and rejects
binary frames. The SDK checks server masking and canonical frame lengths
according to [RFC 6455 sections 5.1–5.2](https://www.rfc-editor.org/rfc/rfc6455#section-5.1).
The server rejects browser `Origin` headers and checks authorization at upgrade.
[WebSocket transport](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server-transport/src/transport/websocket.rs)
· [Upgrade authorization](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/websocket-auth/src/lib.rs#L288)

## Thread and history source evidence

The thread processor fills `daybreakProgramPropagationEnrolled` from the live
thread. Stored metadata has no enrollment value. The SDK accepts this field's
transition from absent or null to a boolean during a cold resume.
[Thread schema](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server-protocol/src/protocol/v2/thread.rs)
· [Loaded thread metadata](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server/src/request_processors.rs#L639)
· [Stored thread metadata](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server/src/request_processors/thread_summary.rs)

`turn/start` and `turn/steer` are distinct requests. `thread/settings/update`
returns an acknowledgement. Observe `thread/settings/updated` for native
configuration facts. Stored descendants can be queried using either
`DirectChildrenOf` or `DescendantsOf`. Warm resume can resend pending requests,
and live child auto-attach is best effort.
[Turn parameters](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server-protocol/src/protocol/v2/turn.rs)
· [Turn processor](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server/src/request_processors/turn_processor.rs)
· [Thread processor](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server/src/request_processors/thread_processor.rs)
· [Thread lifecycle](https://github.com/openai/codex/blob/58a34cdec07973026e933ce8ee6d436df11d22b9/codex-rs/app-server/src/request_processors/thread_lifecycle.rs)

## Changes since 0.172.0

The registry adds five client requests and `thread/sample/textDelta`. The
inventory marks those methods unsupported. SDK workflows correlate turns by
the native `id` in both `Turn` and `ThreadTurnsListTurn`.

All 195 selected definitions match the 0.177.3 experimental aggregate. The
stable aggregate omits `ThreadSettingsUpdateParams` and
`ThreadSettingsUpdateResponse` and differs on 14 other selected definitions.
In particular, only the experimental export includes `useSearchMcp` on
`thread/start` and `thread/resume` and `metadata` on `thread/turns/list`
entries. Both exports include `clientTurnId`, dynamic function `outputSchema`,
`promptWellbeingResults` and `imageMetadata`. These fields have named Go
bindings. See [Migrating from v0.3.0](../../README.md#migrating-from-v030).

Dynamic tool requests can advertise `supportedResultFormat`. The SDK continues
to answer with the existing `contentItems` and `success` shape. Both `0.172.0`
and `0.177.3` accept that answer in the controlled loopback scenario.

## Changes from 0.162.1 to 0.172.0

The source registry gained 19 client requests and 3 server notifications, and
removed the experimental `currentTime/read` server request. The new entries
are marked unsupported in the SDK inventory. Examples include model provider
configuration, thread read-state updates, thread search, and thread sampling.
`thread/items/list` and `turn/settings/update` now inspect experimental fields.
Check the per-method gate even when a method appears in the stable export.

The generated types retain thread item variants and expose their shared
`startedAtMs` and `completedAtMs` fields. Agent message display metadata uses
a `mode` discriminator. Image generation results and audio input URLs are
optional in the new schema. The SDK continues to send the audio URL for inline
audio, and projects image output only when a non-empty result is present.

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
