package agentcodex

import (
	"context"
	"errors"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
)

var _ agent.SessionArchiver = (*Core)(nil)

// IsSessionArchived queries a stored Codex main thread without resuming it.
func (p *Core) IsSessionArchived(ctx context.Context, sessionID string) (bool, error) {
	var archived bool
	err := p.leases.Use(ctx, func(ctx context.Context, client *codex.Client) error {
		var err error
		archived, err = client.IsThreadArchived(ctx, sessionID)
		return nativeOperationError("read_archive", err)
	})
	return archived, err
}

// ArchiveSession archives a stored main thread by ID.
func (p *Core) ArchiveSession(ctx context.Context, sessionID string) (agent.ActionReceipt, error) {
	return p.setArchived(ctx, sessionID, true)
}

// UnarchiveSession restores visibility without attaching to the thread.
func (p *Core) UnarchiveSession(ctx context.Context, sessionID string) (agent.ActionReceipt, error) {
	return p.setArchived(ctx, sessionID, false)
}

func (p *Core) setArchived(ctx context.Context, id string, archived bool) (agent.ActionReceipt, error) {
	receipt := agent.ActionReceipt{Acceptance: configNotSent()}
	err := p.leases.Use(ctx, func(ctx context.Context, client *codex.Client) error {
		changed, err := client.SetThreadArchived(ctx, id, archived)
		if !changed && err == nil {
			return nil
		}
		operation := "archive"
		if !archived {
			operation = "unarchive"
		}
		receipt, err = archiveReceipt(operation, err)
		return err
	})
	return receipt, err
}

func (s *session) Archive(ctx context.Context) (agent.ActionReceipt, error) {
	native, err := s.currentNative()
	if err != nil {
		return agent.ActionReceipt{Acceptance: configNotSent()}, err
	}
	_, err = native.Archive(ctx)
	return archiveReceipt("archive", err)
}

func (s *session) Unarchive(ctx context.Context) (agent.ActionReceipt, error) {
	native, err := s.currentNative()
	if err != nil {
		return agent.ActionReceipt{Acceptance: configNotSent()}, err
	}
	_, err = native.Unarchive(ctx)
	return archiveReceipt("unarchive", err)
}

func archiveReceipt(operation string, err error) (agent.ActionReceipt, error) {
	if err == nil {
		return agent.ActionReceipt{Acceptance: configAccepted()}, nil
	}
	receipt := agent.ActionReceipt{Acceptance: configNotSent()}
	call, ok := errors.AsType[*codex.CallError](err)
	if !ok {
		return receipt, nativeOperationError(operation, err)
	}
	if call.Method == "thread/read" {
		// An unknown read outcome still proves the mutation was never sent.
		if call.Dispatch == codex.OutcomeUnknown {
			return receipt, adapterError(
				agent.ErrorUnavailable,
				agent.ErrorReasonForOperation(operation, agent.ErrorReasonSuffixFailed),
				operation+" failed to read thread metadata",
				err,
			)
		}
		return receipt, nativeOperationError(operation, err)
	}
	receipt.Acceptance = configAcceptance(err)
	if call.Dispatch == codex.OutcomeUnknown && !call.Written {
		receipt.Acceptance.Sent = nil
	}
	if call.Dispatch == codex.Responded && errors.Is(err, codex.ErrProtocol) {
		return receipt, adapterError(agent.ErrorOutcomeUnknown, agent.ErrorReasonForCode(operation, agent.ErrorOutcomeUnknown), operation+" result is unknown", err)
	}
	return receipt, nativeOperationError(operation, err)
}
