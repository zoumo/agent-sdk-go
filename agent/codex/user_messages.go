package agentcodex

import (
	"context"
	"slices"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
)

var (
	_ agent.UserCapabilityReporter = (*session)(nil)
	_ agent.UserInputSubmitter     = (*session)(nil)
)

// UserCapabilities inspects the current Codex attachment without sending any
// write probe. Opted-out item/completed is reported as an observation gap
// (unknown), never as unsupported echo, so local synthesis is never triggered.
func (s *session) UserCapabilities(_ agent.UserInputOperation) agent.UserCapabilities {
	s.mu.Lock()
	closed := s.closed
	recovering := s.recoveringLocked()
	hasSharedClient := s.client != nil
	native := s.native
	optOut := slices.Contains(s.provider.optOutMethods, "item/completed")
	s.mu.Unlock()

	caps := agent.UserCapabilities{
		Correlation: agent.UserCapabilityFact{
			Status: agent.UserCapabilitySupported,
			Basis:  "client_user_message_id_passthrough_optional",
		},
	}

	switch {
	case optOut:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "observation_gap_item_completed_opted_out",
		}
		caps.External = agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "observation_gap_item_completed_opted_out",
		}
	case closed:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityNotReady,
			Basis:  "session_closed",
		}
		caps.External = agent.UserCapabilityFact{
			Status: agent.UserCapabilityNotReady,
			Basis:  "session_closed",
		}
	case recovering:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilityNotReady,
			Basis:  "attachment_recovering",
		}
		caps.External = agent.UserCapabilityFact{
			Status: agent.UserCapabilityNotReady,
			Basis:  "attachment_recovering",
		}
	default:
		caps.Echo = agent.UserCapabilityFact{
			Status: agent.UserCapabilitySupported,
			Basis:  "codex_subscribed_item_completed",
		}
		if hasSharedClient {
			caps.External = agent.UserCapabilityFact{
				Status: agent.UserCapabilitySupported,
				Basis:  "codex_shared_thread_subscription",
			}
		} else {
			caps.External = agent.UserCapabilityFact{
				Status: agent.UserCapabilityUnknown,
				Basis:  "stdio_process_owned",
			}
		}
	}

	caps.History = historyCapability(native)
	return caps
}

func historyCapability(native *codex.Session) agent.UserCapabilityFact {
	if native == nil {
		return agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "attachment_unavailable",
		}
	}
	var thread ct.Thread
	var ok bool
	if resp, resumed := native.ResumeResponse(); resumed {
		thread, ok = resp.Thread, true
	} else if resp, started := native.StartResponse(); started {
		thread, ok = resp.Thread, true
	}
	if !ok {
		return agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "thread_metadata_unavailable",
		}
	}
	if thread.Ephemeral {
		return agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnsupported,
			Basis:  "ephemeral_thread",
		}
	}
	switch thread.HistoryMode.ValueOr("") {
	case ct.ThreadHistoryModePaginated:
		return agent.UserCapabilityFact{
			Status: agent.UserCapabilitySupported,
			Basis:  "paginated_full_history",
		}
	case ct.ThreadHistoryModeLegacy:
		return agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "legacy_history_may_renumber_ids",
		}
	default:
		return agent.UserCapabilityFact{
			Status: agent.UserCapabilityUnknown,
			Basis:  "history_mode_unconfirmed",
		}
	}
}

// SubmitUserInput encodes original and optional prefix with the single shared
// encoder, freezes capabilities before dispatch, and forwards AttemptID as
// Codex clientUserMessageId. Because Codex never proves absence of native echo,
// Submitted is always nil.
func (s *session) SubmitUserInput(ctx context.Context, req agent.UserSubmitRequest) (agent.UserSubmitResult, error) {
	if err := req.Validate(); err != nil {
		return agent.UserSubmitResult{Receipt: inputNotSent()}, err
	}
	encoded, err := agent.EncodeUserSubmitContent(req.Original, req.Prefix)
	if err != nil {
		return agent.UserSubmitResult{Receipt: inputNotSent()}, err
	}
	caps := s.UserCapabilities(agent.UserInputOperationSubmit)
	receipt, err := s.startOrSteerWithClientID(ctx, agent.Input{Content: encoded}, req.AttemptID)
	return agent.UserSubmitResult{
		Receipt:      receipt,
		Capabilities: caps,
		Encoded:      encoded,
	}, err
}
