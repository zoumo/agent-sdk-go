# Native Antigravity ACP protocol

The CLI identifies itself as Antigravity ACP Server and negotiates ACP protocol version 1 over stdio JSON-RPC, with one session per subprocess. The SDK negotiates optional capabilities with the peer. Older recordings remain regression inputs. Validation covers ACP v1 on macOS. [Native protocol](../../harness/modules/antigravity/native-protocol.md) · [Antigravity ACP documentation](https://antigravity.google/docs/ide/extensions/acp)

The macOS arm64 ACP v1 validation interval is Antigravity CLI `agy acp` 1.6.1 through 1.6.2. See the [support list](../../docs/agent-support.md) for the tested interval.

### Earlier releases

With a loopback model, 1.5.30 and 1.5.28 both passed ACP v1 initialization, Open and Resume, main history reads, image and audio prompts, embedded PDF and video, and the eight-cell MCP matrix. A Session created in 1.5.28 also resumed with the same ID in 1.5.30.

In 1.5.30, the CLI applies saved `allow`, `deny`, and `ask` rules before the SDK receives any permission request. A saved allow can complete the tool call directly, a saved deny yields a failed tool result without executing the action, and a saved ask exposes an interaction the caller can answer. The HTTP MCP default User-Agent is `antigravity-client/1.5.30`. The probe observed configured User-Agent headers on MCP discovery, tool listing, and tool calls. [Antigravity CLI 1.5.30 release](https://github.com/google-antigravity/antigravity-cli/releases/tag/1.5.30)

The Go binding is `github.com/ironpark/acp-go v0.9.0` under the MIT license. Its annotated tag object is `60e4a4cfc4a1fc5a15bee86b730846bfdd436c09` and points to commit `7750a1c829810660cede13153762090bb0d636e7`. The ACP v1 schema version is `1.38.0` at revision `757d4abe4a7486dd60302bbd148b746ab0c99644`. Keep binding types private to the native client implementation. [Binding release and schema versions](https://github.com/ironpark/acp-go/tree/v0.9.0) · [Schema revision](https://github.com/ironpark/acp-go/blob/v0.9.0/schema/typescript/REVISION) · [MIT license](https://github.com/ironpark/acp-go/blob/v0.9.0/LICENSE)

## Native Go client

Call `Start` with `ProcessOptions` to launch one `agy acp` process, then
call `Initialize` before sending other requests. Use a fresh client for each
`NewSession`, `ResumeSession`, or `LoadSession`. For an existing byte stream,
use `Attach`. For a transport that already delimits JSON-RPC frames, use
`Connect` with a `Transport`.

Use one `Receive` consumer to read session updates in order and handle
permission and form requests. Use `WaitSent` on an answered request to
confirm the reply write. Set `ConnectionOptions.ElicitationForm` to advertise
structured form support.

Run `Prompt` concurrently to steer an active turn. `PromptOptions.OnSent`
fires after the frame write succeeds. Once admitted, the turn belongs to the
client lifetime. Call `CancelSession` to interrupt work. Call `Close` to
shut down the connection and reap the process.

RPC responses and events carry the original JSON-RPC frame in `Raw`. The
default per-frame limit is 8 MiB. Unanswered peer requests and retained RPC
responses have separate budgets of 128 frames and 32 MiB each. The frame
count also limits outstanding calls; the byte limit separately applies to
`LoadSessionHistory`. Live events do not use these budgets. Read them
promptly to limit memory growth. After disconnect or `Close`, drain
`Receive` to release the backlog and obtain the terminal error.

## Independent configuration

`PrepareIndependentConfigHome()` creates a fresh private directory for the
child's `HOME`. It is intentionally empty: the function copies no settings,
approval state or login credentials and leaves the parent environment
unchanged. For Gemini API-key mode, supply `GEMINI_API_KEY` and any matching
`GOOGLE_GEMINI_BASE_URL` in the child environment. Do not carry credentials
from a different endpoint. Remove the returned directory with `os.RemoveAll`
after the child exits.

## Elicitation

`ToolOptions.Elicitation=false` is unsupported. With `clientCapabilities.elicitation.form` omitted, `ask_question` stays in the model's tool list. A valid call emits no `elicitation/create`. The CLI emits the question and numbered choices as an `agent_message_chunk` with text content, then replies with `stopReason: end_turn`.

The next `session/prompt` supplies the pending answer. The probe sent `1`, which the model received as `A1: 1` in the tool result. The CLI then completed the question turn. A third prompt reached the model as a new turn and returned `end_turn`. With form support declared, the same tool arguments produced one `elicitation/create`, and accepting choice `1` returned `A1: Green` to the model.

The initial `session/update` carries the following `params.update` value. The example replaces the generated call ID. The `args` and `name` fields are native extensions. In the text case, a `tool_call_update` sets `pending` on the same call ID, followed by `in_progress` and `completed` during the answer prompt.

```json
{
  "sessionUpdate": "tool_call",
  "toolCallId": "<call ID>",
  "name": "ask_question",
  "args": {"questions": [{"options": ["Green", "Red"], "question": "Choose one color"}]},
  "status": "in_progress",
  "kind": "other",
  "title": "Run ask_question",
  "rawInput": {"questions": [{"options": ["Green", "Red"], "question": "Choose one color"}]}
}
```

## Resource links

`session/prompt` accepted a `resource_link` block with MIME type `text/plain` and returned `end_turn`. The model received text in the form `Resource link: <title> (<uri>)`. The distinct `name` and `description` markers were absent from the model request. The CLI made no GET request to the test URI, and the resource body was absent from the model request. Link references are supported as text. Structured metadata preservation and automatic retrieval are unsupported for the tested block. Other MIME types are unverified. [ADR 0006](../../harness/adr/0006-structured-prompt-content.md)

## Additional workspace directories

An absolute directory supplied through `additionalDirectories` on either `session/new` or `session/resume` appeared in the model's system context. The `--add-dir` launch flag had the same effect for both operations, including resume on a fresh process with a session created without the flag.

In each of those four cases, `read_file` read the added directory without an ACP approval request. Without the directory option, the same read required `allow_once`. With `--sandbox` and an approved `run_command`, the shell read the workspace and the added directory. It could not read the unlisted sibling directory. Shell writes failed with `operation not permitted` in all tested locations, including the primary workspace. The directory option extends workspace visibility and shell read access. Shell write access is unsupported under the tested sandbox. Native file writes and other operating systems are unverified.

## Local verification

Run `mise install`, `mise run check`, and `mise run test:race` from the repository root. The offline SDK tests check the pinned Go binding's protocol version and
exercise the client against synthetic peers. Test samples under `testdata/`
were adapted from `wire.jsonl`, `wire2.jsonl`, and `ticket01-wire.jsonl`
in the Home Repo's `.scratch/antigravity-acp-probe` directory. Session and
tool call IDs, auth and model details, and command inputs were replaced
with test values.

The live CLI probes use a controlled loopback model and temporary configuration. Run `python3 -B "$PROBE_DIR/ticket01-probe.py"` with `PROBE_DIR` pointing to the Home Repo's `.scratch/antigravity-acp-probe` directory. The script uses the adjacent `probe.py` and writes `ticket01-result.json` and `ticket01-wire.jsonl`. The probe results describe the installed CLI independently of the Go client API.
