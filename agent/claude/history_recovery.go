package agentclaude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/agent/internal/historyreader"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/claudecontrol"
	"github.com/zoumo/agent-sdk-go/mcp"
	"github.com/zoumo/agent-sdk-go/processenv"
)

var _ agent.CoverageCore = (*Core)(nil)

type recoverableSession struct{ *session }

func (s *recoverableSession) Coverage() agent.HistoryCoverageReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.coverage == nil {
		return agent.HistoryCoverageReport{Status: agent.HistoryCoverageUnknown}
	}
	return s.coverage.Clone()
}

// ResumeWithCoverage attaches to a saved Claude session, buffers live events
// before reading history, verifies full-file stability back to the optional
// anchor UUID (or full rebuild when absent), merges buffered live events, and
// reports explicit coverage or gaps. Ordinary Core.Resume never claims
// completeness.
func (p *Core) ResumeWithCoverage(ctx context.Context, options agent.RecoveryOptions) (_ agent.RecoverableSession, err error) {
	ctx, observation := p.telemetry.Begin(ctx, telemetry.Resume)
	defer func() {
		err = corelease.OpenError(err)
		observation.End("", err)
	}()
	if options.PermissionPreset == "" {
		options.PermissionPreset = agent.DefaultPermissionPreset
	}
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if err := validateOpenOptions(options.OpenOptions); err != nil {
		return nil, err
	}
	permissions, err := (Permissions{}).resolve(options.PermissionPreset, "resume")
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
	created, err := p.openLifecycle(ctx, func(ctx context.Context) (*session, error) {
		return p.openCoverageSession(ctx, options, permissions, mcpServers, env)
	})
	if err != nil {
		return nil, err
	}
	return &recoverableSession{created}, nil
}

func (p *Core) openCoverageSession(
	ctx context.Context,
	options agent.RecoveryOptions,
	permissions Permissions,
	mcpServers []mcp.Server,
	env []string,
) (*session, error) {
	nativeOptions := p.nativeOptions(
		options.Cwd,
		options.SessionID,
		options.Tools,
		mcpServers,
		options.Config,
	)
	nativeOptions.MCPFiles = options.MCPFiles
	nativeOptions.Env = processenv.Complete(env)
	if options.Tools.DisableSubagents {
		nativeOptions.DisallowedTools = append(nativeOptions.DisallowedTools, "Agent", "Task", "Workflow")
	}
	nativeOptions.AppendSystemPrompt = options.AdditionalSystemPrompt
	nativeOptions.PermissionMode = permissions.PermissionMode
	nativeOptions.AllowDangerouslySkipPermissions = permissions.AllowDangerouslySkipPermissions
	nativeOptions.Sandbox = permissions.Sandbox
	if err := configureDynamicTools(&nativeOptions, options.DynamicTools); err != nil {
		return nil, err
	}
	prepared, err := claude.PrepareMCP(claude.SessionOptions(nativeOptions))
	if err != nil {
		return nil, nativeOperationError("resume", err)
	}
	resume, err := p.prepareResume(ctx, options.ResumeOptions, prepared.Env.Entries())
	if err != nil {
		return nil, err
	}

	var stream *streamOpen
	if p.streams != nil {
		opened, err := p.streams(ctx, prepared)
		if err != nil {
			return nil, nativeOperationError("resume", err)
		}
		stream = &opened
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
			if errors.Is(err, claude.ErrResumeRejected) || errors.Is(native.Err(), claude.ErrResumeRejected) {
				return nil, abortResumeAfterFailure(native, resumeRejectedError())
			}
			return nil, abortAfterOpenFailure(native, err)
		}
	}
	initContext, cancelInit := waitForInitContext(ctx, p.config.InitializeTimeout)
	err = native.ProbeIdentity(initContext)
	var (
		buffered []claude.Received
		target   *resumeTarget
	)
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
	if err != nil {
		return nil, abortResumeAfterFailure(native, err)
	}
	if err := resume.target.verifyPostcheck(ctx); err != nil {
		return nil, abortAfterOpenFailure(native, err)
	}

	// Build session without pushing buffered live events yet so retained
	// history events are ordered before buffered live continuation.
	created, err := newSession( //nolint:contextcheck // Session background rejection uses session lifetime, not open ctx.
		p,
		native,
		resume.target.sessionID,
		options.Tools,
		nil,
		target,
		nil,
		options.DisableNativeEvents,
	)
	if err != nil {
		return nil, abortAfterOpenFailure(native, err)
	}
	created.configDir = target.configDir
	created.userArgs = inspectClaudeUserArgs(p.config)
	created.replayUserMessages = created.userArgs.effectiveReplay()

	report, retained := readClaudeCoverage(ctx, target, options.Anchor)
	created.mu.Lock()
	created.coverage = &report
	created.mu.Unlock()

	var toPush []agent.Event
	if len(retained) > 0 {
		toPush = append(toPush, retained...)
	}
	if report.Status != agent.HistoryCoverageComplete {
		gap, gapErr := (eventenvelope.Envelope{SessionID: created.ID()}).Event(
			"",
			agent.SessionErrorPayload{
				Message: "history coverage could not be verified: " + report.GapReason,
				Reason:  "history_coverage_gap",
			},
			time.Now().UTC(),
			map[string]any{
				"claude": map[string]any{
					"gapReason": report.GapReason,
					"gapDetail": report.GapDetail,
					"configDir": target.configDir,
				},
			},
		)
		if gapErr == nil {
			toPush = append(toPush, gap)
		}
	}
	for _, received := range buffered {
		events, projErr := created.projectReceived(received)
		if projErr != nil {
			return nil, abortAfterOpenFailure(native, projErr)
		}
		toPush = append(toPush, events...)
	}
	if len(toPush) > 0 {
		if err := created.pushEvents(toPush); err != nil {
			return nil, abortAfterOpenFailure(native, adapterError(
				agent.ErrorUnavailable,
				agent.ErrorReasonEventDeliveryFailed,
				"deliver Claude coverage and buffered events",
				err,
			))
		}
	}
	return created, nil
}

func readClaudeCoverage(
	ctx context.Context,
	target *resumeTarget,
	anchor *agent.HistoryCoverageAnchor,
) (agent.HistoryCoverageReport, []agent.Event) {
	evidence, _ := json.Marshal(HistorySource{
		ID: target.sessionID, Cwd: target.cwd, ConfigDir: target.configDir, Path: target.path,
	})
	report := agent.HistoryCoverageReport{
		Status: agent.HistoryCoverageGap,
		Source: agent.HistorySource{
			SessionID: target.sessionID, Scope: agent.HistoryMainSession, Native: evidence,
		},
	}
	if anchor != nil {
		copied := *anchor
		report.Anchor = &copied
		if copied.SessionID != "" && copied.SessionID != target.sessionID {
			report.GapReason = "anchor_session_mismatch"
			report.GapDetail = "saved anchor belongs to a different native session"
			return report, nil
		}
		if copied.SourceDomain != "" && copied.SourceDomain != target.configDir {
			report.GapReason = "anchor_domain_mismatch"
			report.GapDetail = "saved anchor belongs to a different configDir"
			return report, nil
		}
	}

	h := replayAttachment{target: target}
	first, firstInfo, err := h.scan(ctx, nil)
	if err != nil {
		report.GapReason = claudeCoverageGapReason(err)
		report.GapDetail = err.Error()
		return report, nil
	}
	second, _, err := h.scan(ctx, firstInfo)
	if err != nil {
		report.GapReason = claudeCoverageGapReason(err)
		report.GapDetail = err.Error()
		return report, nil
	}
	if first.Coverage != second.Coverage ||
		!slices.EqualFunc(first.Messages, second.Messages, func(a, b claude.SessionMessage) bool {
			return bytes.Equal(a.Raw, b.Raw)
		}) {
		report.GapReason = "transcript_drifted"
		report.GapDetail = "retained transcript changed between verification reads"
		return report, nil
	}

	messages := first.Messages
	if anchor != nil && anchor.RecordUUID != "" {
		found := -1
		for i, m := range messages {
			if m.UUID == anchor.RecordUUID {
				found = i
				break
			}
		}
		if found < 0 {
			report.GapReason = "anchor_lost"
			report.GapDetail = "saved anchor UUID was not found in retained transcript"
			return report, nil
		}
		messages = messages[found:]
	} else {
		report.Rebuilt = true
	}

	var events []agent.Event
	env := eventenvelope.Envelope{SessionID: target.sessionID}
	tools := make(retainedTools)
	consume := func(_ context.Context, r historyreader.Record) error {
		if r.Meta == nil {
			r.Meta = make(map[string]any)
		}
		if cm, ok := r.Meta["claude"].(map[string]any); ok {
			cm["configDir"] = target.configDir
			cm["origin"] = "recovery"
			annotateClaudeHistoryUserMeta(r.Native, r.Payload, cm)
		}
		eventTime := time.Now().UTC()
		if r.Time != nil {
			eventTime = *r.Time
		}
		ev, evErr := env.Event(r.ItemID, r.Payload, eventTime, r.Meta)
		if evErr != nil {
			return evErr
		}
		events = append(events, ev)
		return nil
	}
	// Run tool_use tracking over all messages up to the anchor first so
	// tool_result blocks after the anchor keep their identity.
	if anchor != nil && anchor.RecordUUID != "" {
		for _, m := range first.Messages[:len(first.Messages)-len(messages)] {
			_ = tools.deliver(ctx, m, func(context.Context, historyreader.Record) error { return nil })
		}
	}
	for _, m := range messages {
		if err := tools.deliver(ctx, m, consume); err != nil {
			report.GapReason = "projection_failed"
			report.GapDetail = err.Error()
			return report, nil
		}
	}

	report.Status = agent.HistoryCoverageComplete
	if len(first.Messages) > 0 {
		last := first.Messages[len(first.Messages)-1]
		report.NextAnchor = &agent.HistoryCoverageAnchor{
			SourceDomain: target.configDir,
			SessionID:    target.sessionID,
			RecordUUID:   last.UUID,
		}
	} else if anchor != nil {
		copied := *anchor
		report.NextAnchor = &copied
	}
	return report, events
}

func claudeCoverageGapReason(err error) string {
	var qerr *claude.SessionQueryError
	if errors.As(err, &qerr) && qerr.Kind != "" {
		return qerr.Kind
	}
	return "transcript_read_failed"
}

func annotateClaudeHistoryUserMeta(raw json.RawMessage, payload agent.Payload, cm map[string]any) {
	msg, ok := payload.(agent.UserMessage)
	if !ok {
		return
	}
	var env struct {
		IsSynthetic *bool `json:"isSynthetic"`
		Origin      *struct {
			Kind string `json:"kind"`
		} `json:"origin"`
		UserMessageUUID *string `json:"user_message_uuid"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &env) == nil {
		if env.IsSynthetic != nil && *env.IsSynthetic {
			cm["isSynthetic"] = true
		}
		if env.Origin != nil && env.Origin.Kind != "" {
			cm["originKind"] = env.Origin.Kind
			if env.Origin.Kind == "local_command_run" || env.Origin.Kind == "command" {
				cm["isCommandReplay"] = true
			}
		}
		if env.UserMessageUUID != nil && *env.UserMessageUUID != "" {
			cm["clientId"] = *env.UserMessageUUID
			cm["userMessageUuid"] = *env.UserMessageUUID
		}
	}
	if len(msg.Content) == 1 && msg.Content[0].Text != nil {
		text := msg.Content[0].Text.Text
		if agent.IsClaudeInterruptPlaceholder(text) {
			cm["isInterrupt"] = true
		}
		if isClaudeCommandText(text) {
			cm["isCommandReplay"] = true
		}
	}
}
