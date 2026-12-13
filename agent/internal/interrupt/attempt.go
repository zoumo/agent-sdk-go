package interrupt

import (
	"context"

	"github.com/zoumo/agent-sdk-go/agent"
)

type Attempt struct {
	done    chan struct{}
	receipt agent.InterruptReceipt
	err     error
}

func Begin(slot **Attempt) (*Attempt, bool) {
	if previous := *slot; previous != nil {
		select {
		case <-previous.done:
			if sent := previous.receipt.Acceptance.Sent; sent != nil && !*sent {
				break
			}
			return previous, false
		default:
			return previous, false
		}
	}
	*slot = &Attempt{done: make(chan struct{})}
	return *slot, true
}

func (attempt *Attempt) Finish(receipt agent.InterruptReceipt, err error) {
	attempt.receipt = clone(receipt)
	attempt.err = err
	close(attempt.done)
}

func (attempt *Attempt) Wait(ctx context.Context, target string) (agent.InterruptReceipt, error) {
	select {
	case <-attempt.done:
		return clone(attempt.receipt), attempt.err
	case <-ctx.Done():
		return agent.InterruptReceipt{Target: target}, &agent.Error{
			Code: agent.ErrorOutcomeUnknown, Message: "interrupt still pending", Cause: ctx.Err(),
		}
	}
}

func clone(receipt agent.InterruptReceipt) agent.InterruptReceipt {
	for _, field := range []**bool{&receipt.Acceptance.Sent, &receipt.Acceptance.NativeAccepted, &receipt.Acceptance.NativeRecorded} {
		if *field != nil {
			*field = new(**field)
		}
	}
	return receipt
}
