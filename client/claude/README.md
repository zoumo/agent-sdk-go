# Claude Agent SDK for Go

Use `github.com/zoumo/agent-sdk-go/client/claude` to start a local Claude Code CLI or query saved sessions, and `github.com/zoumo/agent-sdk-go/client/claude/types` for native protocol values (Go 1.27+).

Use the [unified Claude adapter](../../agent/claude/doc.go) for the shared live session API. Saved history remains available through native package-level queries.

## Session usage

Run the offline child observation example from the repository root:

```sh
go run ./client/claude/examples/subagents-offline
```

For live CLI examples, run `go run ./client/claude/examples/observe-turn /path/to/claude 'Say hello'` or `go run ./client/claude/examples/deny-request /path/to/claude 'List the files using Bash'`.

To use a real Claude CLI, install a stable version **2.1.341** or newer, configure its account, and set `CLIPath` and `WorkDir` to absolute paths. Running the program below may execute model work; when `decide` or `promptUser` is nil, incoming permission or `AskUserQuestion` requests exit and release the Session (pass handlers in interactive apps so each request is answered once).

```go
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/zoumo/agent-sdk-go/client/claude"
)

func main() {
	if err := run(nil, nil); err != nil {
		log.Fatal(err)
	}
}

func run(
	decide func(*claude.IncomingRequest) claude.PermissionAnswer,
	promptUser func(claude.AskUserQuestionInput) (map[string]string, error),
) (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	session, err := claude.Open(ctx, claude.SessionOptions{
		CLIPath: "/explicit/path/to/claude",
		WorkDir: "/absolute/project",
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, session.Abort()) }()

	submission, err := session.Submit(ctx, claude.Input{Text: "Explain this directory."})
	if err != nil {
		return err
	}
	fmt.Println("complete local write", submission.Written)

	for {
		received, err := session.Receive(ctx)
		if err != nil {
			return err
		}
		if received.Request != nil {
			if received.Request.Method() == "can_use_tool" && received.Request.Handle().ToolName() == "AskUserQuestion" {
				if promptUser == nil {
					return fmt.Errorf("question request %s requires user answers", received.Request.ID())
				}
				if err := answerQuestions(received.Request, promptUser); err != nil {
					return err
				}
				continue
			}
			if decide == nil {
				return fmt.Errorf("request %s requires an application decision", received.Request.ID())
			}
			answer := decide(received.Request)
			if err := received.Request.Handle().Answer(received.Request.Context(), answer); err != nil {
				return err
			}
			continue
		}
		if received.Observation != nil {
			fmt.Println(received.Observation.Reason)
		}
		if received.Event == nil {
			continue
		}
		event := received.Event
		fmt.Println(event.Type, event.ParentToolUseID)
		if event.Stream != nil {
			fmt.Print(event.Stream.Delta)
		}
		mainID, hasMain := session.SessionID()
		if !hasMain || event.SessionID != mainID || event.ParentToolUseID != nil || event.Result == nil {
			continue
		}
		if event.IsReplay != nil && *event.IsReplay {
			continue
		}
		if event.Result.IsError {
			return fmt.Errorf("Claude result %s reports an error", event.Subtype)
		}
		fmt.Println(event.Result.Result)
		return nil
	}
}

func answerQuestions(
	request *claude.IncomingRequest,
	promptUser func(claude.AskUserQuestionInput) (map[string]string, error),
) error {
	// Pure decoding does not create authority; this must be the original live request.
	var input claude.AskUserQuestionInput
	if err := json.Unmarshal(request.Handle().Input(), &input); err != nil {
		return err
	}
	fmt.Println("questions", len(input.Questions))
	answers, err := promptUser(input)
	if err != nil {
		return err
	}
	return request.Answer(request.Context(), claude.QuestionAnswers{Answers: answers})
}
```

`Submit` accepts `Text` or structured `User` content (text, image, document, `tool_result`—never both); success confirms a complete local write, and a native result (including `is_error`) does not close the Session. Each Session owns the CLI process and one FIFO (`Receive` delivers `Event`, `IncomingRequest`, and observation records; unknown envelopes stay bounded in `Unattributed`). `Close`/`Done`/`Abort` separate resource teardown from draining accepted facts, with finite per-session resource limits and no automatic reconnect or retry. [Session contract](../../harness/modules/client/session.md)

## Compatibility

This local stdio client requires a stable Claude Code CLI **>= 2.1.341** (verified via `--version` before open) and retains official TypeScript SDK **0.3.293** declarations as the historical child-relationship and saved-session profile. It covers narrow input, permission/question, MCP elicitation, model/thinking/effort, external/SDK MCP, and local-history APIs—not hook callbacks, agent-definition registration, remote CLI transports, or generic raw writes. [Protocol sources](docs/type-sources.md) · [Native protocol design](../../harness/modules/claude/native-protocol.md) · [Offline checks](../../docs/testing.md) · [NOTICE](NOTICE) · [LICENSE](LICENSE)

## Actual permission and question requests

Requests arrive on the Session FIFO as single-use `IncomingRequest` handles: `Approve(ApprovalOptions)`, `Deny(DenialOptions)`, `Answer(QuestionAnswers)` (keyed by full question text), and `Handle()` for explicit supported native responses. No default answer or SDK deadline is imposed; keep receiving while a user decides, and do not treat permission denial as an OS sandbox. The native `QuestionAnswers` write path accepts string values only (`agent/claude` joins multi-select string arrays with `", "`).

Set `SessionOptions.ReceiveElicitation` to receive standalone MCP `elicitation` controls on the same FIFO (`Elicitation()` / `ReplyElicitation` with `accept`, `decline`, or `cancel`); the unified adapter enables this automatically. [IncomingRequest contract](../../harness/modules/client/session.md#interface-真实-incomingrequest)

## Configuration, identity and tools

| Area | API / options | Notes |
| --- | --- | --- |
| Model, thinking, effort | Startup `Model`/`Thinking`/`Effort` (`--effort`); dynamic `SetModel`, `SetThinking`, `SetEffort`, `GetSettings` | `SetEffort` sends `apply_flag_settings.settings.effortLevel` after a `get_settings` preflight checking `applied.ultracode`; ack does not prove active work changed. |
| Prompt & permission mode | `AppendSystemPrompt` (`--append-system-prompt=<text>`); `PermissionMode`, `SetPermissionMode` | Modes: `default`, `acceptEdits`, `bypassPermissions`, `plan`, `dontAsk`, `auto`. |
| Session identity | `ClaimSession` (`--await-claim` + `claim_session`), `SessionID` (`--session-id`), `ResumeID` | Mutually exclusive; conflicting live non-replay init terminates the session. |
| Built-in tools | `Tools` (`--tools`, `[]string{""}` emits `--tools=`), `DisallowedTools` (`--disallowedTools`) | `--tools` controls built-ins only, not MCP tools (`EndConversation` remains unless `--tools=` with no MCP tools); pair with OS/container sandboxing for hard isolation. |

[Native input and configuration](../../harness/modules/client/session.md#interface-原生输入与配置) · [Unified session options](../../harness/modules/agent/session-options.md#本地工具与追加指令)

`claude.PrepareIndependentConfigHome()` copies allowlisted model settings and
authentication from `CLAUDE_CONFIG_DIR` (or `$HOME/.claude`) into a new private
directory. Use it as the child process's `CLAUDE_CONFIG_DIR` in an explicitly
controlled environment and `defer os.RemoveAll(dir)` after checking the error.
It does not change the parent environment or import tools, hooks, or trust
settings. For an empty configuration, create a temporary directory directly.

## Child observation

Confirmed `local_agent` `task_started`, `tool_use_id` alias, `agent_id`, and `parent_task_id` records build the child membership and parent graph (defaults `MaxNodes` 4096, `MaxDepth` 32; cycles/conflicts are rejected without revoking confirmed membership). Set `SessionOptions.ChildDetailPolicy: claude.ChildDetailSuppress` at `Open` (including `ResumeID`) to omit reviewed pure child detail while keeping mixed, unknown, tool, permission, and terminal frames intact—neither redaction nor token-cost control. [Child detail contract](../../harness/modules/client/child-observation.md#child-detail-可选子详细事件交付)

## Saved history

Use `claude.SessionQueryScope{ConfigDir, ProjectDir}` to query `ConfigDir/projects/<project-key>/<UUID>.jsonl` and its subagents tree without launching a CLI: `ListSessions`, `GetSessionInfo`, `GetSessionMessages` (main defaults: 100 metadata / 1000 messages), `ListSubagents`, and `GetSubagentMessages`. Live sessions also expose `Session.ListSubagents` using the captured open scope and tolerating append activity. Queries return detached data with `Atomic: false`—inspect `err` and `Coverage` together. [History contract](../../harness/modules/client/history-query.md) · [Child-history contract](../../harness/modules/client/history-query.md#children-claude-独立本地子历史)

## External MCP servers

`SessionOptions.MCPServers []mcp.Server` declares native stdio, HTTP, or SSE servers for one Session. See [Unified Agent external MCP](../../agent/README.md#external-mcp-servers) for the shared `mcp.Server` model, `MCPFiles`, and file-backed value rules.

- **Transports & naming**: stdio accepts `Command`, `Args`, `Env`, `EnvFrom`; HTTP and SSE accept `URL`, `Headers`, `HeadersFrom`. Names must contain no `.` and be unique across `MCPServers` and `SDKMCPServers`.
- **Initialization transport.** `Open`, `Resume`, and `OpenStreams` pass external and SDK-hosted declarations on stdin in `initialize.mcpServers`; SDK-hosted entries use `{"type":"sdk","name":...}`. `NativeArgs` never carries MCP declarations. External declarations also require `mcp_servers_applied: true`; a missing or false acknowledgment fails without retrying through argv. This acknowledgment confirms configuration, not server connectivity.
- **Historical replay.** Recorded `2.1.293` materials may contain the old argv `--mcp-config` form. Replay and acceptance tooling read that form only to reconstruct the recorded fixture; the product CLI floor stays at `2.1.341`, and no product path emits or falls back to argv MCP configuration. For caller-launched peers, use `PrepareMCP` and launch the peer with the returned `Env` and the arguments from `NativeArgs`.
- **Environment and strictness.** Explicit values support `${VAR}` and `${VAR:-default}`. The SDK passes nonempty file-backed values in the Claude process environment and uses variable references in the configuration. File-backed values cannot contain `${`. `StrictMCPConfig` adds `--strict-mcp-config` to ignore ambient settings.
- **Application SDK MCP servers (`SDKMCPServers`)**: declares `type:sdk` entries in `initialize.mcpServers`; native `mcp_message` controls arrive on `Receive` via `MCPRequest()` / `ReplyMCP(ctx, response)` (separate from `Approve`/`Deny`/permission `Answer`).
- **Remote execution profile**: combine `Tools: []string{""}`, `MCPServers`, and `StrictMCPConfig: true` (still requires OS/container sandboxing for hard isolation). [Claude external MCP contract](../../harness/modules/client/session.md#interface-claude-external-mcp)

## Message JSON and offline examples

`client/claude/types` depends on the standard library and shared `mcp` package; use its native codecs (`Raw`, `Fields`) rather than rebuilding wire JSON via `map[string]any`/`float64` so unknown blocks and large numeric literals stay intact. [Codec implementation](types/messages.go) · [Recording provenance](../../tests/simulation/README.md#fixtures-仿真录制与测试输入)

Run from the repository root (synthetic peers/storage only; Go 1.27+):

```sh
go run ./client/claude/examples/subagents-offline
go run ./client/claude/examples/session-metadata-offline
go run ./client/claude/examples/session-messages-offline
go run ./client/claude/examples/remote-execution-offline
```
