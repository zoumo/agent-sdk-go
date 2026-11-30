# Unified Agent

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

1. Create a Core with `agentcodex.New`, `agentclaude.New`, or `agentpi.New`.
   Call `Core.Start` to initialize it and get its capabilities.
2. Call `Core.Open` with an absolute `OpenOptions.Cwd`. To restore an existing
   native session, call `Core.Resume` with its saved `SessionID` and the open
   options. Use the native SDK to read saved content.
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

To import retained content, check `core.(agent.ReplayCore)` and call
`ResumeWithReplay(ctx, options)`. Close the returned `ReplaySession` even if its
replay fails. Use `ReplaySource()` before taking the stream to check the native
identity and save recovery evidence. For Codex, decode `ReplaySource().Native`
into `agentcodex.HistorySource` to obtain the initialized home and thread metadata.

Call `session.Events()` once and read with `Next(ctx)`. Retained events carry
`event.Replay` with native record evidence. Persist them in delivery order if
your application stores history. One native record can yield both a tool call
and a tool result. Wait for `agent.EventReplayCompleted` and any required
storage or publication before sending new input on the same Session. The
completion payload reports how the adapter verified the end of the selected
history. The next events are live, including any received during replay. If
`Next` fails before the marker, handle the history already read and close the
Session. Cancel `Next` to stop an in-progress replay.

Run the example from the SDK root.

```sh
go run ./agent/examples/session-replay-offline
```

[Offline example](examples/session-replay-offline) ·
[History and adapter contracts](../harness/modules/agent/design.md#恢复并读取历史)

Read your adapter’s setup and capabilities in its package documentation.
[Codex](codex/doc.go) · [Claude](claude/doc.go) · [Pi](pi/core.go)

For provider-specific behavior, see the [Codex tool event mapping](../harness/modules/agent/events.md#provider-映射) and [Claude session contract](claude/docs/session.md).

Unified Claude `Open` returns the native session ID from `claim_session` before
the first input. Local startup checks for a stable Claude CLI at version 2.1.293
or newer. [Session identity and startup contract](../harness/modules/agent/design.md#core-接口)

To append context without requesting a model response, check whether the
session implements `agent.Injector`, then call `Inject`. The receipt records
acceptance. An unsupported native version returns `agent.ErrorUnsupported`.
[Context injection contract](../harness/modules/agent/design.md#context-inject)

## Restrict local tools

Set `OpenOptions.Features.RestrictLocalTools` when you open or resume a session.
`Session.EffectiveFeatures` reports whether the adapter configured its native
restrictions. Claude sends a tool deny list. Codex disables the shell, image
viewing, and image generation features. The Codex mapping still permits
`apply_patch` where the model exposes it. Pi passes `--no-tools`.
[Mappings and limits](../harness/modules/agent/session-options.md#本地工具与追加指令)

## Additional system prompt

Set `OpenOptions.AdditionalSystemPrompt` to add text to the native system
prompt. Supply the value on each `Open` or `Resume` call that needs it.
[Additional system prompt contract](../harness/modules/agent/session-options.md#本地工具与追加指令)

## External MCP servers

Set `OpenOptions.MCPServers` to the full list of external servers for an `Open`
or `Resume` call. Declare each server as `mcp.TransportStdio` or
`mcp.TransportHTTP`. If your application combines runtime defaults with session
settings, compose the list before calling the Core. Match names case-sensitively
and replace a same-name server as a whole. Send the full list again on resume.

Use `mcp.Literal(name, value)` for explicit entries in `Env` or `Headers`. To
read a value from a file, set `ValueFrom.FileKeyRef` to an absolute path and
key. `EnvFrom` and `HeadersFrom` import all entries from a file. For paths from
other callers, pass a restricted filesystem such as `os.Root.FS()` through
`OpenOptions.MCPFiles` and use relative paths. The SDK resolves files again on each open or
resume and passes the resolved values through the native MCP configuration.

The SDK system task also runs the offline MCP example. The example checks
the declared fields for both transports.

If your application requires a fixed set of servers, isolate the native
configuration. Verify connectivity and tool availability through the native
provider after opening the session. Check provider support and configuration
precedence before adding credentials or resuming a session.
[Codex MCP options](../client/codex/README.md#thread-mcp-servers) ·
[Claude MCP options](../client/claude/README.md#external-mcp-servers) ·
[Unified MCP contract](../harness/modules/agent/session-options.md#外部-mcp-服务)
