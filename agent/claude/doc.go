// Package agentclaude adapts the native Claude Session to the adapter-neutral
// live agent contract.
//
// Core Start only makes the Core lifecycle ready; each Session owns its
// native Claude CLI process. Open uses --await-claim and claim_session to bind
// the working directory and obtain the native session ID before returning,
// without waiting for system/init or sending user input. Later main-session
// messages must match it; every live, non-replay init must identify the
// requested working directory. Repeated matching init refreshes metadata
// without resetting delivery, relationship or permission authority.
// Identity conflicts terminate the session. Resume first confirms the reviewed
// CLI version and the requested saved transcript in the selected storage root,
// then confirms the live identity with a read-only get_status probe and rechecks
// the same transcript file. Launch and history use the effective child
// environment's CLAUDE_CONFIG_DIR or default HOME/.claude. Caller hooks remain
// unchanged; later init must match.
// ResumeWithReplay delivers the retained main transcript and a completion event
// before live events on the same stream. Wait for completion before submitting
// input on the returned Session.
// Session launches enable the CLI's SDK session-state notifications unless the
// effective process environment already selects that variable.
//
// The adapter maps Claude user and assistant text and thinking, message and
// content-block deltas, tool calls and results, session state, usage, available
// commands, native errors, permission requests, AskUserQuestion forms, and MCP elicitations. A
// text-only user content array becomes one UserMessage content array, and a
// tool-result-only array emits tool results. Although the native message type
// permits text and tool_result in one user content array, observed Claude output
// does not produce that mixed shape. The adapter rejects it with a
// user_message_mixed_content_unsupported gap and emits no partial events. A
// valid tool result containing non-text blocks emits
// session.native_event with reason unsupported. Malformed user text and tool result blocks
// emit session.error. Identical completed blocks are suppressed within their
// active response. Response-scoped block state is released when the
// next response starts. An aborted assistant frame is reported rather than
// presented as complete content.
// Message and tool associations remain in payloads. Native coordinates stay in
// Meta. MCP elicitations accept form and URL answers. Tools.Elicitation controls
// the AskUserQuestion tool independently.
//
// Tool calls and results preserve the exact native tool_use.name, including the
// complete mcp__... name. Their Claude-specific Provider and Kind mappings,
// result-copy rule and status projection are defined in
// harness/modules/agent/events.md#工具身份provider-与-kind. Tool chunks remain {toolCallId, content}.
//
// StartOrSteer accepts ordered text, image, and supported document blocks.
// See harness/adr/0006-structured-prompt-content.md for the resource and link mappings.
// StartOrSteer writes with
// priority="next" and shouldQuery=true and reports only best-effort local write
// success. Internally it retains the submission as a possible interaction and
// interrupt target until native idle; that candidate does not claim the input
// was scheduled. Native state observations establish active work. System
// prompts cannot be replaced or changed after startup. A nonempty unified
// AdditionalSystemPrompt maps to native AppendSystemPrompt and exactly one
// --append-system-prompt=<text> argv element; empty omits it, and Resume requires
// the value supplied for that call. The complete field contract is defined in
// harness/modules/agent/session-options.md#本地工具与追加指令. Additional
// directories, URL interactions, multi-block input, and native frames or answer
// extensions without an exact mapping are not advertised. TodoWrite, TaskCreate,
// and TaskUpdate remain ordinary tool calls with their native input; they do not
// also produce an adapter-neutral plan event. AskUserQuestion accepts string
// answers and, for multi-select questions, string arrays. Multi-select arrays
// are joined with ", " before the native write; native array answers are not
// supported.
// Open and Resume pass the final adapter-neutral external MCP list to native
// Claude stdio or Streamable HTTP configuration. Stdio maps Command, Args, and
// Env; Streamable HTTP maps URL and Headers. Cwd, EnvHeaders, and
// BearerTokenEnvVar are rejected as unsupported before process launch rather than
// being dropped or rewritten. Native SSE, SDK-hosted MCP, and strict config remain
// available only through the claude package. The unified adapter does not merge
// ambient configuration: same-name precedence is target-CLI behavior and may vary
// by version or policy. Enterprise policy may also reject dynamic or strict native
// MCP configuration. A successful Open or Resume does not prove MCP connectivity,
// authentication, or tool discovery.
// Initial command lists are delivered as each matching system/init arrives.
// Internal control responses and positive member or parent
// relationship confirmations are lifecycle plumbing and produce no unified
// event. Confirmed source and parent identities remain in the Meta of subsequent
// native events; late relationship announcements do not rewrite already-emitted
// events. Every other frame that cannot be represented, including semantic
// system telemetry and relationship uncertainty, becomes a session error with a
// stable reason and native metadata rather than a guessed normal event.
// Conversion gaps are non-fatal; a native decoder/protocol failure terminates
// the stream after its diagnostic gap.
//
// Open and Resume use SessionConfig. Nonempty model and reasoning-effort values
// become literal Claude CLI arguments on open and resume; empty values are
// omitted. Runtime configuration uses the optional ConfigController.SetConfig
// path: model maps to native SetModel and effort maps to native SetEffort,
// including its native settings preflight. Updates affect provider-determined
// later work; they do not wait for idle, interrupt, steer, or restart the
// process. A successful receipt means only that Claude accepted the request.
// Claude init may report a native model observation, but the unified layer does
// not cache, infer, or report an observed current configuration.
//
// This package has no unified history or NativeClient escape hatch. Native
// package-level session, metadata, message, and subagent queries remain the
// history APIs.
package agentclaude
