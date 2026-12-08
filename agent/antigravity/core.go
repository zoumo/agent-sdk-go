// Package antigravity adapts the Antigravity ACP client to the unified Agent API.
package antigravity

import (
	"context"
	"fmt"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// ClientFactory starts or attaches one fresh native client per session. An
// injected factory must apply the supplied ConnectionOptions and transfer
// ownership of the client to the adapter on success.
type ClientFactory func(context.Context, native.ProcessOptions) (*native.Client, error)

// Config holds provider-specific startup settings for ACP processes.
type Config struct {
	Command string
	// Env overlays the inherited environment. Operation ProcessEnv overrides Env.
	Env []string
	// ReplaceEnv prevents inheriting the host environment.
	ReplaceEnv bool
	// Environment applies declarations after Env and before the operation's ProcessEnv.
	Environment processenv.Declaration
	// AuthMethod optionally selects an advertised ACP authentication method.
	// Credentials are supplied by the native process environment or configuration.
	AuthMethod       string
	GeminiDir        string
	DisableTelemetry bool
	Limits           native.Limits
	ClientFactory    ClientFactory
}

// Core owns the lifecycle of independent ACP attachments.
type Core struct {
	config Config
	leases *corelease.Core[struct{}, *session]
}

var _ agent.Core = (*Core)(nil)

// New creates a Core. Start freezes capabilities without launching the CLI.
func New(config Config) *Core {
	config.Env = slices.Clone(config.Env)
	config.Environment = config.Environment.Clone()
	if config.ClientFactory == nil {
		config.ClientFactory = native.Start
	}
	return &Core{config: config, leases: corelease.New[struct{}, *session](capabilities(true), nil, nil)}
}

func capabilities(autoReview bool) agent.Capabilities {
	return agent.Capabilities{
		Prompt: &agent.PromptCapabilities{Image: true, Resource: true, ResourceLink: true},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: true,
			Presets: &agent.PermissionPresetCapabilities{
				FullAccess: true, ManualReview: true, AutoReview: autoReview,
			},
		},
		Elicitation: &agent.ElicitationCapabilities{Form: true},
		Tools:       &agent.ToolCapabilities{Elicitation: true},
		InjectEnv:   &agent.InjectEnvCapabilities{Process: true},
		Workspace:   &agent.WorkspaceCapabilities{AdditionalDirs: true},
	}
}

func (c *Core) Start(ctx context.Context) (agent.Capabilities, error) {
	caps, _, err := c.leases.Start(ctx)
	return caps, err
}

func (c *Core) Stop(ctx context.Context) error {
	_, err := c.leases.Stop(ctx)
	return err
}

func (c *Core) Open(ctx context.Context, opts agent.OpenOptions) (agent.Session, error) {
	return c.attach(ctx, opts, nil)
}

func (c *Core) Resume(ctx context.Context, opts agent.ResumeOptions) (agent.Session, error) {
	return c.attach(ctx, opts.OpenOptions, &opts.SessionID)
}

func (c *Core) attach(ctx context.Context, opts agent.OpenOptions, resumeID *string) (agent.Session, error) {
	session, err := c.leases.Open(ctx, func(ctx context.Context, _ struct{}) (*session, error) {
		return c.open(ctx, opts, resumeID)
	})
	if err != nil {
		return nil, err
	}
	// Observe only after registration so a fast exit releases the lease.
	go session.observe() //nolint:contextcheck // Observation loop runs for the session lifetime, not the open call.
	return session, nil
}

func (c *Core) open(ctx context.Context, opts agent.OpenOptions, resumeID *string) (*session, error) {
	if err := validateOptions(opts, resumeID); err != nil {
		return nil, err
	}
	servers, err := resolveMCP(opts)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	preset := opts.PermissionPreset
	if preset == "" {
		preset = agent.DefaultPermissionPreset
	}
	skip := preset == agent.PermissionPresetFullAccess
	client, err := c.startClient(ctx, native.ProcessOptions{
		ConnectionOptions:          native.ConnectionOptions{ElicitationForm: true, Limits: c.config.Limits},
		Cwd:                        opts.Cwd,
		Env:                        processEnv(opts.ProcessEnv),
		Sandbox:                    !skip,
		DangerouslySkipPermissions: skip,
	})
	if err != nil {
		return nil, err
	}

	options := native.SessionOptions{
		Cwd:                    opts.Cwd,
		AdditionalDirectories:  slices.Clone(opts.AdditionalDirs),
		AdditionalSystemPrompt: opts.AdditionalSystemPrompt,
		MCPServers:             servers,
	}
	session, err := c.openNative(ctx, client, options, resumeID, preset)
	if err == nil {
		err = session.configure(ctx, opts.Config)
	}
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return session, nil
}

func (c *Core) startClient(ctx context.Context, opts native.ProcessOptions) (*native.Client, error) {
	opts.Command = c.config.Command
	env := c.config.Env
	if !c.config.Environment.Empty() {
		snapshot, err := c.config.Environment.Resolve(append([]string{}, env...))
		if err != nil {
			return nil, operationError("start", false, fmt.Errorf("antigravity: process environment: %w", err))
		}
		env = snapshot.Entries()
	}
	opts.Env = slices.Concat(env, opts.Env)
	opts.ReplaceEnv = c.config.ReplaceEnv
	opts.GeminiDir = c.config.GeminiDir
	opts.DisableTelemetry = c.config.DisableTelemetry
	client, err := c.config.ClientFactory(ctx, opts)
	if err != nil {
		return nil, operationError("start", false, err)
	}
	if client == nil {
		return nil, &agent.Error{
			Code: agent.ErrorUnavailable, Reason: "missing_native_client",
			Message: "Antigravity client factory returned no client",
		}
	}
	return client, nil
}

func (c *Core) initialize(ctx context.Context, client *native.Client) (native.InitializeResponse, error) {
	initialized, err := client.Initialize(ctx, nil)
	if err != nil {
		return initialized, operationError("initialize", false, err)
	}
	if c.config.AuthMethod != "" {
		response, err := client.Authenticate(ctx, c.config.AuthMethod)
		if err != nil {
			return initialized, operationError("authenticate", response.Sent, err)
		}
	}
	return initialized, nil
}

func (c *Core) openNative(
	ctx context.Context, client *native.Client, options native.SessionOptions, resumeID *string,
	preset agent.PermissionPreset,
) (*session, error) {
	if _, err := c.initialize(ctx, client); err != nil {
		return nil, err
	}
	var (
		attached native.SessionResponse
		err      error
	)
	if resumeID == nil {
		attached, err = client.NewSession(ctx, options)
	} else {
		attached, err = client.ResumeSession(ctx, *resumeID, options)
	}
	if err != nil {
		return nil, operationError("attach", attached.Sent, err)
	}

	autoReview := attached.Modes != nil && slices.ContainsFunc(attached.Modes.AvailableModes, func(mode native.Mode) bool {
		return mode.ID == "auto"
	})
	mode := ""
	switch preset {
	case agent.PermissionPresetManualReview:
		mode = "default"
	case agent.PermissionPresetAutoReview:
		if !autoReview {
			return nil, unsupported("permission_preset_unsupported", "Antigravity did not offer auto mode")
		}
		mode = "auto"
	}
	if mode != "" {
		response, err := client.SetSessionMode(ctx, attached.SessionID, mode)
		if err != nil {
			return nil, operationError("set_mode", response.Sent, err)
		}
	}

	return newSession(c, client, attached.SessionID, capabilities(autoReview)), nil
}

func (s *session) configure(ctx context.Context, config agent.SessionConfig) error {
	for _, change := range []agent.ConfigChange{
		{ID: agent.ConfigModel, Value: config.Model},
		{ID: agent.ConfigEffort, Value: config.Effort},
	} {
		if change.Value != "" {
			if _, err := s.SetConfig(ctx, change); err != nil {
				return err
			}
		}
	}
	return nil
}
