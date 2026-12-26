// Package agentpi adapts Pi RPC sessions to the unified agent contract.
//
// Each session owns a local Pi process. Pi discovers user and trusted project
// extensions by default. The adapter passes any SDK session extension and
// required MCP built-ins explicitly.
// Open and Resume use Pi's normal process permissions (fullAccess). The host
// controls any external isolation. Open and Resume accept ProcessEnv as a
// child process overlay. On macOS and Linux, ShellEnv loads a Pi
// extension that applies its overlay to the model-facing bash tool.
//
// Use OpenWithOptions or ResumeWithOptions to require approval before local
// write, edit, bash, and PowerShell tools. Set OpenOptions.Tools.Elicitation
// explicitly to true to register the single-question tool.
// Each dialog uses a live InteractionRef, expires independently and accepts one
// answer. Pi's response channel confirms a local frame write. The tool result
// reports its outcome.
//
// StartOrSteer accepts one optional text block followed by inline images.
// A queued receipt confirms native admission. Watch for an idle state update
// after Interrupt before submitting new work that must run independently.
// Set Config.EnableInject to load the session extension and enable agent.Injector.
// Pi appends idle context immediately and active context after the current turn.
// An Inject receipt reports command admission. Read native history or events to
// observe when Pi appends the context.
//
// ResumeWithReplay delivers the attached session's active branch and a replay
// completion event before live events on the same stream.
//
// To select a model, set Config.Provider and pass the model ID in
// agent.OpenOptions.Config. If the initial model is omitted, Pi selects its
// default. Config.Provider also supplies the provider for runtime model changes.
package agentpi

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"math"
	"runtime"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/pi"
	"github.com/zoumo/agent-sdk-go/internal/pirpc"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// LaunchOptions selects the Pi executable and its environment.
type LaunchOptions struct {
	Executable string
	Args       []string
	Dir        string
	Env        processenv.Declaration
}

type Config struct {
	Launch *LaunchOptions
	// Provider qualifies the initial model when one is supplied and is required
	// for runtime model changes.
	Provider string
	// DisableContextSampling keeps strict Replay fixtures on their recorded
	// request sequence when proactive context sampling is enabled.
	DisableContextSampling bool
	// EnableInject exposes agent.Injector on sessions that load and verify
	// the private Pi SDK session extension.
	EnableInject   bool
	Tracer         agent.Tracer
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
}

// Core owns one lease per attached Pi process.
type Core struct {
	config    Config
	telemetry telemetry.Telemetry
	leases    *corelease.Core[struct{}, *session]
	models    modelcatalog.Cache
	mu        sync.Mutex
	owners    map[string]bool
}

var _ agent.Core = (*Core)(nil)

// New prepares a Core without starting Pi.
func New(config Config) *Core {
	launch := LaunchOptions{}
	if config.Launch != nil {
		launch = *config.Launch
		launch.Args = slices.Clone(launch.Args)
		launch.Env = launch.Env.Clone()
	}
	config.Launch = &launch
	core := &Core{
		config:    config,
		telemetry: telemetry.New("pi", config.TracerProvider, config.MeterProvider, config.Tracer),
		owners:    make(map[string]bool),
	}
	core.leases = corelease.New[struct{}, *session](coreCapabilities(), func(context.Context) (struct{}, error) {
		return struct{}{}, operationError("start", launch.Env.Validate())
	}, func(context.Context, struct{}) error {
		core.models.Clear()
		return nil
	})
	return core
}

func coreCapabilities() agent.Capabilities {
	capabilities := agent.Capabilities{
		Prompt: &agent.PromptCapabilities{
			Image: true,
		},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: true,
			Presets: &agent.PermissionPresetCapabilities{
				FullAccess: true,
			},
		},
		Elicitation: &agent.ElicitationCapabilities{Form: true},
		Tools: &agent.ToolCapabilities{
			Elicitation:   true,
			RestrictLocal: true,
		},
		InjectEnv: &agent.InjectEnvCapabilities{Process: true},
	}
	if shellEnvSupported() {
		capabilities.InjectEnv.Shell = true
	}
	return capabilities
}

func shellEnvSupported() bool {
	return runtime.GOOS == "darwin" || runtime.GOOS == "linux"
}

func (p *Core) Start(ctx context.Context) (agent.Capabilities, error) {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Start)
	caps, reused, err := p.leases.Start(ctx)
	observation.EndLifecycle(reused, err)
	return caps, err
}

func (p *Core) Stop(ctx context.Context) error {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Stop)
	reused, err := p.leases.Stop(ctx)
	observation.EndLifecycle(reused, err)
	return err
}

// SessionOptions contains the Pi-specific settings for one Open or Resume.
type SessionOptions struct {
	// ToolApproval asks for confirmation before Pi's local write, edit,
	// bash, and PowerShell tools execute. It provides no sandbox.
	ToolApproval bool
	// InteractionTimeout bounds each SDK dialog. Zero selects one minute.
	InteractionTimeout time.Duration
}

func (p *Core) Open(ctx context.Context, options agent.OpenOptions) (agent.Session, error) {
	return p.OpenWithOptions(ctx, options, SessionOptions{})
}

// OpenWithOptions starts a Pi session with additional per-session settings.
func (p *Core) OpenWithOptions(ctx context.Context, options agent.OpenOptions, piOptions SessionOptions) (agent.Session, error) {
	s, err := p.attach(ctx, options, piOptions, "", telemetry.Open, nil)
	if err != nil {
		return nil, err
	}
	return p.exposeSession(s), nil
}

func (p *Core) Resume(ctx context.Context, options agent.ResumeOptions) (agent.Session, error) {
	return p.ResumeWithOptions(ctx, options, SessionOptions{})
}

// ResumeWithOptions starts Pi for an exact persisted session with new settings.
func (p *Core) ResumeWithOptions(ctx context.Context, options agent.ResumeOptions, piOptions SessionOptions) (agent.Session, error) {
	s, err := p.resume(ctx, options, piOptions, nil)
	if err != nil {
		return nil, err
	}
	return p.exposeSession(s), nil
}

func (p *Core) resume(ctx context.Context, options agent.ResumeOptions, piOptions SessionOptions, history *agent.HistorySource) (*session, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	return p.attach(ctx, options.OpenOptions, piOptions, options.SessionID, telemetry.Resume, history)
}

func (p *Core) attach(ctx context.Context, options agent.OpenOptions, piOptions SessionOptions, resumeID string, op telemetry.Operation, history *agent.HistorySource) (_ *session, err error) {
	ctx, observation := p.telemetry.Begin(ctx, op)
	defer func() { observation.End("", err) }()
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if err := validateOptions(options); err != nil {
		return nil, err
	}
	extensionConfig, err := makeSessionExtensionConfig(options, piOptions)
	if err != nil {
		return nil, err
	}
	mcpServers, err := sessionMCPServers(options)
	if err != nil {
		return nil, err
	}
	extensionConfig.MCPServers = mcpServers
	extensionConfig.Inject = p.config.EnableInject
	provider := p.config.Provider
	if options.Config.Model == "" {
		provider = ""
	}
	attached, err := p.leases.Open(ctx, func(ctx context.Context, _ struct{}) (*session, error) {
		if resumeID != "" && !p.claim(resumeID) {
			return nil, alreadyAttached()
		}
		var attached bool
		defer func() {
			if !attached && resumeID != "" {
				p.release(resumeID)
			}
		}()
		launch := pi.Options{
			Command: p.config.Launch.Executable, Args: p.config.Launch.Args, Env: p.processEnvironment(options.ProcessEnv),
			Cwd: cmp.Or(p.config.Launch.Dir, options.Cwd), Provider: provider, ResumeID: resumeID,
			Model: options.Config.Model, ThinkingLevel: options.Config.Effort,
			NoTools: options.Tools.RestrictLocal, AdditionalSystemPrompt: options.AdditionalSystemPrompt,
		}
		extension, err := materializeSessionExtension(extensionConfig)
		if err != nil {
			return nil, operationError(string(op), err)
		}
		if extension != nil {
			launch.ExtensionPaths = []string{extension.path}
		}
		if len(mcpServers) != 0 {
			launch.ExtensionPaths = append(launch.ExtensionPaths, "builtin:mcp", "builtin:codemode", "builtin:tool-search")
		}
		native, err := pi.Open(new(pirpc.Reader).Context(ctx), launch)
		if err != nil {
			return nil, operationError(string(op), errors.Join(err, extension.remove()))
		}
		if err := extension.check(ctx, native); err != nil {
			return nil, errors.Join(operationError(string(op), err), native.CloseAndDiscard(), extension.remove())
		}
		if options.Config.Effort != "" {
			if err := checkThinkingLevel(ctx, native, options.Config.Effort); err != nil {
				return nil, errors.Join(operationError(string(op), err), native.CloseAndDiscard(), extension.remove())
			}
		}
		if resumeID == "" && !p.claim(native.ID()) {
			return nil, errors.Join(alreadyAttached(), native.CloseAndDiscard(), extension.remove())
		}
		attached = true
		// newSession derives EffectiveTools.Elicitation from the verified extension.
		s := newSession(p, native, agent.EffectiveTools{
			RestrictLocal: options.Tools.RestrictLocal,
		}, extension, options.DisableNativeEvents)
		if history != nil {
			s.stream.EnableReplay(*history, historyreader.Events(s.ID(), s.readHistory))
		}
		s.startUsageSampling(ctx)
		return s, nil
	})
	if err != nil {
		return nil, err
	}
	// A process that exited during the handshake can finish observation immediately.
	// Register its lease before starting observation and its release hook.
	go attached.observe() //nolint:contextcheck // Observation loop runs for the session lifetime, not the open call.
	return attached, nil
}

func (p *Core) exposeSession(s *session) agent.Session {
	if p.config.EnableInject {
		return &injectSession{session: s}
	}
	return s
}

func (p *Core) processEnvironment(overlay map[string]string) processenv.Declaration {
	env := make([]string, 0, len(overlay))
	for _, key := range slices.Sorted(maps.Keys(overlay)) {
		env = append(env, key+"="+overlay[key])
	}
	return p.config.Launch.Env.WithOverrides(env...)
}

func (p *Core) claim(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.owners[id] {
		return false
	}
	p.owners[id] = true
	return true
}

func (p *Core) release(id string) {
	p.mu.Lock()
	delete(p.owners, id)
	p.mu.Unlock()
}

func alreadyAttached() error {
	return &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "session_already_attached", Message: "Pi session already has a live attachment"}
}

func validateOptions(o agent.OpenOptions) error {
	preset := o.PermissionPreset
	if preset == "" {
		preset = agent.DefaultPermissionPreset
	}
	switch {
	case o.Tools.DisableSubagents:
		return unsupported(agent.ErrorReasonDisableSubagentsUnsupported, "Pi cannot disable native subagent spawning through this adapter")
	case len(o.DynamicTools) > 0:
		return unsupported(agent.ErrorReasonDynamicToolsUnsupported, "Pi does not support Go dynamic tools")
	case preset != agent.PermissionPresetFullAccess:
		return unsupported("permission_preset_unsupported", "Pi supports only fullAccess")
	case len(o.AdditionalDirs) > 0:
		return unsupported(agent.ErrorReasonAdditionalDirsUnsupported, "Pi additional directories are unsupported")
	case len(o.ShellEnv) > 0 && (!shellEnvSupported() || o.Tools.RestrictLocal):
		return unsupported(agent.ErrorReasonShellEnvUnsupported, "Pi ShellEnv requires the local bash tool on macOS or Linux")
	}
	return validateThinkingLevel(o.Config.Effort)
}

func makeSessionExtensionConfig(options agent.OpenOptions, piOptions SessionOptions) (sessionExtensionConfig, error) {
	timeout := piOptions.InteractionTimeout
	if timeout < 0 || timeout > time.Duration(math.MaxInt32)*time.Millisecond || timeout%time.Millisecond != 0 {
		return sessionExtensionConfig{}, &agent.Error{
			Code: agent.ErrorInvalidArgument, Reason: "pi_interaction_timeout_invalid",
			Message: "Pi interaction timeout must be a nonnegative whole millisecond within the native timer range",
		}
	}
	if piOptions.ToolApproval && options.Tools.RestrictLocal {
		return sessionExtensionConfig{}, unsupported("pi_tool_approval_unavailable", "Pi tool approval requires local tools")
	}
	elicitation := options.Tools.Elicitation != nil && *options.Tools.Elicitation
	config := sessionExtensionConfig{ShellEnv: options.ShellEnv, ToolApproval: piOptions.ToolApproval, Elicitation: elicitation}
	if config.ToolApproval || config.Elicitation {
		if timeout == 0 {
			timeout = time.Minute
		}
		config.InteractionTimeoutMS = timeout.Milliseconds()
	}
	return config, nil
}

func unsupported(reason, msg string) error {
	return &agent.Error{Code: agent.ErrorUnsupported, Reason: reason, Message: msg}
}

func (p *Core) Wait(ctx context.Context) error { return p.leases.Wait(ctx) }
