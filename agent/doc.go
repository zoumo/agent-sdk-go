// Package agent defines the optional adapter-neutral contract for one live
// Agent session.
//
// agentcodex.New and agentclaude.New construct concrete Cores that implement
// Core. A Core owns its lifecycle and any native resources shared across
// sessions; an adapter may instead place native resources, such as Claude CLI
// processes, in each Session. After Start, Open creates a main session and Resume
// restores an existing native identity; both return the same Session contract.
// Each Session exposes one EventStream to one consumer, accepts text through
// StartOrSteer, answers original requests through opaque InteractionRef values,
// and releases its own attachment and session-owned resources through Close.
// StartOrSteer lets the adapter start new work, join acceptable current work, or
// report that input was not applied; it never queues, waits for idle, persists,
// or retries.
// Sessions may implement Injector to append context without requesting a model
// response. InjectReceipt reports acceptance only; native timing and version
// limits are defined in harness/modules/agent/design.md#context-inject.
// OpenOptions.Config groups main-session Model and Effort values. An
// empty field omits that value; a nonempty value is passed literally, without
// trimming, aliasing or cross-provider conversion. Sessions may optionally
// implement ConfigController to update one value through SetConfig using the
// closed IDs model and effort. Runtime updates affect provider-determined later
// work: they do not wait for idle, interrupt an active turn, restart the
// process or configure child sessions. Callers that require ordering must
// serialize calls.
// A ConfigReceipt reports only the exact change and native acceptance stages.
// It does not report requested or effective configuration state. Successful
// native acceptance is therefore not proof that a value is currently effective.
// Sandbox, approval, permission-profile, ACP mode, collaboration, fast-mode and
// custom-agent settings remain native-specific capabilities.
//
// Capabilities groups optional support into prompt, permissions, elicitation,
// tools, injectEnv, workspace and trace domains. A nil domain and a false
// field mean unsupported; JSON encoding omits false fields and empty domains.
// Core.Start reports the Core-level upper bound;
// Session.Capabilities reports the narrower snapshot available to that
// attachment. Text input, the base AdditionalSystemPrompt and base MCP servers
// are universal baseline and are not declared as optional capabilities.
//
// EventID identifies a delivery. A new delivery for the same SessionID, Type
// and ItemID replaces the whole record. Each chunk has its own ItemID.
// MessageID and ToolCallID correlate content within its native scope.
// Adapters preserve native order, time, raw evidence, and explicit capability
// gaps. They do not invent cross-provider equivalence.
//
// ToolCallPayload and ToolResultPayload carry the required provider-native
// (ToolName, Provider) identity and SDK-assigned Kind. ToolName and Provider
// form the identity; Kind is an ACP-derived action category, not a permission
// decision or proof that tools from different providers behave equivalently. A
// result copies the provider, tool name and kind observed on its call.
// ToolChunkPayload is deliberately only {toolCallId, content} because a chunk can
// arrive before the complete tool identity.
//
// Tool status remains a native-specific lifecycle projection. Tool call and
// result JSON requires toolCallId, kind, toolName and provider and has no scope field. This
// unreleased schema is intentionally breaking: strict decoding rejects the
// legacy name member and old arbitrary kind strings, with no compatibility
// alias. The accepted provider forms, kind boundaries, provider mappings and
// exact validation rules are defined by ToolProvider, ToolKind and the
// event contract in harness/modules/agent/events.md#工具身份provider-与-kind.
//
// ReplayCore optionally resumes a ReplaySession. Its Events stream delivers
// retained content, one replay completion event, and live observations in
// that order. HistoryReader, when available, reads main session content
// without returning a live attachment. Hosts own resource identity,
// persistence and input gating.
//
// OpenOptions.MCPServers []mcp.Server carries the final adapter-neutral external
// MCP list for one Open or Resume call. The shared mcp.Server type is also the
// native Codex and Claude configuration type. The caller that interprets Runtime
// configuration must compose Runtime defaults and the Session declaration before
// calling a Core. Cores do not merge or persist that list; Resume requires a new
// final list. The repository README section "External MCP servers" describes the
// composition and adapter-specific limits.
//
// OpenOptions.AdditionalSystemPrompt adds optional caller text for that Open or
// Resume call only; empty requests no addition. It is per-operation
// configuration, not Session state. The complete field contract is defined in
// harness/modules/agent/session-options.md#本地工具与追加指令.
//
// OpenOptions.Tools holds manual built-in tool switches for one Open or Resume
// call. Tools.Elicitation requests the built-in elicitation tool; nil requests
// it enabled. Tools.RestrictLocal applies available native restrictions to
// built-in local file and command tools. EffectiveTools reports the values the
// adapter could configure for the session without guaranteeing all local tools
// are disabled. Explicitly disabling elicitation must be upheld or the call
// fails as unsupported before native side effects; a question requested while
// the tool is disabled fails with ErrorReasonElicitationToolDisabled.
// See harness/modules/agent/session-options.md#本地工具与追加指令 for scope and
// provider gaps.
//
// The unified contract accepts only explicit mcp.TransportStdio and
// mcp.TransportHTTP and rejects mcp.TransportSSE. It has no MCPConfigMode,
// StrictMCPConfig, SDKMCPServers, or ambient-clear control. Adapter-specific
// field restrictions are rejected before native side effects. The native SDK
// resolves file-backed environment and header values on each operation from
// local absolute paths or relative paths in OpenOptions.MCPFiles. The SDK does not persist MCP configuration or include its
// values in unified Events, Meta, or logs. MCP
// validation and adapter field-support errors do not echo those values. Open or
// Resume errors can wrap native diagnostics as a cause, which callers must protect
// separately. Open or Resume success does not prove MCP connectivity,
// authentication, or tool discovery.
//
// The agent/examples directory contains runnable offline examples for session
// lifecycle, model and effort updates, MCP servers, and per-call tracing.
package agent
