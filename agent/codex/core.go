package agentcodex

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/codex"
	codextypes "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

var (
	_ agent.Core              = (*Core)(nil)
	_ agent.LocalProcessOwner = (*Core)(nil)
)

type attachmentStage uint8

const (
	checkingPermissions attachmentStage = iota
	preparingReplay
	injectingInstructions
)

// Core owns one Codex app-server connection shared by all of its sessions.
type Core struct {
	config          codex.ConnectionOptions
	child           *codex.StdioOptions
	configErr       error
	telemetry       telemetry.Telemetry
	dial            func(context.Context) (*codex.Client, error)
	experimentalAPI bool
	optOutMethods   []string
	leases          *corelease.Core[*codex.Client, *session]
	models          modelcatalog.Cache
	process         atomic.Pointer[localProcess]
	threadIDs       *sync.Map
	recoveries      recoveryQueue
}

// New constructs a Codex Core. No process or connection is created until
// Start succeeds.
func New(config Config) *Core {
	config.Initialize = cloneInitialize(config.Initialize)
	connection, child, configErr := freezeConnection(config)
	capabilities, _ := config.Initialize.Capabilities.Get()
	experimentalAPI := capabilities.ExperimentalAPI.ValueOr(false)
	optOutMethods, _ := capabilities.OptOutNotificationMethods.Get()
	core := &Core{
		config:          connection,
		child:           child,
		configErr:       configErr,
		telemetry:       telemetry.New("codex", config.TracerProvider, config.MeterProvider, config.Tracer),
		experimentalAPI: experimentalAPI,
		optOutMethods:   optOutMethods,
	}
	core.dial = core.connect
	if child != nil {
		core.dial = core.connectListener
	}
	var recovery *corelease.Recovery[*codex.Client, *session]
	switch connection.(type) {
	case codex.UnixOptions, codex.WebSocketOptions:
		core.threadIDs = new(sync.Map)
		recovery = &corelease.Recovery[*codex.Client, *session]{
			Timeout:        120 * time.Second,
			Retry:          retryConnection,
			CloseCandidate: (*codex.Client).Close,
			Discard: func(stale *session) error {
				return adapterError(agent.ErrorUnavailable, "attachment_lost", "Codex disconnected before attachment handoff", stale.native.Abort())
			},
		}
	}
	core.leases = corelease.NewShared[*codex.Client, *session](
		providerCapabilities(experimentalAPI),
		core.acquireClient,
		core.releaseClient,
		func(client *codex.Client) (<-chan struct{}, func() error) {
			return client.Done(), func() error {
				return adapterError(agent.ErrorUnavailable, agent.ErrorReasonCoreTerminated, "Codex connection terminated", client.Err())
			}
		},
		recovery,
	)
	return core
}

func retryConnection(err error) bool {
	if errors.Is(err, errListenerExited) {
		return false
	}
	if rejection, ok := errors.AsType[*codex.RPCError](err); ok {
		return rejection.Code != -32601 && rejection.Code != -32602
	}
	if handshake, ok := errors.AsType[interface {
		error
		HTTPStatusCode() int
	}](err); ok {
		return handshake.HTTPStatusCode() != 401 && handshake.HTTPStatusCode() != 403
	}
	return agent.CodeOf(err) != agent.ErrorInvalidArgument && !errors.Is(err, codex.ErrInvalidInput) && !errors.Is(err, codex.ErrUnsupportedConfiguration)
}

// Start acquires the single native connection owned by this Core.
func (p *Core) Start(ctx context.Context) (agent.Capabilities, error) {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Start)
	capabilities, reused, err := p.leases.Start(ctx)
	observation.EndLifecycle(reused, err)
	return capabilities, err
}

func (p *Core) connect(ctx context.Context) (*codex.Client, error) {
	switch options := p.config.(type) {
	case codex.StdioOptions:
		return codex.NewStdio(ctx, options)
	case codex.UnixOptions:
		return codex.NewUnix(ctx, options)
	case codex.WebSocketOptions:
		return codex.NewWebSocket(ctx, options)
	default:
		return nil, adapterError(agent.ErrorInvalidArgument, ErrorReasonCoreStartFailed, "Codex connection is required", nil)
	}
}

func (p *Core) acquireClient(ctx context.Context) (*codex.Client, error) {
	if p.configErr != nil {
		return nil, p.configErr
	}
	client, err := p.dial(ctx)
	if err != nil {
		if agent.CodeOf(err) == agent.ErrorInvalidArgument {
			return nil, err
		}
		if validation, ok := errors.AsType[*processenv.ValidationError](err); ok {
			return nil, adapterError(agent.ErrorInvalidArgument, agent.ErrorReasonEnvironmentInvalid, validation.Error(), err)
		}
		return nil, adapterError(
			agent.ErrorUnavailable,
			ErrorReasonCoreStartFailed,
			"start Codex app-server",
			err,
		)
	}
	if process, ok := client.LocalProcess(); ok {
		p.process.Store(&localProcess{native: process})
	}
	return client, nil
}

// Stop releases the Core-owned connection. It is terminal and succeeds
// idempotently after the first successful stop.
func (p *Core) Stop(ctx context.Context) error {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Stop)
	reused, err := p.leases.Stop(ctx)
	observation.EndLifecycle(reused, err)
	return err
}

func (p *Core) releaseClient(_ context.Context, client *codex.Client) error {
	p.models.Clear()
	if owner := p.process.Load(); owner != nil && owner.listener != nil {
		owner.listener.expected.Store(true)
		return nativeOperationError("stop_core", errors.Join(client.Close(), owner.listener.stop()))
	}
	return nativeOperationError("stop_core", client.Close())
}

// Open creates a native main session after the Core has started.
func (p *Core) Open(
	ctx context.Context,
	options agent.OpenOptions,
) (agent.Session, error) {
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	return p.OpenWithPermissions(ctx, options, Permissions{})
}

// OpenWithPermissions creates a native main session with the supplied
// per-thread permissions after the Core has started.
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
	if err := p.validateOpenOptions(options); err != nil {
		return nil, err
	}
	permissions, err = permissions.resolve(options.PermissionPreset)
	if err != nil {
		return nil, err
	}
	tools, config, err := p.openingConfiguration(options)
	if err != nil {
		return nil, err
	}
	created, err := p.attachSession(ctx, options, permissions, tools, codex.SessionOptions{
		Thread: codextypes.ThreadStartParams{
			ApprovalPolicy:        permissions.ApprovalPolicy,
			ApprovalsReviewer:     permissions.ApprovalsReviewer,
			Config:                config,
			Cwd:                   codextypes.Some(options.Cwd),
			DeveloperInstructions: developerInstructions(options.AdditionalSystemPrompt),
			DynamicTools:          encodeDynamicTools(options.DynamicTools),
			Model:                 optionalString(options.Config.Model),
			Permissions:           permissions.ProfileID,
			Sandbox:               permissions.Sandbox,
		},
	}, nil, false)
	if err != nil {
		return nil, err
	}
	return created, nil
}

// Resume restores an existing native main session. Saved turns in the native
// response are not converted into live events.
func (p *Core) Resume(
	ctx context.Context,
	options agent.ResumeOptions,
) (agent.Session, error) {
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	return p.ResumeWithPermissions(ctx, options, Permissions{})
}

// ResumeWithPermissions restores an existing native main session with the
// supplied per-thread permission overrides.
func (p *Core) ResumeWithPermissions(
	ctx context.Context,
	options agent.ResumeOptions,
	permissions Permissions,
) (agent.Session, error) {
	resumed, err := p.resume(ctx, options, permissions, nil)
	if err != nil {
		return nil, err
	}
	return resumed, nil
}

func (p *Core) resume(
	ctx context.Context,
	options agent.ResumeOptions,
	permissions Permissions,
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
	if err := p.validateOpenOptions(options.OpenOptions); err != nil {
		return nil, err
	}
	permissions, err = permissions.resolve(options.PermissionPreset)
	if err != nil {
		return nil, err
	}
	tools, config, err := p.openingConfiguration(options.OpenOptions)
	if err != nil {
		return nil, err
	}
	return p.attachSession(ctx, options.OpenOptions, permissions, tools, codex.SessionOptions{
		Resume: &codextypes.ThreadResumeParams{
			ApprovalPolicy:        permissions.ApprovalPolicy,
			ApprovalsReviewer:     permissions.ApprovalsReviewer,
			Config:                config,
			Cwd:                   codextypes.Some(options.Cwd),
			DeveloperInstructions: developerInstructions(options.AdditionalSystemPrompt),
			ExcludeTurns:          codextypes.Some(true),
			Model:                 optionalString(options.Config.Model),
			Permissions:           permissions.ProfileID,
			Sandbox:               permissions.Sandbox,
			ThreadID:              options.SessionID,
		},
	}, history, options.RequireUnarchived)
}

func (p *Core) attachSession(
	ctx context.Context,
	options agent.OpenOptions,
	permissions Permissions,
	tools agent.EffectiveTools,
	request codex.SessionOptions,
	history *replayAttachment,
	requireUnarchived bool,
) (*session, error) {
	dynamicTools := bindDynamicTools(options.DynamicTools)
	request.MCPServers = mcp.CloneServers(options.MCPServers)
	request.MCPFiles = options.MCPFiles
	resuming := request.Resume != nil
	operation := "open"
	if resuming {
		operation = "resume"
	}
	var process *localProcess
	var handoffErr error
	released := true
	var reservedID string
	reserveID := func(id string) error {
		if _, taken := p.threadIDs.LoadOrStore(id, struct{}{}); taken {
			if resuming {
				return nativeOperationError(operation, &codex.CallError{Method: "thread/resume", Dispatch: codex.NotSent, Cause: codex.ErrOwnershipConflict})
			}
			return nativeOperationError(operation, codex.ErrOwnershipConflict)
		}
		reservedID = id
		return nil
	}
	created, err := p.leases.Open(ctx, func(
		ctx context.Context,
		client *codex.Client,
	) (_ *session, err error) {
		if owner := p.process.Load(); owner != nil {
			if !owner.beginAttachment(client.Done()) {
				cause := client.Err()
				if cause == nil {
					cause = codex.ErrClosed
				}
				return nil, nativeOperationError(operation, cause)
			}
			process = owner
		}
		if p.threadIDs != nil && resuming {
			if err := reserveID(request.Resume.ThreadID); err != nil {
				return nil, err
			}
		}
		if ctx == nil {
			return nil, nativeOperationError(operation, codex.ErrInvalidInput)
		}
		if err := ctx.Err(); err != nil {
			return nil, nativeOperationError(operation, err)
		}
		request.Client = client
		request.ShellEnv = maps.Clone(options.ShellEnv)
		// Validate shell and MCP settings before any read or archive mutation.
		resolved, err := request.ResolveConfig()
		if err != nil {
			return nil, nativeOperationError(operation, err)
		}
		var before codextypes.Thread
		if resuming {
			before, err = beforeResume(ctx, client, request.Resume.ThreadID, options.Cwd, history, requireUnarchived)
			if err != nil {
				return nil, err
			}
		}
		resolved = resolveThreadFeatures(ctx, options.Cwd, options.Tools.DisableSubagents, resolved)
		released = false
		native, err := codex.Open(ctx, resolved)
		if err != nil {
			_, released = errors.AsType[*codex.ResumeReleasedError](err)
			if call, ok := errors.AsType[*codex.CallError](err); ok && (call.Method == "thread/start" || call.Method == "thread/resume") {
				_, rejected := errors.AsType[*codex.RPCError](call.Cause)
				released = released || call.Dispatch == codex.NotSent ||
					(!resuming && call.Method == "thread/start" && call.Dispatch == codex.Responded && rejected)
			}
			if errors.Is(err, codex.ErrAttachmentOutputLost) {
				handoffErr = codex.ErrAttachmentOutputLost
			}
			return nil, nativeOperationError(operation, err)
		}

		stage := checkingPermissions
		defer func() { //nolint:contextcheck // Native cleanup must outlive the operation context.
			if err != nil {
				discarded, confirmed, cleanupErr := native.AbortWithRelease()
				released = confirmed
				if discarded > 0 {
					handoffErr = codex.ErrAttachmentOutputLost
				}
				err = attachmentError(stage, err, cleanupErr)
			}
		}()
		if p.threadIDs != nil && !resuming {
			if err := reserveID(native.ThreadID()); err != nil {
				return nil, err
			}
		}
		if history == nil && before.SessionID != "" {
			response, ok := native.ResumeResponse()
			if !ok || response.Thread.SessionID != before.SessionID || response.Thread.CreatedAt != before.CreatedAt {
				return nil, errors.New("codex: resume changed session identity")
			}
		}
		if options.PermissionPreset != "" && !permissions.confirmed(native, resuming) {
			return nil, adapterError(agent.ErrorNativeRejected, ErrorReasonPermissionPresetMismatch,
				"Codex did not confirm the requested approval and sandbox settings", nil)
		}
		created := newSession(p, native, tools, dynamicTools, process, options.DisableNativeEvents) //nolint:contextcheck // Session teardown runs on session lifetime, not open ctx.
		created.serverInfo = client.ServerInfo()
		if p.threadIDs != nil {
			created.client = client
			created.recovery = recoveryOptions(resolved, native)
		}
		if history != nil {
			stage = preparingReplay
			if err := history.afterResume(ctx, created); err != nil {
				return nil, err
			}
		}
		if text := options.AdditionalSystemPrompt; resuming && text != "" {
			stage = injectingInstructions
			if err := appendResumeInstructions(ctx, native, text); err != nil {
				return nil, nativeOperationError(operation, err)
			}
		}
		return created, nil
	})
	if err != nil {
		if reservedID != "" {
			p.threadIDs.Delete(reservedID)
		}
		if process != nil {
			process.finishAttachment(handoffErr)
		}
		return nil, &agent.OpenFailure{Cause: err, Released: released}
	}
	created.start() //nolint:contextcheck // Observation loop runs for the session lifetime, not the open call.
	return created, nil
}

func attachmentError(stage attachmentStage, cause, abortErr error) error {
	switch stage {
	case checkingPermissions:
		if abortErr != nil {
			return errors.Join(cause, nativeOperationError("close", abortErr))
		}
	case preparingReplay:
		if abortErr != nil {
			return adapterError(agent.ErrorOutcomeUnknown, agent.ErrorReasonForCode("close", agent.ErrorOutcomeUnknown),
				"failed to release resumed Codex session", errors.Join(cause, abortErr))
		}
	case injectingInstructions:
		return errors.Join(cause, abortErr)
	}
	return cause
}

// NativeClient returns the Core-owned native connection while the Core
// is active. Callers must not close it or invoke methods that create, attach,
// resume, control, or answer sessions; only read-only native queries are allowed.
// The concrete return type preserves the design's native escape hatch; callers
// that need a compile-time restriction must bind it to a query-only interface.
func (p *Core) NativeClient() (*codex.Client, error) {
	return p.leases.Resource()
}

func providerCapabilities(experimentalAPI bool) agent.Capabilities {
	return agent.Capabilities{
		Prompt: &agent.PromptCapabilities{
			Image:        true,
			Audio:        true,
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
			Elicitation:   experimentalAPI,
			DynamicTools:  experimentalAPI,
			RestrictLocal: true,
		},
		InjectEnv: &agent.InjectEnvCapabilities{Shell: true},
		Trace:     &agent.TraceCapabilities{Prompt: true},
	}
}

func effectiveTools(
	tools agent.ToolOptions,
	experimentalAPI bool,
) agent.EffectiveTools {
	return agent.EffectiveTools{
		Elicitation:   tools.ElicitationEnabled() && experimentalAPI,
		RestrictLocal: tools.RestrictLocal,
	}
}

func (p *Core) openingConfiguration(
	options agent.OpenOptions,
) (
	agent.EffectiveTools,
	codextypes.Optional[map[string]json.RawMessage],
	error,
) {
	tools := effectiveTools(options.Tools, p.experimentalAPI)
	config, err := threadConfig(tools, options.Config.Effort)
	if err != nil {
		return tools, codextypes.Optional[map[string]json.RawMessage]{}, adapterError(
			agent.ErrorInvalidArgument,
			ErrorReasonSessionConfigNotEncodable,
			"encode Codex session configuration",
			err,
		)
	}
	return tools, config, nil
}

func threadConfig(
	tools agent.EffectiveTools,
	effort string,
) (codextypes.Optional[map[string]json.RawMessage], error) {
	config := make(map[string]json.RawMessage, 5)
	if !tools.Elicitation {
		config["tools.experimental_request_user_input.enabled"] = json.RawMessage("false")
	}
	if tools.RestrictLocal {
		config["features.shell_tool"] = json.RawMessage("false")
		config["features.view_image"] = json.RawMessage("false")
		config["features.image_generation"] = json.RawMessage("false")
	}
	if effort != "" {
		encoded, err := json.Marshal(effort)
		if err != nil {
			return codextypes.Optional[map[string]json.RawMessage]{}, err
		}
		config["model_reasoning_effort"] = encoded
	}
	if len(config) == 0 {
		return codextypes.Optional[map[string]json.RawMessage]{}, nil
	}
	return codextypes.Some(config), nil
}

// Codex restores the existing model-visible developer context on resume.
// developerInstructions sets the new thread config but may leave that context
// intact. Append the explicit option as a native developer message before any
// resumed input so it also reaches the current context window.
func appendResumeInstructions(ctx context.Context, session *codex.Session, text string) error {
	item, err := json.Marshal(map[string]any{
		"type": "message",
		"role": "developer",
		"content": []map[string]string{{
			"type": "input_text",
			"text": text,
		}},
	})
	if err != nil {
		return err
	}
	return session.Inject(ctx, []json.RawMessage{item})
}

func developerInstructions(value string) codextypes.Optional[string] {
	if value == "" {
		return codextypes.Optional[string]{}
	}
	return codextypes.Some(value)
}

func (p *Core) validateOpenOptions(options agent.OpenOptions) error {
	if len(options.DynamicTools) != 0 && !p.experimentalAPI {
		return adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonDynamicToolsUnsupported,
			"Codex dynamic tools require experimentalApi initialization",
			nil,
		)
	}
	if len(options.ProcessEnv) != 0 {
		return adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonProcessEnvUnsupported,
			"Codex Session process environment is not supported",
			nil,
		)
	}
	if len(options.AdditionalDirs) != 0 {
		return adapterError(
			agent.ErrorUnsupported,
			agent.ErrorReasonAdditionalDirsUnsupported,
			"Codex additional directories are not supported by this adapter",
			nil,
		)
	}
	return nil
}

func (p *Core) sessionClosed(session *session) {
	if p.threadIDs != nil {
		p.threadIDs.Delete(session.ID())
	}
	p.leases.SessionClosed(session)
}

func (p *Core) Wait(ctx context.Context) error { return p.leases.Wait(ctx) }
