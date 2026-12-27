# Native Pi client

[Open](process.go) creates a fresh session in a new Pi process with a dedicated stdio connection. Opening with `ResumeID` starts another process and restores the specified identity. [Attach](session.go) takes ownership of two closable streams. Both wait for `get_state` to return a session ID. Use a deadline for that handshake.

`pi.Options` is native-only and does not accept `MCPServers` or `MCPFiles`. For the shared live session API, external MCP servers, and unified `ResumeWithReplay`, use the [unified Pi adapter](../../agent/pi/core.go) documented in the [Unified Agent guide](../../agent/README.md).

A Session stays bound to its handshake ID until close. The commands `new_session`, `switch_session`, `fork`, and `clone` are prohibited on a bound connection because they can change its identity. If Pi reports a conflicting ID, the handle closes, `ID()` keeps the handshake value, and further writes fail. `ForkMessages` sends only the read-only `get_fork_messages` query. [Current session operations](session_operations.go)

Read events with `Receive`. It delivers non-response records in wire order and preserves unknown fields. Each inbound JSONL record must fit within the 64 MiB reader limit. `Close` releases the streams and process while keeping received events available to drain. Use `CloseAndDiscard` to release unread events when you stop consuming them. An owned process gets stdin EOF and has two seconds to exit before the client kills it.

For a process started by `Open`, use `LocalProcess` to observe exit and release separately. Continue reading accepted events with `Receive` while waiting for release. `Attach` does not provide process evidence. [Session process contract](../../harness/modules/pi/native-protocol.md#session-进程证据)

Command IDs correlate concurrent responses. The `Prompt` disposition records whether Pi started, queued, or handled the input. `agent_end` closes one low-level run. Use `agent_settled` to observe the end of automatic work after a run starts. `Abort` returns the native command response. The event stream still carries the run outcome. A `CommandError` preserves the failure response. A `DispatchError` means the outcome is unknown after write admission, which can happen if the waiting context is canceled. Check the session before deciding whether to submit again. [Native operations](commands.go)

Set `ResumeID` to the complete native ID. The launcher checks the ID and workspace in the existing session header, passes the full filename to Pi, and verifies the ID in `get_state`. The SDK resolves the session directory from Pi settings and the child environment. Set `SessionDir` to override it with `--session-dir`, or give the exact `SessionFile`. Resume requires a persisted session file. [Native directory rules](../../harness/modules/pi/native-protocol.md#进程环境与历史目录)

`Env` inherits the parent environment by default. Use `processenv.Complete(entries)` to supply the entire child environment. Include `HOME` for native Pi startup. On Windows, use `USERPROFILE` instead and supply `SYSTEMROOT` in a complete environment. To launch a command by name, include its absolute directory in the effective `PATH`. Pi ignores relative directories in `PATH` and does not try the host `PATH` again.

## Independent configuration

`PrepareIndependentConfigHome()` creates a fresh private directory and copies
only `auth.json` and `models.json` from `PI_CODING_AGENT_DIR` or, if unset,
`~/.pi/agent`. It does not copy settings, extensions or saved sessions.
Set the child's `PI_CODING_AGENT_DIR` to the returned path and choose its
`HOME` and process environment separately. Remove the returned directory with
`os.RemoveAll` after the child exits.

## Read saved sessions

Set absolute paths for the workspace and the session directory in `HistoryScope`. Use `ListSessions` to discover IDs, `GetSessionInfo` to inspect a header, and `ReadSessionHistory` to read entries in file order. These calls read one directory without starting Pi or migrating older records. If a history page has more entries, pass its `NextOffset` to the next disk read. The live `get_entries` command uses native entry IDs as cursors. [Saved history API](history.go) · [Unified replay](../../agent/README.md#resume-with-replay)

For multiple pages of one version, call `OpenSessionHistorySnapshot` once and
read pages from the result. The snapshot validates and decodes the entire file
before the first page, retains all entries and their raw JSON, and needs no
close. Drop the snapshot when finished so its memory can be reclaimed. Each
page owns its returned data and performs no file reads or JSON decoding.

Coordinate with **every writer that can rewrite an existing file in place**.
In the [working example](history_snapshot_example_test.go), those writers take
the same exclusive lock for the entire rewrite. The caller takes the read lock
before `OpenSessionHistorySnapshot` starts looking up the session and releases
it when the call returns, before reading any page. That lock protocol only
works for writers that participate. A process that cannot exclude all
in-place rewrites should not use the snapshot API. Prefix-preserving appends
and atomic replacement with a complete file remain allowed.

The SDK cannot infer a logical version by comparing two reads of the same
length. A rewrite might restore the old bytes between observations, pause at
a valid intermediate state, or replace the file contents in place with a
longer version whose prefix alone fits that length. [Snapshot contract](../../harness/modules/pi/native-protocol.md#已保存历史分页快照)

## Explicit extensions

Set `Options.ExtensionPaths` to load extensions explicitly with `-e`.
`NoExtensions` disables automatic discovery and leaves explicit paths available.
`Session.Commands` reports the commands, prompt templates, and skills Pi
currently exposes.

Decode an extension UI event with `Event.UIRequest`. Use its original dialog
ID with `Session.RespondUI`. Pi uses a one-way response, so a successful call
confirms the complete frame write. The next native events carry the outcome.

## Protocol source

The [native protocol design](../../harness/modules/pi/native-protocol.md) defines the sources, maintenance process and compatibility scope.

The minimum supported CLI is Pi 1.10.0. The native RPC handshake checks
session identity. Callers select a compatible executable or peer. The unified
adapter's SDK Session extension also enforces a SemVer minimum of 1.10.0.
Replay uses the recorded Pi version and extension bytes.

Pi 1.10.0 was verified on macOS arm64 against controlled loopback endpoints
for native queues, concurrent prompts, unified interactions, session
environment, and MCP tool calls over stdio and Streamable HTTP.

The bindings use the MIT-licensed Pi v1.6.0 protocol at Git commit `faac585884ae2c013a6b1400f3e9e77f10b34bac`. [Pi release](https://github.com/earendil-works/pi/releases/tag/v1.6.0), [MIT license](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/LICENSE)

| Upstream file | SHA-256 |
| --- | --- |
| `packages/coding-agent/docs/rpc.md` | `54e29df00e080c962df4fbb516dc441a9ce6805287bea61d45f3c99f92078446` |
| `packages/coding-agent/docs/rpc-commands.md` | `2bf20a4e7690db5c3407948efe0b374b444df7707ff7b238e2e80c46025bb440` |
| `packages/coding-agent/docs/json.md` | `f103191816fdcf3627dfc98b89acad8a28eee737697130ddaeb2581131213543` |
| [Native RPC types](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/modes/rpc/rpc-types.ts) | `be06a1d53916e03e9274cce9e4833692b235494e4047f1f7139d7f0147daae1a` |
| [Official RpcClient](https://github.com/earendil-works/pi/blob/faac585884ae2c013a6b1400f3e9e77f10b34bac/packages/coding-agent/src/modes/rpc/rpc-client.ts) | `a34c9eb4937bf3b526128c9a2032cc3295504996a14bf204e4a17e5bb55dcf7f` |
| `packages/coding-agent/docs/session-format.md` | `4f8fc42179b332bcf71fe4c85cc95d914853ff7486d68742954a45316b512a4a` |

The tests in this package use synthetic peers.
