// SPDX-License-Identifier: Apache-2.0

package types

import (
	"encoding/json"
	"time"

	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// InitializeOptions selects native initialization fields. A nil Options.Initialize
// requests forwardSubagentText=true; an explicit value preserves omission of that
// field. Hooks and agent definitions retain their native JSON representation.
type InitializeOptions struct {
	Hooks               json.RawMessage `json:"hooks"`
	Agents              json.RawMessage `json:"agents,omitempty"`
	ForwardSubagentText *bool           `json:"forwardSubagentText,omitempty"`
	// SystemPrompt supplies the native systemPrompt blocks.
	SystemPrompt []string `json:"systemPrompt,omitempty"`
	// AppendSystemPrompt supplies additional text in the native initialize request.
	AppendSystemPrompt string `json:"appendSystemPrompt,omitempty"`
	// SystemPromptSnapshot controls whether native code retains the rendered prompt on resume.
	// Nil leaves the native default in effect.
	SystemPromptSnapshot *bool `json:"systemPromptSnapshot,omitempty"`
	// OmitHooks omits the native hooks field when Hooks is nil.
	OmitHooks bool `json:"-"`
	// SDKMCPServerManifests optionally advertises precomputed MCP handshake
	// results for names registered in Options.SDKMCPServers. Hosts still serve
	// live handshake requests when the CLI does not use the advertisement.
	SDKMCPServerManifests map[string]SDKMCPServerManifest `json:"sdkMcpServerManifests,omitempty"`
}

// SDKMCPServerManifest describes one application-hosted server at startup.
// Both results are JSON-RPC result objects. A nil ToolsListResult omits it.
type SDKMCPServerManifest struct {
	InitializeResult json.RawMessage `json:"initializeResult"`
	ToolsListResult  json.RawMessage `json:"toolsListResult,omitempty"`
}

// Limits bounds protocol and control resources. Zero fields select defaults. A bound exceeded
// by incoming traffic terminates the connection explicitly; frames are not
// silently discarded and the stdout reader never waits for an event consumer.
// Queue/count limits must be at most 65,536, except PermissionHistory (1,048,576). FrameBytes is at most 64 MiB and StderrBytes
// at most 16 MiB. Invalid configuration is rejected before starting a process.
type Limits struct {
	// EventBuffer values outside 0..65,536 are rejected before process startup.

	// Deprecated: ignored; Receive backlog grows dynamically.
	EventBuffer     int
	FrameBytes      int
	PendingControls int
	ControlBuffer   int
	StderrBytes     int
	// PendingPermissions bounds unanswered incoming controls, including retained
	// permission handles.
	PendingPermissions int
	// PermissionHistory bounds distinct incoming control/cancellation IDs per client.
	// IDs are never evicted, so a retired request cannot acquire a new responder.
	PermissionHistory int
}

// Options is the callback-free configuration for a local CLI process.
// Use claude.OptionsFromTypes to adapt it to runtime options. Env and MCP server
// slices/maps retain normal Go sharing.
// Zero values select the client defaults; validation occurs at Open.
type Options struct {
	CLIPath string
	WorkDir string
	Model   string
	// Effort passes the native creation-only --effort value literally. Empty omits it.
	Effort string
	// AppendSystemPrompt appends text after the CLI's own system instructions
	// through one native --append-system-prompt=<text> argument and does not
	// replace them. Empty omits the option. The text must be valid UTF-8 and
	// contain no NUL.
	AppendSystemPrompt string
	// SystemPromptSnapshot sets the native launch policy before Claude opens
	// saved session state. Nil omits --system-prompt-snapshot.
	SystemPromptSnapshot *bool
	// SDKMCPServers names application-hosted native SDK MCP servers. The SDK
	// declares them in initialize.mcpServers; no MCP declaration enters argv.
	SDKMCPServers []string
	// MCPServers declares shared mcp.Server values for stdio, HTTP or SSE. The
	// SDK copies these values and sends them in initialize.mcpServers.
	MCPServers []mcp.Server
	// StrictMCPConfig adds --strict-mcp-config, asking the CLI to ignore MCP
	// servers from other settings, only when true.
	StrictMCPConfig bool
	// ReceiveElicitation enables Session.Receive delivery of standalone MCP elicitation controls.
	ReceiveElicitation bool
	Thinking           *ThinkingConfig
	Initialize         *InitializeOptions
	// SessionID assigns a new native session through --session-id. It is passed
	// literally and is mutually exclusive with ResumeID. Initialize does not echo
	// this identity; later native main-session messages and every live,
	// non-replay init are checked against it.
	SessionID string
	// ClaimSession starts the CLI as a parked spare through --await-claim and
	// binds it to its working directory with one claim_session request. The CLI
	// assigns the native identity, so this path needs neither --session-id nor
	// user input. It is mutually exclusive with SessionID and ResumeID.
	ClaimSession bool
	// ResumeID asks a fresh CLI process to resume its native session. It is
	// passed literally; the SDK does not replay messages or restore pending work.
	ResumeID string
	// PermissionMode selects the initial native permission mode.
	PermissionMode PermissionMode
	// AllowDangerouslySkipPermissions permits a later switch to bypassPermissions.
	AllowDangerouslySkipPermissions bool
	// Sandbox supplies optional Bash sandbox settings to the CLI.
	Sandbox *SandboxOptions
	// Tools is passed as a comma-separated native --tools allowlist. Nil or
	// empty omits the option; one empty string disables ordinary built-in tools.
	Tools []string
	// DisallowedTools is passed as a comma-separated native --disallowedTools
	// option. Nil or empty omits the option.
	DisallowedTools   []string
	Env               processenv.Declaration
	InitializeTimeout time.Duration
	ShutdownTimeout   time.Duration
	Limits            Limits
}

// SandboxOptions carries native Bash sandbox settings. Nil fields are omitted.
type SandboxOptions struct {
	Enabled                  *bool `json:"enabled,omitempty"`
	FailIfUnavailable        *bool `json:"failIfUnavailable,omitempty"`
	AllowUnsandboxedCommands *bool `json:"allowUnsandboxedCommands,omitempty"`
}

// ThinkingConfig is creation-only native thinking configuration from SDK
// 0.3.258. Enabled without BudgetTokens and adaptive both launch adaptive.
// Disabled accepts neither budget nor display. Budget is deprecated and can
// act as an on/off switch on some models, rather than a hard token ceiling.
type ThinkingConfig struct {
	Type         string
	BudgetTokens *int
	Display      *string
}
