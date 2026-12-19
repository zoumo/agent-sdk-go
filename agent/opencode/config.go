package agentopencode

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
	"github.com/zoumo/agent-sdk-go/mcp"
)

const (
	instructionKey = "sdk.extra"
	mcpPrefix      = "agentsdk_"
)

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9_]`)

type registration struct {
	name   string
	config opencode.MCPConfig
}

type configuration struct {
	request       opencode.SessionCreateRequest
	prompt        string
	tools         agent.EffectiveTools
	disableNative bool
	servers       []registration
}

func prepare(o agent.OpenOptions) (*configuration, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	switch {
	case len(o.ProcessEnv) > 0:
		return nil, unsupported(agent.ErrorReasonProcessEnvUnsupported)
	case len(o.ShellEnv) > 0:
		return nil, unsupported(agent.ErrorReasonShellEnvUnsupported)
	case len(o.AdditionalDirs) > 0:
		return nil, unsupported(agent.ErrorReasonAdditionalDirsUnsupported)
	case len(o.DynamicTools) > 0:
		return nil, unsupported(agent.ErrorReasonDynamicToolsUnsupported)
	case o.Config.Effort != "":
		return nil, unsupported("effort_unsupported")
	case o.PermissionPreset != "" && o.PermissionPreset != agent.PermissionPresetFullAccess:
		return nil, unsupported("permission_preset_unsupported")
	case strings.ContainsRune(o.Cwd, 0):
		return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_cwd"}
	}
	cfg := &configuration{prompt: o.AdditionalSystemPrompt, disableNative: o.DisableNativeEvents, tools: agent.EffectiveTools{RestrictLocal: o.Tools.RestrictLocal}}
	cfg.request.Location = &opencode.LocationPublicRef{Directory: filepath.Clean(o.Cwd)}
	if o.Config.Model != "" {
		provider, model, ok := strings.Cut(o.Config.Model, "/")
		if !ok || strings.TrimSpace(provider) == "" || strings.TrimSpace(model) == "" {
			return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_model", Message: "expected provider/model"}
		}
		cfg.request.Model = &opencode.ModelRef{ProviderID: provider, ID: model}
	}
	rules := opencode.PermissionRuleset{
		{Action: "*", Resource: "*", Effect: "allow"},
		{Action: "question", Resource: "*", Effect: "deny"},
		{Action: mcpPrefix + "*", Resource: "*", Effect: "deny"},
	}
	if o.Tools.DisableSubagents {
		rules = append(rules, opencode.PermissionRule{Action: "subagent", Resource: "*", Effect: "deny"})
	}
	if o.Tools.RestrictLocal {
		for _, action := range []string{"read", "edit", "shell", "glob", "grep", "list"} {
			rules = append(rules, opencode.PermissionRule{Action: action, Resource: "*", Effect: "deny"})
		}
	}
	for _, server := range o.MCPServers {
		if server.Transport == mcp.TransportStdio {
			if strings.ContainsRune(server.Command, 0) || strings.ContainsRune(server.Cwd, 0) ||
				slices.ContainsFunc(server.Args, func(arg string) bool { return strings.ContainsRune(arg, 0) }) {
				return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_mcp_stdio"}
			}
			continue
		}
		if server.BearerTokenEnvVar != "" || len(server.EnvHeaders) > 0 {
			return nil, unsupported("mcp_transport_unsupported")
		}
		u, err := url.Parse(server.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_mcp_url"}
		}
	}
	servers, err := mcp.ResolveServers(o.MCPServers, o.MCPFiles)
	if err != nil {
		return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "mcp_resolution_failed"}
	}
	for _, server := range servers {
		entry, err := mcpRegistration(server)
		if err != nil {
			return nil, err
		}
		cfg.servers = append(cfg.servers, entry)
		rules = append(rules, opencode.PermissionRule{Action: entry.name + "_*", Resource: "*", Effect: "allow"})
	}
	cfg.request.Permissions = &rules
	return cfg, nil
}

func mcpRegistration(server mcp.Server) (registration, error) {
	label := unsafeName.ReplaceAllString(server.Name, "_")
	entry := registration{name: mcpPrefix + strings.ToLower(rand.Text()) + "_" + label[:min(len(label), 24)]}
	if server.Transport == mcp.TransportStdio {
		env, err := mcp.LiteralValues(server.Env)
		if err != nil {
			return registration{}, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_mcp_env"}
		}
		local := opencode.MCPLocalConfig{Type: "local", Command: append([]string{server.Command}, server.Args...)}
		if server.Cwd != "" {
			local.Cwd = &server.Cwd
		}
		if len(env) > 0 {
			local.Environment = &env
		}
		err = entry.config.FromMcpLocalConfigEncoded(local)
		return entry, err
	}

	headers, err := mcp.LiteralValues(server.Headers)
	if err != nil {
		return registration{}, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_mcp_headers"}
	}
	var oauth opencode.MCPOAuth
	if err := oauth.FromMcpRemoteConfigEncodedOauth1(false); err != nil {
		return registration{}, err
	}
	err = entry.config.FromMcpRemoteConfigEncoded(opencode.MCPRemoteConfig{Type: "remote", URL: server.URL, Headers: &headers, Oauth: &oauth})
	return entry, err
}

func (s *session) create(ctx context.Context, cfg *configuration) error {
	cfg.request.ID = &s.id
	client := s.conn.client
	info, err := client.CreateSession(ctx, &cfg.request)
	if err != nil {
		cause := nativeError("create_failed", err)
		if agent.CodeOf(cause) == agent.ErrorNativeRejected {
			return cause
		}
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		info, err = client.GetSession(check, s.id)
		if err != nil {
			return &agent.OpenFailure{Cause: cause, Released: true, RecoveryMaterialMissing: true}
		}
	}
	if info.Location.Directory != s.dir || info.Permissions == nil || !slices.Equal(*info.Permissions, *cfg.request.Permissions) {
		return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "session_configuration_mismatch"}
	}
	return s.configure(ctx, cfg, true)
}

func (s *session) configure(ctx context.Context, cfg *configuration, created bool) error {
	client := s.conn.client
	err := s.registerMCP(ctx, cfg.servers)
	instructionAttempted := err == nil && cfg.prompt != ""
	if instructionAttempted {
		if putErr := client.PutInstruction(ctx, s.id, instructionKey, cfg.prompt); putErr != nil {
			err = nativeError("instruction_failed", putErr)
		}
	}
	if err == nil {
		select {
		case <-s.conn.done:
			err = s.conn.cause
		case <-s.lifetime.Done():
			err = s.terminationCause()
		default:
			err = ctx.Err()
		}
	}
	if err != nil {
		cleanupErr := s.cleanup(ctx)
		if instructionAttempted && created {
			rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if removeErr := client.RemoveInstruction(rollback, s.id, instructionKey); removeErr != nil && !notFound(removeErr) {
				cleanupErr = errors.Join(cleanupErr, nativeError("instruction_cleanup_failed", removeErr))
			}
		}
		return &agent.OpenFailure{Cause: errors.Join(err, cleanupErr), Released: cleanupErr == nil}
	}
	return nil
}

func (s *session) registerMCP(ctx context.Context, servers []registration) error {
	if len(servers) == 0 {
		return nil
	}
	client := s.conn.client
	existing, err := client.ListMCP(ctx, s.dir)
	if err != nil {
		return nativeError("mcp_list_failed", err)
	}
	for _, entry := range servers {
		if slices.ContainsFunc(existing, func(other opencode.MCPServer) bool { return other.Name == entry.name }) {
			return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "mcp_name_collision"}
		}
		err = client.AddMCP(ctx, s.dir, entry.name, &entry.config)
		if err != nil {
			err = nativeError("mcp_add_failed", err)
			if agent.CodeOf(err) == agent.ErrorNativeRejected {
				return err
			}
		}
		// Include a possibly lost response for cleanup. Failed attachments
		// never expose their event stream to callers.
		s.conn.mu.Lock()
		s.registered = append(s.registered, entry.name)
		s.conn.mu.Unlock()
		if err != nil {
			return err
		}
	}
	return s.awaitMCP(ctx)
}

func notFound(err error) bool {
	status, ok := errors.AsType[*opencode.HTTPError](err)
	return ok && status.StatusCode == http.StatusNotFound
}

func (s *session) cleanup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var result error
	for _, name := range slices.Backward(s.registered) {
		if err := s.conn.client.RemoveMCP(ctx, s.dir, name); err != nil {
			if notFound(err) {
				continue
			}
			result = errors.Join(result, nativeError("mcp_cleanup_failed", err))
		}
	}
	return result
}

// AddMCP may return while the server is still negotiating with the endpoint.
// Only repeat the read, and only for an explicitly pending registration.
func (s *session) awaitMCP(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		current, err := s.conn.client.ListMCP(ctx, s.dir)
		if err != nil {
			return nativeError("mcp_list_failed", err)
		}
		statuses := make(map[string]string, len(current))
		for _, server := range current {
			status, err := server.Status.AsMcpStatusConnected()
			if err != nil {
				return nativeError("mcp_status_failed", err)
			}
			statuses[server.Name] = string(status.Status)
		}
		pending := false
		for _, name := range s.registered {
			switch statuses[name] {
			case "connected":
			case "pending":
				pending = true
			default:
				return &agent.Error{Code: agent.ErrorUnavailable, Reason: "mcp_not_connected"}
			}
		}
		if !pending {
			return nil
		}
		select {
		case <-ctx.Done():
			return nativeError("mcp_pending", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}
