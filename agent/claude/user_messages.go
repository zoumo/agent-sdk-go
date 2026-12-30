package agentclaude

import (
	"context"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
)

const (
	verifiedClaudeVersion   = "2.1.341"
	maxTrackedLocalAttempts = 1024
)

var (
	_ agent.UserCapabilityReporter = (*session)(nil)
	_ agent.UserInputSubmitter     = (*session)(nil)
)

type claudeUserArgs struct {
	replayConfig      bool
	replayFlagTrue    bool
	replayFlagFalse   bool
	replayFlagUnknown bool
	formatOverride    bool
	noPersistence     bool
}

func (a claudeUserArgs) conflict() bool {
	return (a.replayConfig && a.replayFlagFalse) ||
		(a.replayFlagTrue && a.replayFlagFalse) ||
		a.replayFlagUnknown ||
		a.formatOverride
}

func (a claudeUserArgs) effectiveReplay() bool {
	if a.conflict() || a.replayFlagFalse {
		return false
	}
	return a.replayConfig || a.replayFlagTrue
}

func inspectClaudeUserArgs(config Config) claudeUserArgs {
	result := claudeUserArgs{replayConfig: config.ReplayUserMessages}
	if config.Launch == nil {
		return result
	}
	args := config.Launch.Args
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--replay-user-messages" || arg == "--replay-user-messages=true":
			result.replayFlagTrue = true
		case arg == "--replay-user-messages=false":
			result.replayFlagFalse = true
		case strings.HasPrefix(arg, "--replay-user-messages="):
			result.replayFlagUnknown = true
		case arg == "--print" || arg == "-p":
			result.formatOverride = true
		case arg == "--output-format" || arg == "--input-format":
			if i+1 >= len(args) || args[i+1] != "stream-json" {
				result.formatOverride = true
			}
			i++
		case strings.HasPrefix(arg, "--output-format="):
			if strings.TrimPrefix(arg, "--output-format=") != "stream-json" {
				result.formatOverride = true
			}
		case strings.HasPrefix(arg, "--input-format="):
			if strings.TrimPrefix(arg, "--input-format=") != "stream-json" {
				result.formatOverride = true
			}
		case arg == "--no-session-persistence":
			result.noPersistence = true
		}
	}
	return result
}

func configDirFromResume(target *resumeTarget) string {
	if target == nil {
		return ""
	}
	return target.configDir
}

// UserCapabilities inspects the current Claude attachment without issuing any
// write probe and without waiting for system/init.
func (s *session) UserCapabilities(_ agent.UserInputOperation) agent.UserCapabilities {
	s.mu.Lock()
	closed := s.closed
	args := s.userArgs
	initSeen := s.initSeen
	initVersion := s.initVersion
	initConflict := s.initConflict
	counterexample := s.echoCounterexample
	configDir := s.configDir
	s.mu.Unlock()

	var launchVersion string
	if s.native != nil {
		launchVersion = s.native.CLIVersion()
	}
	effectiveVersion := initVersion
	if !initSeen {
		effectiveVersion = launchVersion
	} else if launchVersion != "" && initVersion != "" && initVersion != launchVersion {
		initConflict = true
	}

	caps := agent.UserCapabilities{
		// Claude stdio stream-json does not prove visibility of independent
		// external writers, though incoming native user frames are still processed.
		External: agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "claude_stream_json_external_unproven",
		},
		Correlation: agent.UserCapabilityFact{
			Status: agent.UserCapabilitySupported,
			Basis:  "claude_uuid_outbound_optional",
		},
	}

	if args.noPersistence {
		caps.History = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnsupported,
			Basis:  "no_session_persistence",
		}
	} else if configDir != "" {
		caps.History = agent.UserCapabilityFact{
			Status: agent.UserCapabilitySupported,
			Basis:  "verified_local_transcript",
		}
	} else {
		caps.History = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "transcript_source_unverified",
		}
	}

	switch {
	case closed:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityNotReady,
			Basis:  "session_closed",
		}
		caps.External.Status = agent.UserCapabilityNotReady
		caps.External.Basis = "session_closed"
	case counterexample:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "echo_counterexample_observed",
		}
	case args.conflict():
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "conflicting_or_overridden_launch_args",
		}
	case args.replayFlagFalse:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "unverified_replay_override_arg",
		}
	case initConflict:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "init_version_conflict",
		}
	case effectiveVersion == "":
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "cli_version_unconfirmed",
		}
	case effectiveVersion != verifiedClaudeVersion:
		basis := "unverified_cli_version"
		if initSeen {
			basis = "unverified_init_cli_version"
		}
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  basis,
		}
	case args.effectiveReplay():
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilitySupported,
			Basis:  "claude_replay_user_messages_enabled",
		}
	default:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnsupported,
			Basis:  "claude_2_1_341_default_stream_json_no_replay",
		}
	}
	return caps
}

// SubmitUserInput encodes original and optional prefix with the single shared
// encoder, freezes capabilities before dispatch (never waiting for init), and
// emits one local input.submitted fact on the return value ONLY when the
// attempt is a plain human input (Purpose == user), Echo is proven unsupported,
// err == nil, Result == InputApplied, and Acceptance.Sent == true.
// It never emits input.submitted through EventStream.Next and never stores prefix.
func (s *session) SubmitUserInput(ctx context.Context, req agent.UserSubmitRequest) (agent.UserSubmitResult, error) {
	if err := req.Validate(); err != nil {
		return agent.UserSubmitResult{Receipt: claudeInputNotApplied()}, err
	}
	encoded, err := agent.EncodeUserSubmitContent(req.Original, req.Prefix)
	if err != nil {
		return agent.UserSubmitResult{Receipt: claudeInputNotApplied()}, err
	}
	caps := s.UserCapabilities(agent.UserInputOperationSubmit)
	if caps.Echo.Status == agent.UserCapabilityUnsupported && req.Purpose == agent.UserInputPurposeUser {
		s.rememberLocalAttempt(req.AttemptID)
	}
	receipt, err := s.startOrSteerWithID(ctx, agent.Input{Content: encoded}, req.AttemptID)
	result := agent.UserSubmitResult{
		Receipt:      receipt,
		Capabilities: caps,
		Encoded:      encoded,
	}
	if err == nil &&
		receipt.Result == agent.InputApplied &&
		receipt.Acceptance.Sent != nil &&
		*receipt.Acceptance.Sent &&
		req.Purpose == agent.UserInputPurposeUser &&
		caps.Echo.Status == agent.UserCapabilityUnsupported {
		eventID, idErr := s.provider.newSubmissionID()
		if idErr != nil {
			return result, adapterError(
				agent.ErrorUnavailable,
				ErrorReasonSubmissionIDFailed,
				"create input.submitted event identity",
				idErr,
			)
		}
		result.Submitted = &agent.InputSubmittedFact{
			Type:      "input.submitted",
			EventID:   eventID,
			Root:      s.id,
			Source:    "local",
			InputID:   req.InputID,
			AttemptID: req.AttemptID,
			Purpose:   req.Purpose,
			Evidence:  agent.UserSubmitEvidenceWritten,
		}
	}
	return result, err
}

func (s *session) rememberLocalAttempt(attemptID string) {
	if attemptID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.localAttempts == nil {
		s.localAttempts = make(map[string]struct{})
	}
	if len(s.localAttempts) >= maxTrackedLocalAttempts {
		clear(s.localAttempts)
	}
	s.localAttempts[attemptID] = struct{}{}
}

func (s *session) acceptsReplayUserMessage(received claude.Received) bool {
	event := received.Event
	if !s.replayUserMessages || event == nil || event.Type != "user" || event.User == nil {
		return false
	}
	if !s.isMainUsageFrame(received) {
		return false
	}
	if event.ParentToolUseID != nil && *event.ParentToolUseID != "" {
		return false
	}
	if event.IsSynthetic != nil && *event.IsSynthetic {
		return false
	}
	if event.Origin != nil && event.Origin.Kind != "" && event.Origin.Kind != "human" {
		return false
	}
	// Reject tool_result blocks on replay so they never become user.message.
	for _, block := range event.User.Content.Blocks {
		if block.Type == "tool_result" {
			return false
		}
	}
	interrupt, command := claudeUserMarkers(event.User)
	return !interrupt && !command
}

func (s *session) annotateUserMessageMeta(received claude.Received, extras map[string]any) {
	event := received.Event
	if s.configDir != "" {
		extras["configDir"] = s.configDir
	}
	if event == nil {
		return
	}
	if event.UserMessageUUID != nil && *event.UserMessageUUID != "" {
		extras["clientId"] = *event.UserMessageUUID
	}
	interrupt, command := claudeUserMarkers(event.User)
	if command || event.Origin != nil && (event.Origin.Kind == "local_command_run" || event.Origin.Kind == "command") {
		extras["isCommandReplay"] = true
	}
	if interrupt {
		extras["isInterrupt"] = true
	}
	// Counterexample check: if we believed default Claude had no echo, but a
	// live non-synthetic root user frame carries our tracked attemptID, stop
	// synthesizing local input.submitted on future attempts.
	if !s.replayUserMessages &&
		s.isMainUsageFrame(received) &&
		(event.IsSynthetic == nil || !*event.IsSynthetic) &&
		(event.Origin == nil || event.Origin.Kind == "" || event.Origin.Kind == "human") {
		candidate := ""
		if event.UserMessageUUID != nil && *event.UserMessageUUID != "" {
			candidate = *event.UserMessageUUID
		} else if event.UUID != "" {
			candidate = event.UUID
		}
		if candidate != "" {
			s.mu.Lock()
			if _, ok := s.localAttempts[candidate]; ok {
				s.echoCounterexample = true
			}
			s.mu.Unlock()
		}
	}
}

// Mark the whole occurrence even when a gap splits live text into several events.
func claudeUserMarkers(message *claude.Message) (interrupt, command bool) {
	inspect := func(text string) {
		interrupt = interrupt || agent.IsClaudeInterruptPlaceholder(text)
		command = command || isClaudeCommandText(text)
	}
	if message.Content.Text != nil {
		inspect(*message.Content.Text)
	}
	for _, block := range message.Content.Blocks {
		if block.Type == "text" && block.Text != nil {
			inspect(block.Text.Text)
		}
	}
	return interrupt, command
}

func isClaudeCommandText(text string) bool {
	trimmed := strings.TrimSpace(text)
	return strings.HasPrefix(trimmed, "<command-name>") ||
		strings.HasPrefix(trimmed, "<local-command-stdout>") ||
		strings.HasPrefix(trimmed, "<local-command-caveat>")
}
