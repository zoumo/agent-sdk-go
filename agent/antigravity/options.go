package antigravity

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zoumo/agent-sdk-go/agent"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

func validateOptions(opts agent.OpenOptions, resumeID *string) error {
	switch {
	case opts.Tools.DisableSubagents:
		return unsupported(agent.ErrorReasonDisableSubagentsUnsupported, "Antigravity cannot disable native subagent spawning through this adapter")
	case opts.Tools.RestrictLocal:
		return unsupported("restrict_local_unsupported", "Antigravity cannot restrict its built-in local tools")
	case !opts.Tools.ElicitationEnabled():
		return unsupported("elicitation_disable_unsupported", "Antigravity cannot disable its built-in elicitation tool")
	case len(opts.ShellEnv) != 0:
		return unsupported(agent.ErrorReasonShellEnvUnsupported, "Antigravity cannot configure the shell environment")
	}
	for index, server := range opts.MCPServers {
		var field string
		switch {
		case server.Transport == mcp.TransportSSE:
			field = "transport"
		case server.Cwd != "":
			field = "cwd"
		case len(server.EnvHeaders) != 0:
			field = "env_headers"
		case server.BearerTokenEnvVar != "":
			field = "bearer_token_env_var"
		}
		if field != "" {
			return unsupported("mcp_server_"+strconv.Itoa(index)+"_"+field+"_unsupported",
				fmt.Sprintf("Antigravity MCP server %d does not support %s", index, field))
		}
	}
	if resumeID != nil {
		if err := (agent.ResumeOptions{SessionID: *resumeID, OpenOptions: opts}).Validate(); err != nil {
			return err
		}
		if !validNativeString(*resumeID) {
			return invalidArgument("invalid_session_id", "session ID must be valid UTF-8 without NUL")
		}
	} else if err := opts.Validate(); err != nil {
		return err
	}
	if len(opts.DynamicTools) != 0 {
		return unsupported(agent.ErrorReasonDynamicToolsUnsupported, "Antigravity does not support Go dynamic tools")
	}
	if !validNativeString(opts.Cwd) {
		return invalidArgument("invalid_cwd", "working directory must be valid UTF-8 without NUL")
	}
	for _, dir := range opts.AdditionalDirs {
		if !filepath.IsAbs(dir) || !validNativeString(dir) {
			return invalidArgument("invalid_additional_dir", "additional directories must be absolute paths with valid UTF-8 and no NUL")
		}
	}
	return nil
}

func validNativeString(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func processEnv(env map[string]string) []string {
	var entries []string
	for _, key := range slices.Sorted(maps.Keys(env)) {
		entries = append(entries, key+"="+env[key])
	}
	return entries
}

func resolveMCP(opts agent.OpenOptions) ([]native.MCPServer, error) {
	resolved, err := mcp.ResolveServers(opts.MCPServers, opts.MCPFiles)
	if err != nil {
		var validation *mcp.ValidationError
		if errors.As(err, &validation) {
			return nil, invalidArgument(validation.Reason, validation.Message)
		}
		return nil, invalidArgument("mcp_servers_invalid", "Antigravity could not resolve MCP settings")
	}

	servers := make([]native.MCPServer, 0, len(resolved))
	for index, server := range resolved {
		for _, value := range append([]string{server.Name, server.Command, server.URL}, server.Args...) {
			if !validNativeString(value) {
				return nil, invalidArgument("mcp_server_"+strconv.Itoa(index)+"_invalid", "MCP server fields must not contain NUL")
			}
		}
		n := native.MCPServer{Name: server.Name, Type: string(server.Transport), Command: server.Command, URL: server.URL}
		if server.Transport == mcp.TransportStdio {
			n.Args = append([]string{}, server.Args...)
			n.Env = mcpValues(server.Env)
		} else {
			n.Headers = mcpValues(server.Headers)
		}
		servers = append(servers, n)
	}

	return servers, nil
}

func mcpValues(values []mcp.NamedValue) []native.NameValue {
	result := make([]native.NameValue, 0, len(values))
	for _, value := range values {
		// ResolveServers replaces every source with a literal.
		result = append(result, native.NameValue{Name: value.Name, Value: *value.Value})
	}
	return result
}

func operationError(op string, sent bool, err error) error {
	if err == nil || agent.CodeOf(err) != "" {
		return err
	}
	if validation, ok := errors.AsType[*processenv.ValidationError](err); ok {
		return &agent.Error{Code: agent.ErrorInvalidArgument, Reason: agent.ErrorReasonEnvironmentInvalid, Message: validation.Error(), Cause: err}
	}
	code := agent.ErrorUnavailable
	var rejection *native.RPCError
	switch {
	case errors.As(err, &rejection):
		code = agent.ErrorNativeRejected
	case sent:
		code = agent.ErrorOutcomeUnknown
	case errors.Is(err, native.ErrFrameTooLarge), errors.Is(err, native.ErrInboundOverflow), errors.Is(err, native.ErrTooManyCalls):
		code = agent.ErrorResourceExhausted
	case errors.Is(err, native.ErrClosed):
		return closedError()
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return &agent.Error{Code: code, Reason: agent.ErrorReasonForCode(op, code), Message: "Antigravity " + op + " failed", Cause: err}
}

func unsupported(reason, message string) error {
	return &agent.Error{Code: agent.ErrorUnsupported, Reason: reason, Message: message}
}

func invalidArgument(reason, message string) error {
	return &agent.Error{Code: agent.ErrorInvalidArgument, Reason: reason, Message: message}
}

func closedError() error {
	return &agent.Error{Code: agent.ErrorClosed, Reason: agent.ErrorReasonSessionClosed, Message: "Antigravity session is closed"}
}
