package agentclaude

import (
	"bytes"
	"encoding/json"

	"github.com/zoumo/agent-sdk-go/agent"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
)

type injectInitMode uint8

const (
	injectInitBehaviorUnknown injectInitMode = iota
	injectInitIndependent
	injectInitRequiresFirstInput
)

type injectInitOutcome uint8

const (
	injectInitPending injectInitOutcome = iota
	injectInitSupported
	injectInitUnsupported
	injectInitVersionMissing
	injectInitVersionConflict
)

type injectReadinessState struct {
	mode           injectInitMode
	outcome        injectInitOutcome
	version        string
	inputAttempted bool
}

func (s *session) setInjectStartupMode(attachment nativeAttachment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if attachment.resumeID != "" || attachment.sessionID != "" {
		s.injectReadiness.mode = injectInitIndependent
		return
	}
	// Default --await-claim startup does not prove whether system/init requires
	// the first user input; frame order alone does not establish causality.
	s.injectReadiness.mode = injectInitBehaviorUnknown
}

func (s *session) recordInjectInitLocked(version string) {
	if s.injectReadiness.outcome == injectInitVersionConflict {
		s.injectSupported = false
		return
	}
	if version == "" {
		if s.injectReadiness.outcome == injectInitSupported || s.injectReadiness.outcome == injectInitUnsupported {
			s.injectReadiness.outcome = injectInitVersionConflict
		} else {
			s.injectReadiness.outcome = injectInitVersionMissing
		}
		s.injectSupported = false
		return
	}
	if current := s.injectReadiness.version; current != "" && current != version {
		s.injectReadiness.outcome = injectInitVersionConflict
		s.injectSupported = false
		return
	}
	supported := supportsInject(version)
	switch s.injectReadiness.outcome {
	case injectInitSupported:
		if !supported {
			s.injectReadiness.outcome = injectInitVersionConflict
			s.injectSupported = false
			return
		}
		s.injectSupported = true
		return
	case injectInitUnsupported:
		if supported {
			s.injectReadiness.outcome = injectInitVersionConflict
			s.injectSupported = false
			return
		}
		s.injectSupported = false
		return
	case injectInitVersionMissing:
		// Missing version followed by concrete version is ambiguous.
		s.injectReadiness.outcome = injectInitVersionConflict
		s.injectSupported = false
		return
	}
	s.injectReadiness.version = version
	if supported {
		s.injectReadiness.outcome = injectInitSupported
		s.injectSupported = true
		return
	}
	s.injectReadiness.outcome = injectInitUnsupported
	s.injectSupported = false
}

// InjectReadiness returns a read-only snapshot of single-user injection
// readiness for this live Claude session attachment. It performs no I/O, sends
// no probe writes, and is independent of DisableNativeEvents.
func (s *session) InjectReadiness() agent.InjectReadinessInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessUnknown,
			Channel: agent.InjectChannelNone,
			Reason:  "session_closed",
		}
	}
	switch s.injectReadiness.outcome {
	case injectInitSupported:
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessSupported,
			Channel: agent.InjectChannelSingle,
			Reason:  "init_version_supported",
		}
	case injectInitUnsupported:
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessUnsupported,
			Channel: agent.InjectChannelNone,
			Reason:  "init_version_unsupported",
		}
	case injectInitVersionMissing:
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessUnknown,
			Channel: agent.InjectChannelSingle,
			Reason:  "init_version_missing",
		}
	case injectInitVersionConflict:
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessUnknown,
			Channel: agent.InjectChannelSingle,
			Reason:  "init_version_conflict",
		}
	}
	switch s.injectReadiness.mode {
	case injectInitRequiresFirstInput:
		if s.injectReadiness.inputAttempted {
			return agent.InjectReadinessInfo{
				Status:                    agent.InjectReadinessUnknown,
				Channel:                   agent.InjectChannelSingle,
				Reason:                    "first_input_sent_awaiting_init",
				RequiresFirstInputForInit: false,
			}
		}
		return agent.InjectReadinessInfo{
			Status:                    agent.InjectReadinessNotReady,
			Channel:                   agent.InjectChannelSingle,
			Reason:                    "init_requires_first_input",
			RequiresFirstInputForInit: true,
		}
	case injectInitIndependent:
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessNotReady,
			Channel: agent.InjectChannelSingle,
			Reason:  "awaiting_init",
		}
	default:
		return agent.InjectReadinessInfo{
			Status:  agent.InjectReadinessUnknown,
			Channel: agent.InjectChannelSingle,
			Reason:  "init_behavior_unknown",
		}
	}
}

// MeasureInject measures the exact outbound JSON frame bytes that Inject will
// write for input (matching client/claude's frame normalization and limit check),
// without sending any bytes.
func (s *session) MeasureInject(input agent.Input) (agent.InjectEncodingMeasurement, error) {
	content, err := promptContent(input)
	if err != nil {
		return agent.InjectEncodingMeasurement{}, err
	}
	frame, err := encodeClaudeInjectFrame(content)
	if err != nil {
		return agent.InjectEncodingMeasurement{}, nativeOperationError("inject", err)
	}
	maxFrame := 0
	if s.native != nil {
		maxFrame = s.native.MaxFrameBytes()
	}
	return agent.InjectEncodingMeasurement{
		PayloadBytes:  len(frame),
		EnvelopeBytes: len(frame),
		MaxFrameBytes: maxFrame,
		Conservative:  false,
	}, nil
}

func encodeClaudeInjectFrame(content claudetypes.Content) ([]byte, error) {
	shouldQuery := false
	user := claudetypes.UserInput{
		Message: claudetypes.InputMessage{
			Role:    "user",
			Content: content,
		},
		ShouldQuery: &shouldQuery,
	}
	data, err := json.Marshal(user)
	if err != nil {
		return nil, err
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	// Mirror client/claude/session_input.go ownership marker normalization.
	for k, want := range map[string]string{
		"type":               `"user"`,
		"session_id":         `""`,
		"parent_tool_use_id": `null`,
	} {
		if k == "session_id" && bytes.Equal(bytes.TrimSpace(envelope[k]), []byte(`"default"`)) {
			continue
		}
		envelope[k] = json.RawMessage(want)
	}
	return json.Marshal(envelope)
}
