# Codex SDK for Go

<a id="codex-sdk-go"></a>

Use `github.com/zoumo/agent-sdk-go/client/codex` to start or connect to a Codex app-server, and `github.com/zoumo/agent-sdk-go/client/codex/types` for native protocol values (Go 1.27+).

Use the [unified Codex adapter](../../agent/codex/doc.go) for the shared live session API, or `agentcodex.Core.NativeClient()` for same-connection read-only native queries from a unified Core.

`NewStdio`, `NewUnix`, and `NewWebSocket` enable `experimentalApi` in the
connection handshake by default. To disable it, set
`Initialize.Capabilities` with `ExperimentalAPI: types.Some(false)`.
[Native initialization contract](../../harness/modules/codex/native-protocol.md#初始化实验-api)

## Open, submit and receive

Run the offline child observation example from the repository root:

```sh
go run ./client/codex/examples/observe-subagents-offline
```

To use a real Codex app-server, install a CLI meeting the [compatibility notes](#compatibility), configure its account, and set `Stdio.Executable` to the absolute `codex` path. Call `Open` to start the app-server and thread, `Submit` to start a turn, and `Receive` to read events, incoming requests, and observations until `TurnCompletedNotification` matches your thread and turn IDs. Running the program below can execute model work; if the app-server requests a decision, it exits and releases the Session (route `received.Request` to your decision handler in interactive apps).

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

`Open` fixes the server's main identity (`StartResponse` retains the native startup payload). Each Session owns one FIFO: `Receive` delivers native events (preserving `Raw` and unknown fields), single-use `IncomingRequest` handles (`Approve`/`Deny` with `ApprovalOptions`, `Answer` with `types.ToolRequestUserInputResponse`, or raw `Handle().Answer`/`Reject`), and observations; unconfirmed connection records stay bounded in `Unattributed`. `Submit` calls native `turn/start` without guessing steer, `Interrupt` requires an explicit `TurnID`, and `Close`/`Done`/`Abort` separate interaction teardown from draining unread events. [Session contract](../../harness/modules/client/session.md)

## Compatibility

The minimum supported Codex CLI and app-server version is **0.179.0**. For remote connections, check the server identity returned by `Client.ServerInfo()`. Startup uses native initialization and capability negotiation.

The source/schema target is Codex **0.177.3** at `58a34cdec07973026e933ce8ee6d436df11d22b9`. Compatibility is documented per method and workflow. [Capability inventory](docs/protocol/capabilities.json) · [Protocol provenance](docs/protocol/README.md) · [Native protocol design](../../harness/modules/codex/native-protocol.md)

Raw `Call`/types support is not workflow support: steering/work queues, thread administration (delete/rename/compact), hooks/plugins, MCP server discovery or management, realtime, credential management, and durable recovery are out of scope. Run the [offline checks](../../docs/testing.md#run-the-offline-checks) for your SDK revision; see the [fixed recording index](../../replay/data/index.json) and [opt-in CLI checks](../../docs/testing.md#opt-in-real-cli-checks) for live evidence boundaries.

### Migrating from v0.3.0

`Client.ListThreadTurns` now returns `ThreadTurnsListResponse.Data` as
`[]types.ThreadTurnsListTurn`. Assigning it to `[]types.Turn` or passing an
entry to a function taking `types.Turn` will fail to compile. Change page
consumers to accept the new type. Ordinary turn notifications and
`Thread.Turns` still use `types.Turn`. Use `ID` to correlate both shapes.
`ClientTurnID` is optional and can differ from the server's ID.

```go
func printPage(page types.ThreadTurnsListResponse) {
	for _, entry := range page.Data {
		fmt.Println(entry.ID, entry.ClientTurnID.ValueOr(""))
		if facts, ok := entry.Metadata.Get(); ok {
			fmt.Println(len(facts.Data), facts.NextCursor.ValueOr(""))
		}
	}
}
```

Remove the following wire keys from `UnknownFields` on the indicated objects.
Encoding a known key there fails with `UnknownFields duplicates known member`
even when the named field is unset. Continue forwarding other extensions in
`UnknownFields` and unrecognized union variants in `Unknown`.

| Wire key | Go field | Value inside `types.Optional` |
| --- | --- | --- |
| `clientTurnId` | `Turn.ClientTurnID`, `ThreadTurnsListTurn.ClientTurnID` | `string` |
| `metadata` | `ThreadTurnsListTurn.Metadata` | `types.ThreadTurnMetadataPage` |
| `useSearchMcp` | `ThreadStartParams.UseSearchMCP`, `ThreadResumeParams.UseSearchMCP` | `bool` |
| `outputSchema` | `FunctionDynamicToolSpec.OutputSchema`, `FunctionDynamicToolNamespaceTool.OutputSchema` | `json.RawMessage` |
| `promptWellbeingResults` | `AgentMessageModeration.PromptWellbeingResults` | `[]types.PromptWellbeingResult` |
| `imageMetadata` | `ImageGenerationThreadItem.ImageMetadata` | `map[string]json.RawMessage` |

Leave a field unset to omit it. Use `types.Some` for a value and `types.Null`
for explicit null. `ImageMetadata` accepts an object or omission only.
Dynamic function output schemas accept any JSON value. Keep large integers
in raw JSON to preserve their digits.

```go
func startParams() types.ThreadStartParams {
	tool := types.FunctionDynamicToolSpec{
		Name: "lookup", Description: "Look up a record",
		InputSchema:  json.RawMessage(`{"type":"object"}`),
		OutputSchema: types.Some(json.RawMessage(`{"const":9007199254740993}`)),
	}
	return types.ThreadStartParams{
		UseSearchMCP: types.Some(false),
		DynamicTools: types.Some([]types.DynamicToolSpec{{Function: &tool}}),
	}
}

func resumeParams(threadID string) types.ThreadResumeParams {
	return types.ThreadResumeParams{ThreadID: threadID, UseSearchMCP: types.Null[bool]()}
}
```

In 0.177.3, `metadata` and `useSearchMcp` appear only in the experimental
export. The SDK defaults `capabilities.experimentalApi` to true and respects
explicit false. Check the target server's capabilities before using these
fields. The schema pin, recorded CLI versions and live checks describe
separate evidence for each method and transport.

## Configuration, features and tools

Creation uses `SessionOptions.Thread` (`types.ThreadStartParams`). Dynamic `Session.SetModel` and `Session.SetThinking` require `InitializeCapabilities{ExperimentalAPI: types.Some(true)}`; `ConfigurationReceipt` reports RPC acceptance only—observe `types.ThreadSettingsUpdatedNotification` for native settings facts.

`SessionOptions.Features` and `SessionOptions.Tools` emit dotted config entries at `Open` (low-level `Client.StartThread`/`ResumeThread` remain native-only):

| SDK value | Native config path |
| --- | --- |
| `codex.FeatureShellTool` | `features.shell_tool` |
| `codex.FeatureViewImage` | `features.view_image` |
| `codex.FeatureImageGeneration` | `features.image_generation` |
| `codex.ToolUpdatePlan` | `tools.update_plan.enabled` |
| `codex.ToolRequestUserInput` | `tools.experimental_request_user_input.enabled` |

Conflicts with raw `Config` paths fail with `ErrInvalidInput` before RPC. `Tools` covers only `.enabled` switches, and `FeatureShellTool: false` does not remove model-catalog tools such as `apply_patch`; use an external sandbox and permission policy for hard isolation. [Codex session config](../../harness/modules/client/session.md#interface-codex-会话配置)

## Thread MCP servers

`SessionOptions.MCPServers []mcp.Server` injects external servers into `thread/start.config` or `thread/resume.config` without modifying `config.toml`. See [Unified Agent external MCP](../../agent/README.md#external-mcp-servers) for the shared `mcp.Server` model, `MCPFiles`, and file-backed value rules.

| SDK field | Native field |
| --- | --- |
| `Name` | `mcp_servers.<name>` key |
| `Command`, `Args`, `Cwd` | `command`, `args`, `cwd` |
| `Env`, `EnvFrom` | `env` |
| `URL` | `url` |
| `Headers`, `HeadersFrom` | `http_headers` |
| `EnvHeaders` | `env_http_headers` |
| `BearerTokenEnvVar` | `bearer_token_env_var` |

`EnvHeaders` and `BearerTokenEnvVar` pass environment-variable references rather than embedding secrets in thread config. Server names must not contain `.` and cannot conflict with raw `Config` paths (`ErrInvalidInput`). Codex has no `--strict-mcp-config` equivalent: `MCPServers` only adds or replaces named entries—isolate `CODEX_HOME` (with separate auth) when you need a fixed server set. [Codex session config](../../harness/modules/client/session.md#interface-codex-会话配置) · [Remote execution example](examples/remote-execution-offline)

`NewStdio` starts SDK-owned app-server invocations with
`--enable mcp_2026_07_28`, so external stdio and Streamable HTTP MCP servers
are contacted with the `2026-07-28` protocol first. It appends the flag after
the caller's arguments without changing `config.toml`. If the caller already
selects the feature with `--enable`, `--disable`, `-c`, or `--config`, that
explicit native choice is preserved. `NewUnix`, `NewWebSocket`, and a
caller-provided `Client` do not own the app-server process; their process owner
must enable the feature.

## Child observation, context injection and archive

- **Optional child detail**: set `SessionOptions.ChildDetailPolicy: codex.ChildDetailSuppress` at `Open` (including `Resume`) to omit reviewed pure child text, reasoning, and tool progress while keeping parent tool results, relationships, approvals, and lifecycle facts intact (neither redaction nor token-cost control). [Child detail contract](../../harness/modules/client/child-observation.md#child-detail-可选子详细事件交付)
- **Query existing descendants**: `Session.ListSubagents(ctx, SubagentQuery{})` reads bounded pages of stored descendants (requires `ExperimentalAPI`; defaults 128 pages / 10,000 records / 16 MiB). Inspect `Pages`, `Coverage`, and `err` together.
- **Context injection**: `Session.Inject(ctx, []json.RawMessage{item})` sends raw Responses API items to the owned main thread via `thread/inject_items` without starting a turn. [Protocol sources](docs/protocol/README.md#generated-material)
- **Thread name**: `Session.SetName(ctx, name)` sends `thread/name/set` for the attached main thread. Success confirms RPC acceptance, not the observed name. Inspect `CallError` for dispatch evidence and `RPCError` for a native rejection. [Title contract](../../harness/modules/agent/design.md#设置原生标题)
- **Archive and unarchive**: Use `Client.IsThreadArchived(ctx, id)` and `Client.SetThreadArchived(ctx, id, archived)` for stored main threads without attaching. The setter returns `false, nil` when the requested state already holds. `Session.Archive(ctx)` and `Session.Unarchive(ctx)` act on the Session's fixed main thread. Success confirms RPC acceptance only (observe `thread/archived` / `thread/unarchived`); archiving is not transcript deletion, and unarchive restores stored state without resuming execution. [Archive contract](../../harness/modules/client/session.md#归档与恢复)

## Connect to an existing app-server

Use `codex.NewUnix(ctx, codex.UnixOptions{Path: socketPath, Initialize: initParams})` with the absolute path of an existing Unix socket. The SDK upgrades to WebSocket at `/` over that socket without sending a bearer token. The server owns the listener and socket file. To start an ephemeral thread, run `go run ./client/codex/examples/connect-remote /absolute/path/to/app.sock`.

Use `codex.NewWebSocket(ctx, codex.WebSocketOptions{URL, BearerToken, Initialize})` with an explicit WS/WSS endpoint and optional caller-supplied bearer token, then pass `Client` to `codex.Open`. An empty token omits the Authorization header. Explicit authentication uses `Authorization: Bearer <token>` only (URL userinfo, query strings, fragments, redirects, and ambient HTTP proxies are rejected). WSS verifies certificates and hostnames (`TLSConfig` for private CAs; `InsecureSkipVerify` is rejected; TLS >= 1.2); plain `ws://` is restricted to loopback unless `AllowInsecureWS: true`.

For a network endpoint, set `CODEX_BEARER_TOKEN` and run `go run ./client/codex/examples/connect-remote wss://host/path`.

Both constructors complete `initialize` and `initialized` before returning. Each WebSocket text message carries one JSON envelope. The native client never reconnects or replays requests. `Close` releases only the connection. `ErrRemoteTransport` sanitizes transport diagnostics. [Transport provenance](docs/protocol/README.md#remote-transport-and-authentication)

## Native values, errors and limits

`client/codex/types` depends only on the Go standard library; generated `Optional[T]` preserves omission, null, zero, empty values, and unknown fields. `ApprovalPolicy` (`untrusted`, `on-request`, `never`) replaces deprecated `AskForApprovalValue` aliases. A shared `Client` (`SessionOptions.Client`) backs multiple independent `Session` owners. The zero `StdioOptions.Env` inherits the parent environment. Set `CODEX_HOME` in `Env` to select a different home.

`codex.PrepareIndependentConfigHome()` creates a private `CODEX_HOME` using
allowlisted model settings, the selected model provider, its catalog, and
file-based authentication from the current `CODEX_HOME` or `~/.codex`. It
does not import workspace trust, approvals, integrations or session state.
Set the returned path in the child environment, supply only credentials
matching its endpoint (including any variables named by `env_key` and
`env_http_headers`), and `defer os.RemoveAll(home)` after a successful call.
For a blank configuration, create an empty directory instead.

Context cancellation cancels only local waiting and never retries automatically. `CallError` reports `NotSent`, `OutcomeUnknown`, or `Responded` with `*RPCError`, which preserves the server's original error. `DefaultLimits()` bounds per-connection resources (8 MiB frames, 32 outbound frames, 128 pending calls/active requests, 32 owners, 4096 request identities, 64 KiB redacted stderr tail, 30s call / 10s write / 2s shutdown). [Error semantics](../../harness/modules/client/session.md#interface-错误语义) · [Event delivery and limits](../../harness/modules/client/session.md#delivery-event-delivery)

### Rotate a shared connection before it runs out of request identities

Read `Client.Diagnostics()` and subtract `RequestIdentitiesUsed` from `RequestIdentitiesLimit`. The used count includes requests that have already been answered or resolved. Exact replays use no additional capacity. If you try to answer a replay of an answered request, the handle returns `ErrRequestAnswered`. Once the count reaches the limit, the next distinct request closes the connection and its sessions with `ErrRequestOverflow`.

When the remaining capacity reaches a threshold you choose, create a fresh `Client` and pass it to `codex.Open` for new sessions. Leave room for bursts and for requests from sessions still on the old connection. Those sessions and their answer handles stay on that connection. Close the old client after its sessions finish and are closed. With the unified adapter, read diagnostics through `Core.NativeClient()`, start a separate Core for new sessions, and stop the old Core after its sessions finish and are closed.

## Native resume and history queries

Resume a Session with `codex.Open(ctx, codex.SessionOptions{Client: client, Resume: &types.ThreadResumeParams{ThreadID: savedID}})`. `ResumeResponse()` retains the native response; saved turns do not enter `Receive` or grant answer authority. Low-level `Client.ResumeThread` and `Client.UnsubscribeThread` remain available.

`Client.ListThreads`, `Client.ReadThread` (prefer `IncludeTurns: types.Some(false)`), `Client.ListThreadTurns`, and `Client.ListThreadItems` read saved metadata and items without opening or resuming a Session. [Query boundaries](../../harness/modules/client/history-query.md#codex-原生接口) · [Offline history example](examples/history-query-offline)

For an interactive local session, run `go run ./client/codex/examples/apiusage /path/to/codex 'your prompt'`.

## Offline examples

Run from the repository root (synthetic peers only; Go 1.27+):

```sh
go run ./client/codex/examples/optional-fields-offline
go run ./client/codex/examples/history-query-offline
go run ./client/codex/examples/observe-subagents-offline
go run ./client/codex/examples/remote-execution-offline
```
