package agentcodex

import (
	"errors"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

type rpcOutcome struct {
	acceptance agent.Acceptance
	rejection  *codex.RPCError
}

func mapRPCOutcome(err error) rpcOutcome {
	if err == nil {
		return rpcOutcome{acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(true)}}
	}
	call, ok := errors.AsType[*codex.CallError](err)
	if !ok {
		if errors.Is(err, codex.ErrInvalidInput) {
			return rpcOutcome{acceptance: notSentAcceptance()}
		}
		return rpcOutcome{}
	}
	switch call.Dispatch {
	case codex.NotSent:
		return rpcOutcome{acceptance: notSentAcceptance()}
	case codex.OutcomeUnknown:
		if call.Written {
			return rpcOutcome{acceptance: agent.Acceptance{Sent: new(true)}}
		}
	case codex.Responded:
		if rejection, ok := errors.AsType[*codex.RPCError](call.Cause); ok {
			return rpcOutcome{
				acceptance: agent.Acceptance{Sent: new(true), NativeAccepted: new(false)},
				rejection:  rejection,
			}
		}
		return rpcOutcome{acceptance: agent.Acceptance{Sent: new(true)}}
	}
	return rpcOutcome{}
}

func notSentAcceptance() agent.Acceptance {
	return agent.Acceptance{Sent: new(false)}
}
