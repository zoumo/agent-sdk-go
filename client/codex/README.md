# Codex SDK for Go

<a id="codex-sdk-go"></a>

Use `github.com/zoumo/agent-sdk-go/client/codex` to start or connect to a Codex
app-server. Import `github.com/zoumo/agent-sdk-go/client/codex/types` for native
protocol values. Go 1.26 or newer is required.

Use the [unified Codex adapter](../../agent/codex/doc.go) for the shared live
session API. For same-connection read-only native queries from a unified Core,
use `agentcodex.Core.NativeClient()`.

## Open, submit and receive

Run the offline child observation example from the repository root.

```sh
go run ./client/codex/examples/observe-subagents-offline
```

The example prints synthetic root and child events with their native IDs. To use
a real Codex app-server, install a CLI that meets the [compatibility notes](#compatibility)
and configure its account. Then follow these steps.

1. Set `Stdio.Executable` to the absolute path of the installed `codex` CLI.
2. Call `Open` to start the app-server and create a thread.
3. Call `Submit` and save the native turn ID from `submission.Response`.
4. Call `Receive` to read events. Match `TurnCompletedNotification` against your
   thread and turn IDs. Read `Turn.Status` for the native result.

Running the following program can execute model work. It prints the turn ID,
text deltas, and the turn status. If the app-server requests a decision, the
example exits and releases the Session. In an interactive application, route
the original request to your decision handler.

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	session, err := codex.Open(ctx, codex.SessionOptions{
		Stdio: &codex.StdioOptions{
			Executable: "/explicit/path/to/codex",
			Args:       []string{"app-server"},
			Initialize: types.InitializeParams{
				ClientInfo: types.ClientInfo{Name: "example", Version: "1"},
			},
		},
		Thread: types.ThreadStartParams{Ephemeral: types.Some(true)},
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Abort()) }()

	submission, err := session.Submit(ctx, codex.Input{
		Input: []types.UserInput{{Text: types.Ptr(types.TextUserInput{Text: "Say hello briefly."})}},
	})
	if err != nil {
		return err
	}
	turnID := submission.Response.Turn.ID
	fmt.Println("native turn", turnID)

	for {
		received, err := session.Receive(ctx)
		if err != nil {
			return err
		}
		if received.Request != nil {
			return fmt.Errorf("request %s requires an application decision", received.Request.Method())
		}
		if received.Event == nil {
			continue
		}
		if received.Event.DecodeError != nil {
			return received.Event.DecodeError
		}
		switch event := received.Event.Data.(type) {
		case *types.AgentMessageDeltaNotification:
			if event.ThreadID == session.ThreadID() && event.TurnID == turnID {
				fmt.Print(event.Delta)
			}
		case *types.TurnCompletedNotification:
			if event.ThreadID == session.ThreadID() && event.Turn.ID == turnID {
				fmt.Printf("\nturn %s: %s\n", turnID, event.Turn.Status)
				if event.Turn.Status != types.TurnStatusCompleted {
					return fmt.Errorf("turn %s ended with status %s", turnID, event.Turn.Status)
				}
				return nil
			}
		}
	}
}
```

`Open` initializes the connection and fixes the server's main identity before
returning. `StartResponse` retains a copy of the actual native startup model,
sandbox and unknown fields.
Each Session owns one FIFO; `Receive` selects native events, real
`IncomingRequest` values and SDK observation evidence. Concurrent
receivers compete for that same FIFO. Applications own UI/logging fan-out.
A native result does not close the Session. `Submit` uses native turn/start,
retains the actual native turn response, and never guesses start versus steer
from local Busy state. A successful response is not turn completion.

Use `IncomingRequest.Approve` / `Deny` with native `ApprovalOptions`, or `Answer`
with `types.ToolRequestUserInputResponse` keyed by original question IDs. Native
scope, execpolicy and network amendment options survive. The original
`Handle().Answer` supports explicit raw extensions; `Handle().Reject` is an RPC
error, separate from a user denial. Copies retain the same single-use authority.
Cancellation, native resolution or Session termination invalidates that authority.
No answer timeout, default deny or automatic retry is imposed by Session.

Native `types.Event` retains exact `Raw`, `Params`, unknown fields/variants and
native thread/turn/item IDs. Malformed known payloads retain bytes with a decode
error; malformed envelopes terminate interaction. Raw duplicates remain facts.
Confirmed members deliver immediately even when parent knowledge is missing.
Later parent evidence never reorders earlier facts. Unconfirmed connection
records are bounded diagnostic material in `Unattributed`, never live authority;
later membership does not replay them into the Session FIFO.

`Receive` cancellation affects only that wait. `Interrupt` requires an explicit
native `TurnID`; its acknowledgment does not prove execution stopped. `Close`
invalidates owned handles and cleans up without waiting for consumers. `Done`
reports interaction termination independently of unread events. Drain to EOF or
the stable terminal error, or explicitly `Abort` to discard abandoned backlog.

## Compatibility

The source/schema target is Codex **0.162.1** at
`092d3acd6bec3e3a14bdc7e7a2810ab628ab759d`; no supported-version range is claimed.
The [capability inventory](docs/protocol/capabilities.json) describes the supported
scope of each method. Its optional `checks` entries name test files relative to
the repository root. For the source revision and schema hashes, see
[protocol provenance](docs/protocol/README.md).

Run the [offline checks](../../docs/testing.md#run-the-offline-checks) against
the SDK revision you use. For recorded flows, the [fixed index](../../replay/data/index.json)
identifies the provider, material and verification status. Live CLI and remote
deployment results depend on the CLI version, transport and scenario exercised.
See the [opt-in CLI checks](../../docs/testing.md#opt-in-real-cli-checks).

Raw Call/types support is not workflow support. Dedicated steering/work queues,
thread deletion/rename/compact and other administration, hooks/plugins, MCP
server management/discovery, realtime, credential management and durable
recovery are not provided. Child observation does not provide a spawn
controller, complete forwarding or combined completion.

## Session model and reasoning settings

Creation uses `SessionOptions.Thread` (`types.ThreadStartParams`). Dynamic
changes use `Session.SetModel(ctx, nativeModelID)` and
`Session.SetThinking` with a native `types.ReasoningEffort` value such as `"high"`.
The connection must opt in during initialization with
`Capabilities: types.Some(types.InitializeCapabilities{ExperimentalAPI: types.Some(true)})`.
Without that opt-in, setters return `ErrUnsupportedConfiguration` with `NotSent`.
Empty model/effort selectors return `ErrInvalidInput` with `NotSent`; other native
model identifiers and effort strings go to the server for validation.

`ConfigurationReceipt` preserves the native request and empty settings response;
`NativeAccepted` reports RPC acceptance only. Observe the separate
`types.ThreadSettingsUpdatedNotification` through `Session.Receive` for native
settings facts. Neither request nor ack establishes the currently executing
model. At the pinned version, null/omitted effort both leave the override
unchanged; neither means clear. Changes target the main thread's subsequent
turns, without waiting for idle, changing children explicitly, or substituting
turn/start, steer, resume or interrupt. Submit retains its independent native
turn/start options and target.

Native refusal remains a `CallError` wrapping `RPCError`; possible dispatch
followed by cancellation, timeout or Close remains `OutcomeUnknown` and is never
retried automatically. Validation is synthetic/offline; no real configuration
effect, active-turn switch, or child inheritance is certified.

## Thread feature and tool policy

`SessionOptions.Features` and `SessionOptions.Tools` add explicit native dotted
configuration to `thread/start` or `thread/resume`. They are fixed when `Open`
creates the Session; low-level `Client.StartThread` and `Client.ResumeThread`
keep their native-only signatures.

| SDK value | Native config path |
|---|---|
| `codex.FeatureShellTool` | `features.shell_tool` |
| `codex.FeatureViewImage` | `features.view_image` |
| `codex.FeatureImageGeneration` | `features.image_generation` |
| `codex.ToolUpdatePlan` | `tools.update_plan.enabled` |
| `codex.ToolRequestUserInput` | `tools.experimental_request_user_input.enabled` |

Every map entry emits its exact `true` or `false` value. Omitted keys do not
override the native configuration, and unknown feature/tool strings pass through
for the native config layer to accept, ignore or reject:

```text
session, err := codex.Open(ctx, codex.SessionOptions{
    Thread: types.ThreadStartParams{Ephemeral: types.Some(true)},
    Features: map[codex.Feature]bool{
        codex.FeatureShellTool:       false,
        codex.FeatureViewImage:       false,
        codex.FeatureImageGeneration: false,
    },
    Tools: map[codex.Tool]bool{
        codex.ToolUpdatePlan: false,
    },
})
```

The SDK copies the caller maps and raw `Config` map instead of mutating them. If
the raw config already contains a generated path, or an ancestor or descendant
of that path, `Open` returns `ErrInvalidInput` before the thread RPC. The error
names the conflicting paths but omits configuration values.

`Tools` is not a general built-in deny list. It only covers native switches with
an `.enabled` path. Codex has no SDK mapping here for names such as `Read`,
`Write`, `Glob` or `apply_patch`, and the SDK does not expose
`features.unified_exec=false` because that value is not a reliable execution
switch.

`FeatureShellTool: false` disables command-execution tools across environments at
the native feature layer. It does not guarantee local zero execution:
`apply_patch` may still be exposed by the model catalog, and other native or
configured capabilities may remain. Use an external sandbox and permission policy
when hard isolation is required. Synthetic tests verify the emitted app-server
parameters; they do not prove that a real Codex process removed a tool.

## Thread MCP servers

`SessionOptions.MCPServers []mcp.Server` adds external MCP servers to this
Session's `thread/start.config` or `thread/resume.config`. The shared `mcp`
package is the single configuration type used here, by Claude, and by the
unified `agent` layer. It does not write the user `config.toml`, and low-level
`Client.StartThread` / `Client.ResumeThread` remain native-only. The fixed merge
and limitation contract is in the
[native Session design](../../harness/modules/client/session.md#interface-codex-会话配置).

| SDK field | Native field |
|---|---|
| `Name` | `mcp_servers.<name>` key |
| `Command` | `command` |
| `Args` | `args` |
| `Env`, `EnvFrom` | `env` |
| `Cwd` | `cwd` |
| `URL` | `url` |
| `Headers`, `HeadersFrom` | `http_headers` |
| `EnvHeaders` | `env_http_headers` |
| `BearerTokenEnvVar` | `bearer_token_env_var` |

`mcp.TransportStdio` permits `Command`, `Args`, `Env`, `EnvFrom`, and `Cwd`.
`mcp.TransportHTTP` permits `URL`, `Headers`, `HeadersFrom`, `EnvHeaders`, and
`BearerTokenEnvVar`. Use absolute paths for local file sources or supply
`SessionOptions.MCPFiles` for relative paths within a restricted filesystem.
The SDK reads the files before each start or resume RPC.
`EnvHeaders` maps header names to environment-variable names.
`BearerTokenEnvVar` is also an environment-variable name, not the secret itself.

```text
session, err := codex.Open(ctx, codex.SessionOptions{
    Thread: types.ThreadStartParams{Ephemeral: types.Some(true)},
    Features: map[codex.Feature]bool{
        codex.FeatureShellTool:       false,
        codex.FeatureViewImage:       false,
        codex.FeatureImageGeneration: false,
    },
    MCPServers: []mcp.Server{{
        Name:       "remote",
        Transport:  mcp.TransportHTTP,
        URL:        "https://example.invalid/mcp",
        EnvHeaders: map[string]string{"Authorization": "REMOTE_AUTHORIZATION"},
    }},
})
```

This combination is the best-effort remote execution profile. The feature and
ambient-configuration limits above and below still apply.

Server names must be nonempty valid UTF-8, must not contain `.`, and must be
unique. Invalid combinations, including a raw `Config` key at the same path or
an ancestor/descendant of `mcp_servers.<name>`, return `ErrInvalidInput` before
the thread RPC. Errors name paths and fields but do not include configuration
values. The SDK copies the server slices/maps and raw `Config` map; callers can
reuse or modify their inputs after `Open` returns.

Literal and file-backed values become part of the native configuration and may
be visible to process inspection or protocol diagnostics. `EnvHeaders` and
`BearerTokenEnvVar` pass references to the app-server environment instead.

Codex has no equivalent of Claude's `--strict-mcp-config`. This wrapper adds or
replaces only the servers named in `MCPServers`; it cannot remove MCP servers
loaded from user, project or managed configuration. To use only the servers
declared by the application, start Codex with an isolated `CODEX_HOME` whose
configuration contains no additional `mcp_servers`. An isolated home also needs
separately arranged authentication and any required native configuration.

MCP tool filters, OAuth interaction, timeouts, approval policy and server health
checks are not wrapped here. MCP connectivity, TLS/proxy behavior,
authentication, discovered tool names, remote permissions and the actual
operations belong to Codex and the service. Synthetic app-server tests verify
the emitted configuration only; they do not prove that a successful thread RPC
connected to an external server or exposed a particular tool.

The offline example uses a synthetic app-server and `example.invalid`; it
asserts the complete final `thread/start` params without contacting the URL or
running Codex:

```sh
go run ./client/codex/examples/remote-execution-offline
```

## Optional child detail delivery

To omit reviewed pure child text, reasoning and tool progress from `Receive`, set
`SessionOptions.ChildDetailPolicy: codex.ChildDetailSuppress` when calling `Open`.
The zero value and `codex.ChildDetailPreserve` retain default delivery. Other
values wrap `ErrInvalidInput` before process startup or RPC. The policy is fixed
per Session, including subsequent submissions and confirmed child members;
shared Client sessions select independently.

Filtering leaves native source output, parent tool results, relationships,
approvals and lifecycle facts intact. Complete items and mixed/unknown frames
remain visible, with their original bytes. It is not content redaction or a
token-cost control. The policy also applies to `Open` with explicit `Resume`
parameters. Low-level `Client.ResumeThread` is unchanged. See the exact
[method and shape contract](../../harness/modules/client/child-observation.md#child-detail-可选子详细事件交付).
`NativeIntegrationSuite/TestOptionalChildDetail/codex/F1`–`F5` validates synthetic
public API delivery and original peer bytes; real child interoperability remains
unverified.

## Query existing descendants

`Session.ListSubagents(ctx, SubagentQuery{})` reads bounded native pages of stored
descendants of the fixed main identity. Initialize with experimentalApi enabled.
Inspect returned `Pages`, `Coverage` and the error together: partial pages can
accompany a failure. Defaults select five native subAgent source kinds and only
non-archived records; archived records need a separate query. Results do not
change observation membership or prove that an Agent is running or subscribed.

Discovery walks pages with defaults of 128 pages, 10000 records and 16 MiB;
MaxPages/MaxRecords/MaxBytes override these bounds. Failed calls retain accepted
whole pages plus error/Coverage. EndReached requires explicit terminal null;
EnumerationComplete also requires starting without a cursor. Missing/repeated/empty continuation cursors fail
explicitly. No automatic retry or cache fallback runs.

## Context injection

`Session.Inject(ctx, []json.RawMessage{item})` sends raw Responses API items to
the owned main thread through `thread/inject_items`. Use this for context that
should not request a model response. The server validates the item semantics;
empty input or malformed JSON fails locally. No `turn/start`, steer or interrupt
is sent as a fallback. Native dispatch errors retain `CallError` and `RPCError`
evidence. Source/version limits and the distinction between RPC acceptance,
recording and consumption are documented in the
[protocol sources](docs/protocol/README.md#generated-material).

## Archive and unarchive

`Session.Archive(ctx)` and `Session.Unarchive(ctx)` send native
`thread/archive` and `thread/unarchive` for the Session's fixed main thread. The
methods do not accept an arbitrary thread ID. `Archive` returns the native empty
acknowledgement with unknown fields; `Unarchive` returns the restored native
`types.Thread` and unknown fields. `Unarchive` rejects a response whose restored
Thread ID differs from the fixed main thread as `ErrProtocol`.

```go
if _, err := session.Archive(ctx); err != nil { return err }

restored, err := session.Unarchive(ctx)
if err != nil { return err }
fmt.Println(restored.Thread.ID)
```

Success is native RPC acceptance, not proof that the archive state has already
changed. Observe the native `thread/archived` or `thread/unarchived` notification
through `Session.Receive`. Archiving is not deletion: the SDK does not remove the
transcript or close the Session. The native server may shut down a loaded thread
before archiving it and may also archive spawned descendant threads. Unarchive
restores stored thread state; it does not resume, attach or start execution. The
Claude package does not offer these methods because Claude Code's terminal
protocol has no native archive contract; moving local transcript files is not a
supported substitute.

## Connect to an existing remote app-server

Use the same client methods with an explicitly selected WS/WSS endpoint and a
nonempty caller-supplied bearer token. Supply the token from your application;
the SDK never discovers credentials, signs in, mints a token, or refreshes it.

```go
client, err := codex.NewRemote(ctx, codex.RemoteOptions{
    URL:         "wss://codex.example.com/",
    BearerToken: token, // supplied by your application; never put it in the URL
    Initialize: types.InitializeParams{
        ClientInfo: types.ClientInfo{Name: "my-client", Version: "0.1"},
    },
})
if err != nil { return err }
defer client.Close()

session, err := codex.Open(ctx, codex.SessionOptions{Client: client,
    Thread: types.ThreadStartParams{Ephemeral: types.Some(true)},
})
if err != nil { return err }
defer session.Close()
fmt.Println(session.ThreadID())
```

`NewRemote` validates its options before dialing, then completes `initialize` and
`initialized` before returning. Pass a deadline on `ctx` to bound startup; the
configured call timeout bounds dialing plus initialization. `Limits` has the same
finite defaults as stdio. Canceling the constructor context after success does not
close the client; call `Close()` explicitly. Each complete WebSocket text message
carries one JSON envelope, with no JSONL delimiter. The transport handles
fragmentation. JSON batches, multiple envelopes in one message, and binary messages
are unsupported; malformed or oversized messages terminate the connection explicitly.

- Authentication uses only `Authorization: Bearer <token>`. URL user information,
  query strings, and fragments are rejected. Redirects are never followed.
  Tokens must have valid bearer-token syntax; whitespace/control characters are
  rejected. No Origin header or environment-selected HTTP proxy is used.
- WSS verifies the certificate and hostname. To trust a private CA, set
  `TLSConfig: &tls.Config{RootCAs: trustedRoots}` using `crypto/tls` and a caller-built
  `*x509.CertPool`. `InsecureSkipVerify` is rejected, and TLS versions below 1.2
  are not enabled.
- Plain `ws://` is allowed for `localhost` and numeric loopback addresses.
  Before sending the bearer header, the connected TCP peer must also be loopback.
  `AllowInsecureWS: true` explicitly permits other hosts, exposing the bearer token
  and protocol traffic to the network. Prefer WSS or a secured loopback tunnel.
- `ErrRemoteTransport` reports sanitized stage/status information, without URL,
  token, response body, or peer-supplied close reason. Only safe underlying causes
  such as context cancellation and EOF are retained. Reflected bearer redaction follows the [error rules](#cancellation-and-errors).
  Successful results, events, and request payloads remain caller-sensitive data;
  the SDK is not a general logging redactor and cannot control server logs.

There is no automatic reconnect or request replay. After a lost connection,
inspect the operation's dispatch evidence, create a new initialized client, then
explicitly resume the saved native thread ID if appropriate. An unknown outcome
must be reconciled before repeating side-effecting work. Remote `Close` releases
only this connection; it never shuts down or kills the remote service.

The WSS example describes a caller-provided TLS endpoint; source inspection and
synthetic TLS tests do not certify a production TLS proxy, bearer issuer, server
configuration, or live account. See the [canonical evidence](#compatibility)
and [transport provenance](docs/protocol/README.md). To start an ephemeral thread, run
`go run ./client/codex/examples/connect-remote wss://host/path` from the repository root.
Set `CODEX_BEARER_TOKEN` if the endpoint requires a bearer token.

## Native values and raw extensions

Native `types` production code uses only the standard library. Generated
`Optional[T]` preserves omission, explicit null, false, zero and empty collections.
Unknown fields retain their JSON without float64 conversion. Representability
is not permission to submit an unsupported workflow. The server still validates
native constraints. See [generation provenance](docs/protocol/README.md).

`ApprovalPolicy` and the corresponding `ApprovalPolicy*` constants enumerate
`untrusted`, `on-request` and `never`. The scalar `AskForApproval.Value` uses this
type, while the native union still preserves `Granular` and unrecognized string
values. The former `AskForApprovalValue` names remain as deprecated aliases for
source compatibility.

An explicit `Client` remains useful for a shared native I/O resource, handshake
metadata and `Call` extensions. Supply it in `SessionOptions.Client`. Closing one
Session leaves other owners on that connection usable. A main identity has one owner. Overlapping child/ancestor observation
ranges share physical attachments; only the final observer releases them.
Typed detachment/resume operations respect ownership and uncertain-release
fences. Raw calls are outside coordinated Session guarantees and never create a
second consumer or answer registry.

The SDK does not discover executables, log in, look up credentials, reconnect or
retry. `Env=nil` inherits the parent environment; an explicit environment can
select an isolated `CODEX_HOME`. Stdio owns its chosen child; remote Close owns
only the socket. The selected native executable can read its own configuration.

## Cancellation and errors

A context timeout cancels local waiting. It does not stop server execution or send
an invented cancellation notification. `CallError` unwraps its cause and carries:

- `NotSent`: no write began; local admission, encoding, or cancellation failed.
- `OutcomeUnknown`: a write may have begun, without a matching definitive reply.
- `Responded`: the matching server error or an invalid typed result was received.

Use `errors.Is` for context/transport causes and `errors.As` for `*RPCError`.
`RPCError` retains its code, message, and raw optional data, with a remote-security
exception: a reflected bearer token is replaced in diagnostic messages, data,
and raw error JSON. Unaffected raw errors stay byte-for-byte intact; redacted JSON
replaces only affected lexical values, including reflected keys/numbers;
unaffected bytes, duplicate members, and numeric lexemes remain intact. Native error codes and RPC
correlation remain unchanged. Unsafe reflected custom error causes are scrubbed
rather than exposed through `Unwrap`; public SDK sentinel classification remains.
A server error is not proof that no side effect occurred. Nothing is retried automatically. A canceled
blocked write terminates the connection to release the writer; other pending calls
then fail with their own dispatch evidence. Late responses cannot satisfy new calls.

## Bounds and connection ownership

`DefaultLimits()` supplies per-connection resource and operation defaults. Each zero field in
`Limits` selects its default; negative values are rejected:

- Incoming and outgoing JSON payload: 8 MiB, excluding stdio newline or WS framing
- Queued outbound frames: 32; pending calls: 128
- Session owners: 32; accepted event backlog grows with memory
- Active reverse requests: 128; delivery uses the Session FIFO
- Unanswered handle lifetime: native resolution/termination only; no SDK deadline
- Request identity registry: 4096 distinct tagged ID/method/params identities per
  connection (RequestIdentities). Terminal entries are retained; exhaustion fails
  with ErrRequestOverflow rather than restoring answer permission. Different
  method/params may reuse a terminal ID. This is an SDK replay-safety boundary,
  not a claim that the native server guarantees globally unique IDs.
- Diagnostic tail: 64 KiB; all stderr content is replaced with redaction markers
- Every call, including initialization: at most 30 seconds unless configured
- A blocked write: 10 seconds
- Shutdown: 2 seconds; stdio splits this between graceful EOF and child reaping

Earlier caller deadlines win. Resource admission fails with `ErrLimit` before
sending where possible. An oversized outgoing frame is not sent; malformed or
oversized incoming frames terminate the connection with an explicit cause.
Bounded diagnostic counters record unmatched responses and notifications without
retaining diagnostic payloads. Session storage scales with unread events and frame size; a slow consumer can
exhaust available memory. This is neither durable delivery nor an OOM guarantee. SDK decoding runs on the reader,
but caller callbacks never do. Stderr is drained independently of the reader.

`Close()` is concurrent-safe and idempotent. For stdio it closes stdin, waits for
graceful exit, then kills and reaps only the owned child. For a remote client it
closes only its WebSocket connection. Both settle pending calls, Sessions,
and reverse-request handles; stdio also closes all owned pipe ends. A child exit is detected even if an inherited output pipe
remains open. It does not kill descendants, process groups, or an existing daemon.
`Done()` signals connection termination; `Err()` gives the terminal cause. A rare
OS failure to reap before the shutdown deadline returns `ErrShutdownTimeout`;
the background `Wait` still owns reaping. User-defined JSON marshal/unmarshal
implementations run in the caller and must cooperate; the SDK cannot interrupt
arbitrary Go code.

## Native resume and history queries

Resume a public Session on a shared client or an owned stdio process:

```go
session, err := codex.Open(ctx, codex.SessionOptions{
    Client: client,
    Resume: &types.ThreadResumeParams{ThreadID: savedID},
})
```

`Resume` requires a nonempty native ID and empty `Thread` start options. It
reserves ownership before dispatch and returns only after the native response
confirms the same identity. Live notifications around that response retain their
arrival order. `ResumeResponse()` returns a detached copy of the actual native
response; `StartResponse()` is absent. Saved turns do not enter `Receive`, grant
answer authority, or establish live child membership. Use `ListSubagents` to
query already saved descendants without submitting another turn.

Recovery is explicit and preserves native resume side effects. It does not
retry, create a replacement thread, or promise to recover missed events. Failed
or uncertain dispatch performs bounded detachment; failed cleanup preserves an
ownership fence. Shared clients remain open; owned processes are reaped.

`Client.ResumeThread(ctx, types.ThreadResumeParams{ThreadID: id})` explicitly
resumes a native thread. It does not create a Session or project saved history
into Session.Receive events. `Client.UnsubscribeThread` releases that native
attachment.

`Client.ListThreads`, `Client.ReadThread`, `Client.ListThreadTurns` and
`Client.ListThreadItems` query native metadata and saved content without Open or
resume. Prefer `ReadThread` with `IncludeTurns: types.Some(false)`. Each call
returns one native result; keep opaque next/backwards cursors, sort direction,
item-view selection and omitted/null/value fields. Query availability depends on
the server version/backend and stored history format. Metadata and saved items
are not original notification/delta/approval logs or atomic snapshots. Remote
queries use server storage and paths; local list may repair metadata unless
`UseStateDbOnly` selects the native DB-only path. See [query boundaries](../../harness/modules/client/history-query.md#codex-原生接口)
and the [offline example](examples/history-query-offline).

For an interactive local session, run `go run ./client/codex/examples/apiusage /path/to/codex 'your prompt'`.
The command reads command approvals and user-input answers as native JSON from standard input.

## Offline examples and validation

Run the root offline gate with Go 1.26 or newer. The offline
examples use explicit synthetic peers and code-owned protocol inputs, never an
installed agent. See the [Session contract](../../harness/modules/client/session.md) for lifecycle and resource limits.

Run from the repository root:

```sh
go run ./client/codex/examples/optional-fields-offline
go run ./client/codex/examples/history-query-offline
go run ./client/codex/examples/observe-subagents-offline
```
