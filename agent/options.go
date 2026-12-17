package agent

import (
	"io/fs"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/zoumo/agent-sdk-go/mcp"
)

// OpenOptions contains adapter-neutral creation options. An adapter that
// cannot enforce a nonzero option rejects it before native side effects, except
// for best-effort enabled requests on ToolOptions soft switches (RestrictLocal
// and Elicitation enabled requests, whereas explicit Elicitation=false must
// stay disabled). Adapter-specific creation options belong on the concrete adapter.
type OpenOptions struct {
	Cwd string
	// DisableNativeEvents omits original live native events from the session stream.
	// The zero value delivers native events alongside the unified projection.
	DisableNativeEvents bool
	// PermissionPreset selects the approval and sandbox settings for this
	// operation. Core.Open and Core.Resume use DefaultPermissionPreset when omitted.
	PermissionPreset PermissionPreset
	// ProcessEnv is an additive, set-only overlay for a supporting provider's
	// CLI. Nil or empty leaves the provider environment unchanged. Empty
	// values set variables to empty strings.
	ProcessEnv map[string]string
	// ShellEnv adds variables to the Codex shell/unified-exec environment or to
	// Pi's model-facing bash tool on macOS and Linux. The CLI process keeps
	// its own environment. Claude rejects nonempty declarations.
	ShellEnv map[string]string
	// AdditionalSystemPrompt appends caller text after provider defaults for
	// this Open or Resume operation. Empty omits provider-native prompt
	// configuration. See harness/modules/agent/session-options.md#本地工具与追加指令
	// for the complete contract.
	AdditionalSystemPrompt string
	AdditionalDirs         []string
	Tools                  ToolOptions
	// DynamicTools is the complete set of Go tools for this attachment.
	// Resume callers must provide the tools and bind their handlers again.
	DynamicTools []DynamicTool
	// MCPServers is the complete final external MCP list for this operation. The
	// caller composes Runtime defaults with Session declarations before calling a
	// provider, which does not merge them again. Resume callers must repeat the
	// complete list because the SDK does not persist it.
	MCPServers []mcp.Server
	// MCPFiles provides relative files for MCP value sources during this operation.
	MCPFiles fs.FS

	Config SessionConfig
}

// Validate checks the adapter-neutral creation options before native side
// effects. Adapter-specific support is checked by the adapter.
func (o OpenOptions) Validate() error {
	if o.Cwd == "" {
		return invalidArgument("missing_cwd", "working directory is required")
	}
	if !filepath.IsAbs(o.Cwd) {
		return invalidArgument("cwd_not_absolute", "working directory must be absolute")
	}
	switch o.PermissionPreset {
	case "", PermissionPresetManualReview, PermissionPresetAutoReview, PermissionPresetFullAccess:
	default:
		return invalidArgument(ErrorReasonInvalidPermissionPreset, "unknown session permission preset")
	}
	if !utf8.ValidString(o.AdditionalSystemPrompt) {
		return invalidArgument(
			ErrorReasonAdditionalSystemPromptInvalidUTF8,
			"additional system prompt must be valid UTF-8",
		)
	}
	if strings.ContainsRune(o.AdditionalSystemPrompt, '\x00') {
		return invalidArgument(
			ErrorReasonAdditionalSystemPromptContainsNUL,
			"additional system prompt must not contain NUL",
		)
	}
	for _, scope := range []struct {
		name string
		env  map[string]string
	}{
		{"ProcessEnv", o.ProcessEnv}, {"ShellEnv", o.ShellEnv},
	} {
		if err := validateEnvironment(scope.env); err != nil {
			return invalidArgument(ErrorReasonEnvironmentInvalid, scope.name+": "+err.Error())
		}
	}
	if err := validateMCPServers(o.MCPServers); err != nil {
		return err
	}
	if err := validateDynamicTools(o.DynamicTools); err != nil {
		return err
	}
	return o.Config.Validate()
}

// ResumeOptions identifies an existing native main session to resume.
type ResumeOptions struct {
	SessionID string
	// RequireUnarchived rejects a known archived native session before attachment.
	RequireUnarchived bool
	OpenOptions
}

// Validate checks the adapter-neutral resume options before native side
// effects.
func (o ResumeOptions) Validate() error {
	if o.SessionID == "" {
		return invalidArgument("missing_session_id", "session ID is required")
	}
	return o.OpenOptions.Validate()
}

// ToolOptions contains adapter-neutral built-in tool requests for one Open or
// Resume call.
type ToolOptions struct {
	// Elicitation requests the built-in elicitation (question) tool. Nil and
	// true request it enabled; an adapter may degrade a request to disabled and
	// report the result through EffectiveTools. Explicit false must stay
	// disabled, otherwise Open or Resume fails before native side effects.
	Elicitation *bool
	// RestrictLocal applies available native restrictions to built-in local
	// file read, write and command tools. False leaves native defaults unchanged.
	// Restrictions are best-effort and do not guarantee all such tools are disabled.
	RestrictLocal bool
	// DisableSubagents requests a native spawn restriction for this attachment.
	// False keeps the adapter default. Set it again when resuming. Adapters
	// without a native mapping reject true before attaching.
	DisableSubagents bool
}

// ElicitationEnabled reports the requested value, applying the current
// default of true when the request omits the field.
func (o ToolOptions) ElicitationEnabled() bool {
	return o.Elicitation == nil || *o.Elicitation
}

// EffectiveTools reports the requested tool switches that the adapter could
// configure for a session. These values describe adapter mappings, not a
// runtime tool inventory or an operating-system security boundary.
type EffectiveTools struct {
	Elicitation bool
	// RestrictLocal reports whether the adapter configured local tool
	// restrictions. True does not mean every local tool is disabled. MCP, hooks
	// and the CLI process's own file access are outside this switch's scope.
	RestrictLocal bool
}
