package agentclaude

import (
	"cmp"
	"context"
	"errors"
	"os"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/claudecontrol"
	"github.com/zoumo/agent-sdk-go/internal/uuidv4"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

var _ agent.Core = (*Core)(nil)

const defaultInitializeWait = 60 * time.Second

// Core owns the lifecycle of the Claude sessions it creates. Each Claude
// session owns its native CLI process.
type Core struct {
	config          Config
	telemetry       telemetry.Telemetry
	streams         streamFactory
	newSessionID    func() (string, error)
	newSubmissionID func() (string, error)
	leases          *corelease.Core[struct{}, *session]
	models          modelcatalog.Cache
}

type streamOpen struct {
	Transport claude.StreamTransport
	Workspace string
	Env       []string
	Started   func(*claude.Session)
}

type streamFactory func(context.Context, claude.SessionOptions) (streamOpen, error)

// New constructs a Claude Core without starting a native process.
func New(config Config) *Core {
	core := &Core{
		config:          cloneConfig(config),
		telemetry:       telemetry.New("claude", config.TracerProvider, config.MeterProvider, config.Tracer),
		newSubmissionID: uuidv4.New,
	}
	core.leases = corelease.New[struct{}, *session](
		providerCapabilities(),
		func(context.Context) (struct{}, error) {
			return struct{}{}, nativeOperationError("start", core.config.Launch.Env.Validate())
		},
		func(context.Context, struct{}) error {
			core.models.Clear()
			return nil
		},
	)
	return core
}

// Start marks this Core ready to open sessions.
func (p *Core) Start(ctx context.Context) (agent.Capabilities, error) {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Start)
	capabilities, reused, err := p.leases.Start(ctx)
	observation.EndLifecycle(reused, err)
	return capabilities, err
}

// Stop rejects shutdown while an operation is using the Core or a session is open.
func (p *Core) Stop(ctx context.Context) error {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Stop)
	reused, err := p.leases.Stop(ctx)
	observation.EndLifecycle(reused, err)
	return err
}

// Open creates a new Claude session and binds it to the claimed working
// directory before returning. The CLI assigns the native identity, so the
// returned Session is usable before any user input.
func (p *Core) Open(
	ctx context.Context,
	options agent.OpenOptions,
) (agent.Session, error) {
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	return p.OpenWithPermissions(ctx, options, Permissions{})
}

// OpenWithPermissions creates a Claude session with the supplied native
// permission options.
func (p *Core) OpenWithPermissions(
	ctx context.Context,
	options agent.OpenOptions,
	permissions Permissions,
) (_ agent.Session, err error) {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Open)
	defer func() {
		err = corelease.OpenError(err)
		observation.End("", err)
	}()
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if err := validateOpenOptions(options); err != nil {
		return nil, err
	}
	permissions, err = permissions.resolve(options.PermissionPreset, "open")
	if err != nil {
		return nil, err
	}
	mcpServers, err := claudeMCPServers(options.MCPServers)
	if err != nil {
		return nil, err
	}
	env, err := p.effectiveProcessEnvironment(options.Cwd, options.ProcessEnv)
	if err != nil {
		return nil, err
	}
	created, err := p.openLifecycle(ctx, func(ctx context.Context) (*session, error) {
		if p.newSessionID == nil {
			return p.openNativeSession(ctx, options, permissions, nativeAttachment{claim: true}, mcpServers, env, nil)
		}
		sessionID, err := p.newSessionID()
		if err != nil || sessionID == "" {
			return nil, adapterError(
				agent.ErrorUnavailable,
				ErrorReasonSessionIDFailed,
				"create Claude native session identity",
				err,
			)
		}
		return p.openNativeSession(ctx, options, permissions, nativeAttachment{sessionID: sessionID}, mcpServers, env, nil)
	})
	if err != nil {
		return nil, err
	}
	return created, nil
}

// Resume confirms the supported CLI version and saved transcript before launch,
// then restores the requested session after a read-only native get_status probe
// confirms its identity and working directory.
func (p *Core) Resume(
	ctx context.Context,
	options agent.ResumeOptions,
) (agent.Session, error) {
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	return p.ResumeWithPermissions(ctx, options, Permissions{})
}

// ResumeWithPermissions resumes a Claude session in a new process with the
// supplied native permission options.
func (p *Core) ResumeWithPermissions(
	ctx context.Context,
	options agent.ResumeOptions,
	permissions Permissions,
) (agent.Session, error) {
	resumed, err := p.resume(ctx, options, permissions, nil, nil)
	if err != nil {
		return nil, err
	}
	return resumed, nil
}

// ResumeWithSystemPromptSnapshot sets the native snapshot policy at launch and
// initialization for this attachment. False requests a fresh render with
// options.AdditionalSystemPrompt. Use Resume to inherit the Core's policy.
func (p *Core) ResumeWithSystemPromptSnapshot(
	ctx context.Context,
	options agent.ResumeOptions,
	snapshot bool,
) (agent.Session, error) {
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	resumed, err := p.resume(ctx, options, Permissions{}, &snapshot, nil)
	if err != nil {
		return nil, err
	}
	return resumed, nil
}

func (p *Core) resume(
	ctx context.Context,
	options agent.ResumeOptions,
	permissions Permissions,
	systemPromptSnapshot *bool,
	history *replayAttachment,
) (_ *session, err error) {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Resume)
	defer func() {
		err = corelease.OpenError(err)
		observation.End("", err)
	}()
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if err := validateOpenOptions(options.OpenOptions); err != nil {
		return nil, err
	}
	permissions, err = permissions.resolve(options.PermissionPreset, "resume")
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		return nil, adapterError(
			agent.ErrorInvalidArgument,
			ErrorReasonNilContext,
			"resume context is required",
			nil,
		)
	}
	mcpServers, err := claudeMCPServers(options.MCPServers)
	if err != nil {
		return nil, err
	}
	env, err := p.effectiveProcessEnvironment(options.Cwd, options.ProcessEnv)
	if err != nil {
		return nil, err
	}
	return p.openLifecycle(ctx, func(ctx context.Context) (*session, error) {
		return p.openNativeSession(
			ctx,
			options.OpenOptions,
			permissions,
			nativeAttachment{resumeID: options.SessionID, systemPromptSnapshot: systemPromptSnapshot},
			mcpServers,
			env,
			history,
		)
	})
}

func (p *Core) openLifecycle(
	ctx context.Context,
	open func(context.Context) (*session, error),
) (*session, error) {
	created, err := p.leases.Open(ctx, func(
		ctx context.Context,
		_ struct{},
	) (*session, error) {
		return open(ctx)
	})
	if err != nil {
		return nil, err
	}
	created.start() //nolint:contextcheck // Observation loop runs for the session lifetime, not the open call.
	return created, nil
}

type nativeAttachment struct {
	resumeID             string
	sessionID            string
	claim                bool
	systemPromptSnapshot *bool
}

func (p *Core) openNativeSession(
	ctx context.Context,
	options agent.OpenOptions,
	permissions Permissions,
	attachment nativeAttachment,
	mcpServers []mcp.Server,
	env []string,
	history *replayAttachment,
) (*session, error) {
	nativeOptions := p.nativeOptions(
		options.Cwd,
		attachment.resumeID,
		options.Tools,
		mcpServers,
		options.Config,
	)
	nativeOptions.MCPFiles = options.MCPFiles
	nativeOptions.SessionID = attachment.sessionID
	nativeOptions.ClaimSession = attachment.claim
	nativeOptions.Env = processenv.Complete(env)
	if options.Tools.DisableSubagents {
		nativeOptions.DisallowedTools = append(nativeOptions.DisallowedTools, "Agent", "Task", "Workflow")
	}
	nativeOptions.AppendSystemPrompt = options.AdditionalSystemPrompt
	nativeOptions.PermissionMode = permissions.PermissionMode
	nativeOptions.AllowDangerouslySkipPermissions = permissions.AllowDangerouslySkipPermissions
	nativeOptions.Sandbox = permissions.Sandbox
	if attachment.systemPromptSnapshot != nil {
		nativeOptions.SystemPromptSnapshot = attachment.systemPromptSnapshot
		initialize := initializeOptionsForAttachment(nativeOptions.Initialize)
		initialize.SystemPromptSnapshot = attachment.systemPromptSnapshot
		nativeOptions.Initialize = &initialize
	}
	if err := configureDynamicTools(&nativeOptions, options.DynamicTools); err != nil {
		return nil, err
	}
	prepared, err := claude.PrepareMCP(claude.SessionOptions(nativeOptions))
	if err != nil {
		return nil, nativeOperationError("open", err)
	}
	var resume *resumeAttempt
	if attachment.resumeID != "" {
		resume, err = p.prepareResume(ctx, agent.ResumeOptions{
			SessionID: attachment.resumeID, OpenOptions: options,
		}, prepared.Env.Entries())
		if err != nil {
			return nil, err
		}
	}
	if history != nil {
		if err := history.prepare(ctx, resume.target); err != nil {
			return nil, err
		}
	}
	var stream *streamOpen
	if p.streams != nil {
		opened, err := p.streams(ctx, prepared)
		if err != nil {
			return nil, nativeOperationError("open", err)
		}
		stream = &opened
	}
	if stream != nil {
		if stream.Workspace != "" {
			prepared.WorkDir = stream.Workspace
		}
		if stream.Env != nil {
			prepared.Env = processenv.Complete(stream.Env)
		}
	}
	var native *claude.Session
	nativeCtx := claudecontrol.WithLiveProjection(ctx, !options.DisableNativeEvents)
	if stream == nil {
		native, err = claude.Open(nativeCtx, prepared)
	} else {
		native, err = claude.OpenStreams(nativeCtx, prepared, stream.Transport)
	}
	if err != nil {
		_, released := errors.AsType[*claude.OpenReleasedError](err)
		cause := permissionOpenError(err)
		if isResumeStagingLimit(err) {
			cause = resumeStagingError()
		}
		if errors.Is(err, claude.ErrResumeRejected) {
			cause = resumeRejectedError()
		}
		return nil, &agent.OpenFailure{Cause: cause, Released: released}
	}
	if stream != nil && stream.Started != nil {
		stream.Started(native)
	}
	if options.PermissionPreset != "" {
		checkContext, cancel := waitForInitContext(ctx, p.config.InitializeTimeout)
		err := permissions.confirm(checkContext, native)
		cancel()
		if err != nil {
			if isResumeStagingLimit(native.Err()) {
				return nil, abortResumeAfterFailure(native, resumeStagingError())
			}
			if errors.Is(err, claude.ErrResumeRejected) || errors.Is(native.Err(), claude.ErrResumeRejected) {
				return nil, abortResumeAfterFailure(native, resumeRejectedError())
			}
			return nil, abortAfterOpenFailure(native, err)
		}
	}
	var (
		buffered []claude.Received
		target   *resumeTarget
	)
	if resume != nil {
		initContext, cancelInit := waitForInitContext(ctx, p.config.InitializeTimeout)
		err = native.ProbeIdentity(initContext)
		if err == nil {
			buffered, target, err = waitForResumeIdentity(initContext, native, resume.target)
		} else if errors.Is(err, claude.ErrResumeRejected) {
			err = resumeRejectedError()
		} else {
			code, reason := agent.ErrorUnavailable, ErrorReasonResumeIdentityWaitFailed
			if errors.Is(err, claude.ErrProtocol) {
				code, reason = agent.ErrorNativeRejected, ErrorReasonResumeIdentityMismatch
			}
			err = adapterError(code, reason, "query Claude resume identity", nil)
		}
		cancelInit()
	}
	if err != nil {
		if isResumeStagingLimit(err) || isResumeStagingLimit(native.Err()) {
			err = resumeStagingError()
		}
		return nil, abortResumeAfterFailure(native, err)
	}
	if resume != nil {
		if err := resume.target.verifyPostcheck(ctx); err != nil {
			return nil, abortAfterOpenFailure(native, err)
		}
	}
	identity := attachment.sessionID
	if resume != nil {
		identity = resume.target.sessionID
	}
	if identity == "" && native != nil {
		identity, _ = native.SessionID()
	}
	created, err := newSession( //nolint:contextcheck // Session background rejection uses session lifetime, not open ctx.
		p,
		native,
		identity,
		options.Tools,
		buffered,
		target,
		history,
		options.DisableNativeEvents,
	)
	if err != nil {
		return nil, abortAfterOpenFailure(native, err)
	}
	return created, nil
}

func (p *Core) sessionClosed(closed *session) {
	p.leases.SessionClosed(closed)
}

func providerCapabilities() agent.Capabilities {
	return agent.Capabilities{
		Prompt: &agent.PromptCapabilities{
			Image:        true,
			Resource:     true,
			ResourceLink: true,
		},
		Permissions: &agent.PermissionCapabilities{
			ApprovalRequest: true,
			Presets: &agent.PermissionPresetCapabilities{
				FullAccess:   true,
				ManualReview: true,
				AutoReview:   true,
			},
		},
		Elicitation: &agent.ElicitationCapabilities{
			Form: true,
			URL:  true,
		},
		Tools: &agent.ToolCapabilities{
			Elicitation:   true,
			RestrictLocal: true,
			DynamicTools:  true,
		},
		InjectEnv: &agent.InjectEnvCapabilities{Process: true},
		Trace:     &agent.TraceCapabilities{Prompt: true},
	}
}

func (p *Core) nativeOptions(
	workDir string,
	resumeID string,
	tools agent.ToolOptions,
	mcpServers []mcp.Server,
	sessionConfig agent.SessionConfig,
) claude.Options {
	config := p.config
	options := claude.Options{
		CLIPath: config.Launch.Executable,
		WorkDir: cmp.Or(config.Launch.Dir, workDir), Args: config.Launch.Args,
		MCPServers:         mcpServers,
		ReceiveElicitation: true,
		Model:              sessionConfig.Model,
		Effort:             sessionConfig.Effort,
		Initialize:         config.Initialize,
		ResumeID:           resumeID,
		ChildDetailPolicy:  config.ChildDetailPolicy,
		Subagents:          config.Subagents,
		Env:                config.Launch.Env,
		InitializeTimeout:  config.InitializeTimeout,
		ShutdownTimeout:    config.ShutdownTimeout,
		Limits:             config.Limits,
	}
	if !tools.ElicitationEnabled() {
		options.DisallowedTools = []string{"AskUserQuestion"}
	}
	if tools.RestrictLocal {
		options.DisallowedTools = append(options.DisallowedTools,
			"Bash", "PowerShell", "Read", "Glob", "Grep", "Write", "Edit",
			"NotebookEdit", "EnterWorktree", "ExitWorktree",
		)
	}
	return options
}

func validateOpenOptions(options agent.OpenOptions) error {
	if len(options.DynamicTools) > 0 {
		for _, server := range options.MCPServers {
			if server.Name == dynamicToolsServerName {
				return dynamicToolsServerConflict()
			}
		}
	}
	if len(options.ShellEnv) != 0 {
		return adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonShellEnvUnsupported,
			"Claude Session shell environment is not supported",
			nil,
		)
	}
	if len(options.AdditionalDirs) != 0 {
		return adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonAdditionalDirsUnsupported,
			"Claude additional directories are not supported by this adapter",
			nil,
		)
	}
	return nil
}

func waitForInitContext(
	ctx context.Context,
	timeout time.Duration,
) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = defaultInitializeWait
	}
	return context.WithTimeout(ctx, timeout)
}

func isResumeStagingLimit(err error) bool {
	limit, ok := errors.AsType[*claude.ResourceLimitError](err)
	return ok && limit.Resource == claudecontrol.ResumeStaging
}

func resumeStagingError() error {
	return adapterError(
		agent.ErrorResourceExhausted,
		ErrorReasonInitializeBufferExhausted,
		"Claude init staging exceeded its limit",
		nil,
	)
}

func abortAfterOpenFailure(native *claude.Session, cause error) error {
	// No caller will receive this Session to drain the native queue.
	released, closeErr := native.AbortWithRelease()
	if closeErr != nil {
		cause = errors.Join(cause, nativeOperationError("close", closeErr))
	}
	return &agent.OpenFailure{Cause: cause, Released: released}
}

func sameDirectory(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	leftInfo, leftErr := os.Stat(left)
	rightInfo, rightErr := os.Stat(right)
	if leftErr != nil || rightErr != nil || !leftInfo.IsDir() || !rightInfo.IsDir() {
		return false
	}
	return os.SameFile(leftInfo, rightInfo)
}

func (p *Core) Wait(ctx context.Context) error { return p.leases.Wait(ctx) }
