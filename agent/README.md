# Unified Agent

Read `Event.Native` while consuming the single session event stream to inspect
the original provider JSON. An event of type `session.native_event` carries the
original object on its own. Set `OpenOptions.DisableNativeEvents` to `true` on
Open or Resume to consume just the unified projection.
See the [native event contract](../harness/modules/agent/events.md#原生事件).


## Failed session opens

When Claude or Codex returns an error without a session from `Open`, `Resume`
or `ResumeWithReplay`, inspect the error before mapping it to another API.

```go
failure, ok := errors.AsType[*agent.OpenFailure](err)
released := ok && failure.Released
missing := ok && failure.RecoveryMaterialMissing
```

Only `released` confirms that this attempt has no remaining attachment or
owned child. Keep unresolved ownership pending when evidence is absent.
Check `agent.CodeOf(err)` separately. An unknown operation outcome can coexist
with confirmed cleanup and must not trigger automatic retry. Only `missing`
proves absent recovery material. `errors.Is` and `errors.As` still reach
the original causes. See the [opening contract](../harness/modules/agent/design.md#打开失败的证据).

## Launch and connect

`Config{}` and an empty `Launch` use the default executable and stdio. Move
Claude and Pi `CLIPath` or Antigravity `Command` to `Launch.Executable` and
move startup arguments and environment to `Launch.Args` and `Launch.Env`.
These adapters launch one child per session. `Dir` overrides the process working
directory, which otherwise defaults to the session directory.

Replace Codex `Config.Connection` with one of these choices. Move `Initialize`
and `Limits` onto `Config` alongside tracing and metrics.

```go
local := agentcodex.New(agentcodex.Config{})
owned := agentcodex.New(agentcodex.Config{
    Launch: &agentcodex.LaunchOptions{Listen: "unix:///tmp/codex.sock"},
})
socket := agentcodex.New(agentcodex.Config{
    Connect: agentcodex.Endpoint("unix:///run/codex/app.sock"),
})
remote := agentcodex.New(agentcodex.Config{
    Connect: &agentcodex.ConnectOptions{
        URL: "wss://app.example.org/codex", TLSConfig: &tls.Config{RootCAs: roots},
    },
})
```

`New` snapshots configuration. `Start` rejects dual sources, empty external
URLs and transport arguments such as `--listen`, `--stdio` or `--ws-auth`.
`Launch` owns the shared child. Its arguments default to `app-server`.
`Listen` selects a Unix socket or loopback WS IP and port. The SDK checks
process group ownership before the handshake using Unix peer credentials,
macOS `/usr/sbin/lsof` or Linux `/proc`. Keep wrappers in the same group.
Use a private directory for Unix sockets. Process exit terminates the Core.

`Connect` leaves the existing service running. Use an absolute Unix URI,
loopback WS such as `ws://127.0.0.1:4500`, or verified WSS. Omit user info,
query and fragment. No authorization header is sent. For explicit bearer
authentication use the [native client](../client/codex/README.md).

After the first successful `Start`, Unix and WebSocket Cores reconnect automatically
for up to 120 seconds per outage. Initial startup failure returns immediately.
During recovery, `Wait` stays pending and new opens and resumes fail immediately
with `unavailable` (`core_recovering`). A repeated `Start` only returns capabilities.
Acquire `NativeClient()` for each read-only query. The previous pointer stays
bound to the disconnected client. Check any `outcome_unknown` against server
state before retrying. The SDK never replays a pending write. See the
[Core recovery contract](../harness/modules/agent/design.md#codex-共享连接恢复).

## Session lifecycle

Unified `Core.Open` and `Core.Resume` default to `fullAccess`. For manual or
automatic review with Codex or Claude, set `PermissionPreset` to `manualReview`
or `autoReview` on each call. Pi accepts only the `fullAccess` preset.

Run each offline example from the repository root.

| Scenario | Command |
| --- | --- |
| [Open, answer a permission request, close and resume](examples/session-lifecycle-offline/main.go) | `go run ./agent/examples/session-lifecycle-offline` |
| [Change the model and effort](examples/session-config-offline/main.go) | `go run ./agent/examples/session-config-offline` |
| [Validate MCP servers for open and resume](examples/mcp-servers-offline/main.go) | `go run ./agent/examples/mcp-servers-offline` |
| [Trace a single prompt](examples/prompt-trace-offline/main.go) | `go run ./agent/examples/prompt-trace-offline` |
| [Resume and replay retained history](examples/session-replay-offline/main.go) | `go run ./agent/examples/session-replay-offline` |

1. Create a Core with `agentcodex.New`, `agentclaude.New`, or `agentpi.New`.
   Call `Core.Start` to initialize it and get its capabilities.
2. Call `Core.Open` with an absolute `OpenOptions.Cwd`. To restore an existing
   native session, call `Core.Resume` with its saved `SessionID` and the open
   options. Codex checks the saved thread and automatically unarchives it
   before explicit resume, including replay. Automatic reconnection never
   unarchives a thread. Use the native SDK to read saved content independently.
3. Call `Session.Events` once. Assign one consumer to read the event stream
   with `Next` and distribute events to the rest of your application.
4. Call `Session.StartOrSteer` to submit input. Check the receipt before
   correlating events with the submission. If the result is `InputNotApplied`,
   your application still owns the input and controls any retry. To trace a single
   submission, pass its carrier through the call context.
5. When an `InteractionRequestedPayload` arrives, show the request to your user
   or apply your application's policy. Send the resulting answer to
   `Session.Answer` with the original `Interaction` reference. For a permission
   answer, use the `OptionID` of the selected option. The offline example uses
   `allow-once` for its synthetic request.
6. Consume events until your application has the result it needs. Session state
   such as `idle` describes the session. Use the input receipt and the relevant
   events for submission-specific evidence.
7. Call `Session.Close` to release each session, then call `Core.Stop`.
   `Core.Stop` rejects the call while a session is open or an open or resume
   operation is in progress.

Use `Session.Wait(ctx)` in place of `Session.Done()` and `Session.Err()`.
`Core.Wait(ctx)` observes the Core independently. Concurrent and repeated waits
return the same terminal cause, or nil on normal shutdown. Canceling the context
ends only that wait. A completed wait leaves accepted events available to the
stream reader. Use `LocalProcess.WaitExit` and `WaitRelease` for process evidence.

Accepted live events, including live events waiting behind explicit replay,
use a per-session in-memory FIFO with no SDK backlog limit. Keep reading
promptly, move expensive work out of the read loop, and monitor memory and
consumer lag. When stopping consumption, close the session and drain the
claimed stream or use `agent.DiscardableEventStream` when available.
Protocol frame sizes, identity checks, and history limits are separate.
[Queue decision and provider boundaries](../harness/adr/0015-unbounded-live-event-fifo.md)

An unexpected local Codex server exit ends its Core and attached sessions.
Claude, Pi and Antigravity sessions own separate connections. A child exit ends
only the affected session, and the Core stays available until stopped.

## Resume with replay

To import retained content on an attached session, check `core.(agent.ReplayCore)`
and call `ResumeWithReplay(ctx, options)`. Close the returned `ReplaySession`
even if replay fails. Inspect `ReplaySource()` before taking the stream to check
the native identity and save recovery evidence:

- **Codex**: decode `ReplaySource().Native` into `agentcodex.HistorySource` for
  the initialized home and thread metadata.
- **Claude**: decode `ReplaySource().Native` into `agentclaude.HistorySource`
  (`ID` and `Cwd` for saving recovery evidence).
  [Main-chain replay contract](../harness/modules/claude/design.md#恢复并读取保留的主链)
- **Pi**: pass the complete saved session ID and absolute workspace; replays the
  active branch reported by `get_entries`.
  [Pi replay contract](../harness/modules/pi/native-protocol.md#附着历史读取) ·
  [Controlled RPC fixture](pi/tests/componentintegration/history_test.go)

Call `session.Events()` once and read with `Next(ctx)`. Retained events carry
`event.Replay` with native record evidence. Persist them in delivery order if
your application stores history. One native record can yield both a tool call
and a tool result. Wait for `agent.EventReplayCompleted` and any required
storage or publication before sending new input on the same Session. The
completion payload reports how the adapter verified the end of the selected
history. Subsequent events are live, including any received during replay. If
`Next` fails before the marker, handle the history already read and close the
Session. Cancel `Next` to stop an in-progress replay.

Run `mise run sdk:test:component-integration` to verify controlled Claude and Pi
peers against saved JSONL histories (including compaction, file identity,
pagination drift, and consumption failure).
[Offline example](examples/session-replay-offline) ·
[History and adapter contracts](../harness/modules/agent/design.md#恢复并读取历史)

## Adapter notes

Read each adapter's setup and capabilities in its package documentation:
[Codex](codex/doc.go) · [Claude](claude/doc.go) · [Pi](pi/core.go).

- **Claude identity and resume**: unified `Open` returns the native session ID
  from `claim_session` before the first input and requires a stable Claude CLI
  at version `2.1.341` or newer. When constructing `agentclaude.Core`, provide
  an absolute `ConfigDir` and ensure the native CLI uses the same config tree;
  pass the saved Session ID and an absolute `Cwd` to `Core.Resume`. On resume
  failure, triage across the four stages—version check, preflight, read-only
  `get_status` probe, and pre-return transcript file identity recheck—inspecting
  error categories while avoiding logging account or config details from native
  status responses.
  [Session identity and startup](../harness/modules/agent/design.md#core-接口) ·
  [Claude identity verification](../harness/modules/claude/design.md#身份确认) ·
  [Resume failure triage](../harness/modules/claude/design.md#恢复身份验收) ·
  [Native history queries](../harness/modules/client/history-query.md)
- **Tool event mapping**: tool calls preserve each provider's native tool name;
  group by action category or MCP server using event `kind` and `provider`.
  [Provider tool event mapping](../harness/modules/agent/events.md#provider-映射)
- **Context injection**: to append context without requesting a model response,
  check whether the session implements `agent.Injector`, then call `Inject`. The
  receipt records acceptance, and an unsupported native version returns
  `agent.ErrorUnsupported`.
  [Context injection contract](../harness/modules/agent/design.md#context-inject)

## Built-in tools

Set `OpenOptions.Tools.RestrictLocal` when you open or resume a session.
`Session.EffectiveTools` reports whether the adapter configured its native
restrictions. Claude sends a tool deny list. Codex disables the shell, image
viewing, and image generation features (still permitting `apply_patch` where the
model exposes it). Pi passes `--no-tools`.

`OpenOptions.Tools.Elicitation` requests the built-in elicitation (question)
tool. Leaving it nil requests the tool enabled; an adapter may degrade that
request and report the result in `EffectiveTools.Elicitation`. Explicit false
must keep the tool disabled. Pi mounts its synthetic question extension only
when the field is explicitly true.
[Mappings and limits](../harness/modules/agent/session-options.md#本地工具与追加指令)

Set `OpenOptions.Tools.DisableSubagents` to `true` to request that the provider
disable native subagent spawning for this attachment. Set it again when calling
`Resume` or a supported `ResumeWithReplay`. Leaving it false keeps the adapter's
normal behavior. The option does not stop existing subagents, filter history,
or restrict application-hosted tools, MCP tools, or shell commands.

Claude denies the `Agent`, `Task`, and `Workflow` tools. Skills and slash commands
remain available. A skill with `context: fork` can still start a subagent.
Codex submits both feature overrides.
When resuming an already loaded thread, Codex may accept the request but keep
the old settings. A successful attachment does not prove that spawning is
disabled, and `EffectiveTools` does not report this option. Adapters without a
native mapping return `agent.ErrorUnsupported` with reason
`agent.ErrorReasonDisableSubagentsUnsupported`.
[Provider mappings and limits](../harness/modules/agent/session-options.md#关闭原生子-agent-派生)

Pi and Antigravity reject `true` before starting a native session. The same
applies to Pi's `ResumeWithReplay`. With the default `false`, Pi still loads its
configured extensions, and Antigravity keeps its native settings.

If your application requires spawning to be disabled, propagate the error.
Keep the same requirement when you resume by passing the open options again.

```go
opts := agent.OpenOptions{
	Cwd:   cwd,
	Tools: agent.ToolOptions{DisableSubagents: true},
}
session, err := core.Resume(ctx, agent.ResumeOptions{
	SessionID:   savedID,
	OpenOptions: opts,
})
```

## Application-hosted tools

Set `OpenOptions.DynamicTools` to register Go handlers for one session. Each
entry supplies a name, description, JSON object schema, and handler. Check
`Capabilities.Supports(agent.CapabilityToolDynamicTools)` for support.

Claude uses a session-local SDK MCP server. Codex uses an app-server namespace
and enables `experimentalApi` by default. If you disable `experimentalApi`,
Codex rejects a non-empty tool list before it creates or resumes the thread.
Resend the original Codex definitions and bind handlers again when you resume.
Open a new Codex thread to change the definitions.

Keep handlers responsive to the native request context and enforce business
authorization in the handler. Return text for the model. On failure, return a
model-safe explanation along with the Go error.

For Pi, register options under `OpenOptions.MCPServers`. Antigravity CLI uses
ACP session `mcpServers`. [DynamicTools contract and provider mappings](../harness/modules/agent/session-options.md#会话级-dynamictools)

## Additional system prompt

Set `OpenOptions.AdditionalSystemPrompt` to add text to the native system
prompt. Supply the value on each `Open` or `Resume` call that needs it.
[Additional system prompt contract](../harness/modules/agent/session-options.md#本地工具与追加指令)

## External MCP servers

The shared `mcp` package (`mcp.Server`) is the single external MCP configuration
model used across the unified `agent` layer, `client/codex`, and `client/claude`.
(`client/pi.Options` is native-only and does not accept `MCPServers` or
`MCPFiles`; for Pi, external MCP handling lives in the unified `agent/pi`
adapter.)

Set `OpenOptions.MCPServers` to the full list of external servers for each
`Open` or `Resume` call. Declare each server as `mcp.TransportStdio` or
`mcp.TransportHTTP` (`client/claude` also accepts native `mcp.TransportSSE`). If
your application combines runtime defaults with session settings, compose the
list before calling the Core, match names case-sensitively, replace a same-name
server as a whole, and send the full list again on resume.

Use `mcp.Literal(name, value)` for explicit entries in `Env` or `Headers`. To
read a value from a file, set `ValueFrom.FileKeyRef` to an absolute path and
key, or use `EnvFrom` / `HeadersFrom` to import all entries from a file. For
paths from untrusted callers, pass a restricted filesystem such as
`os.Root.FS()` through `OpenOptions.MCPFiles` and use relative paths. The SDK
re-reads files on every open or resume and passes the resolved values through
the native MCP configuration.

Opening a session does not prove MCP connectivity, authentication, or tool
discovery. If your application requires a fixed set of servers, isolate the
native configuration and verify connectivity and tool availability through the
native provider after opening. Run `go run ./agent/examples/mcp-servers-offline`
(also run by the SDK system task) to validate declared fields for both
transports.

Provider-specific mapping and precedence rules:

- **Codex**: see [Codex MCP options](../client/codex/README.md#thread-mcp-servers).
- **Claude**: see [Claude MCP options](../client/claude/README.md#external-mcp-servers).
- **Pi (`agent/pi`)**: Session MCP configuration requires the
  [SDK Session extension](../harness/modules/pi/native-protocol.md#扩展加载).
  The adapter registers stdio and Streamable HTTP servers with direct tool
  exposure. HTTP authentication accepts literal headers, file-backed values, or
  environment variables available to the Pi process. Pi also reads its user MCP
  file and trusted project MCP file; a
  server from either file takes precedence over a same-name registration. Pi
  treats hyphens (`-`) and underscores (`_`) as equivalent in server names, and
  the adapter rejects duplicate registrations under this rule. If a discovered
  extension replaces the built-in MCP connector (for example by registering
  `/mcp`), Pi needs a loaded extension that handles registered MCP servers.
  When Pi reports that no extension connects the SDK registrations, opening
  or resuming fails with `pi_mcp_registration_unavailable`. `Open` and
  `Resume` confirm extension initialization only—Pi connects MCP servers in the
  background, so verify readiness with Pi's MCP connection status or a
  successful tool result.
  [Pi MCP configuration](https://github.com/earendil-works/pi/blob/main/packages/coding-agent/docs/mcp.md)

[Unified MCP contract](../harness/modules/agent/session-options.md#外部-mcp-服务)
