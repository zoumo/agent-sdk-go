// Package antigravity adapts the Antigravity ACP client to the unified Agent API.
package antigravity

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	native "github.com/zoumo/agent-sdk-go/client/antigravity"
	"github.com/zoumo/agent-sdk-go/internal/antigravitycontrol"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// ClientFactory starts or attaches one fresh native client per operation. An
// injected factory must honor the supplied client and isolation options, and
// transfer ownership of the client to the adapter on success.
type ClientFactory func(context.Context, native.ProcessOptions) (*native.Client, error)

// LaunchOptions holds provider-specific startup settings for ACP processes.
type LaunchOptions struct {
	Executable string
	Args       []string
	Dir        string
	Env        processenv.Declaration
}

type Config struct {
	Launch *LaunchOptions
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
	config    Config
	telemetry telemetry.Telemetry
	leases    *corelease.Core[struct{}, *session]
	models    modelcatalog.Cache
}

var _ agent.Core = (*Core)(nil)

// New creates a Core. Start freezes capabilities without launching the CLI.
func New(config Config) *Core {
	launch := LaunchOptions{}
	if config.Launch != nil {
		launch = *config.Launch
		launch.Args = slices.Clone(launch.Args)
		launch.Env = launch.Env.Clone()
	}
	config.Launch = &launch
	if config.ClientFactory == nil {
		config.ClientFactory = native.Start
	}
	core := &Core{config: config, telemetry: telemetry.New("antigravity", nil, nil, nil)}
	core.leases = corelease.New[struct{}, *session](capabilities(true, true), func(context.Context) (struct{}, error) {
		return struct{}{}, operationError("start", false, launch.Env.Validate())
	}, func(context.Context, struct{}) error {
		core.models.Clear()
		return nil
	})
	return core
}

func capabilities(autoReview, audio bool) agent.Capabilities {
	return agent.Capabilities{
		Prompt: &agent.PromptCapabilities{Image: true, Audio: audio, Resource: true, ResourceLink: true},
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
		Sandbox:                    !skip,
		DangerouslySkipPermissions: skip,
	}, opts.ProcessEnv)
	if err != nil {
		return nil, err
	}

	options := native.SessionOptions{
		Cwd:                    opts.Cwd,
		AdditionalDirectories:  slices.Clone(opts.AdditionalDirs),
		AdditionalSystemPrompt: opts.AdditionalSystemPrompt,
		MCPServers:             servers,
	}
	session, err := c.openNative(ctx, client, options, resumeID, preset, opts.DisableNativeEvents)
	if err == nil {
		err = session.configure(ctx, opts.Config)
	}
	if err != nil {
		_ = client.Close()
		drainNativeEvents(context.WithoutCancel(ctx), client)
		if session != nil {
			session.stream.Discard()
		}
		return nil, err
	}
	return session, nil
}

func (c *Core) startClient(ctx context.Context, opts native.ProcessOptions, overlay map[string]string) (*native.Client, error) {
	opts.Args = c.config.Launch.Args
	opts.Cwd = cmp.Or(c.config.Launch.Dir, opts.Cwd)
	snapshot, err := c.config.Launch.Env.WithOverrides(processEnv(overlay)...).ResolveForDir(opts.Cwd)
	if err != nil {
		return nil, operationError("start", false, fmt.Errorf("antigravity: process environment: %w", err))
	}
	opts.Env = snapshot.Declaration()
	opts.GeminiDir = c.config.GeminiDir
	return c.launchClient(ctx, opts)
}

func (c *Core) launchClient(ctx context.Context, opts native.ProcessOptions) (*native.Client, error) {
	opts.Command = c.config.Launch.Executable
	opts.DisableTelemetry = c.config.DisableTelemetry || opts.DisableTelemetry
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
	preset agent.PermissionPreset, disableNativeEvents bool,
) (*session, error) {
	// Observe the ordered attachment reply even when public native events
	// are disabled so startup updates cannot be attributed to a live prompt.
	initialized, err := c.initialize(antigravitycontrol.WithSessionObservation(ctx, true), client)
	if err != nil {
		return nil, err
	}
	var attached native.SessionResponse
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
	caps := capabilities(autoReview, initialized.AgentCapabilities.Prompt.Audio)
	session := newSession(c, client, attached.SessionID, caps, disableNativeEvents) //nolint:contextcheck // Exit observation runs for the Session lifetime.
	if err := session.observeStartupReply(ctx, attached.Raw, resumeID != nil); err != nil {
		return session, err
	}

	mode := ""
	switch preset {
	case agent.PermissionPresetManualReview:
		mode = "default"
	case agent.PermissionPresetAutoReview:
		if !autoReview {
			return session, unsupported("permission_preset_unsupported", "Antigravity did not offer auto mode")
		}
		mode = "auto"
	}
	if mode != "" {
		response, err := client.SetSessionMode(ctx, attached.SessionID, mode)
		if err != nil {
			return session, operationError("set_mode", response.Sent, err)
		}
		if err := session.observeStartupReply(ctx, response.Raw, false); err != nil {
			return session, err
		}
	}
	return session, nil
}

func (s *session) configure(ctx context.Context, config agent.SessionConfig) error {
	for _, change := range []agent.ConfigChange{
		{ID: agent.ConfigModel, Value: config.Model},
		{ID: agent.ConfigEffort, Value: config.Effort},
	} {
		if change.Value != "" {
			_, raw, err := s.setConfig(ctx, change)
			if err != nil {
				return err
			}
			if err := s.observeStartupReply(ctx, raw, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Core) Wait(ctx context.Context) error { return c.leases.Wait(ctx) }
