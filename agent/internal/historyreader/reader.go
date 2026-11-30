// Package historyreader binds a provider's enumerator to a one-shot read.
package historyreader

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"

	"github.com/zoumo/agent-sdk-go/agent"
)

type (
	Consume   = func(context.Context, agent.HistoryRecord) error
	Enumerate = func(context.Context, Consume) (agent.HistoryResult, error)
)

type reader struct {
	source      agent.HistorySource
	requireOpen func() error
	enumerate   Enumerate
	claimed     atomic.Bool
}

func New(source agent.HistorySource, requireOpen func() error, enumerate Enumerate) agent.HistoryReader {
	return &reader{source: source, requireOpen: requireOpen, enumerate: enumerate}
}

func (r *reader) Source() agent.HistorySource {
	s := r.source
	s.Native = bytes.Clone(s.Native)
	return s
}

func (r *reader) Read(ctx context.Context, consume Consume) (agent.HistoryResult, error) {
	if !r.claimed.CompareAndSwap(false, true) {
		return agent.HistoryResult{}, errors.New("history reader already claimed")
	}
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return r.requireOpen()
	}
	if err := check(); err != nil {
		return agent.HistoryResult{}, err
	}
	if consume == nil {
		return agent.HistoryResult{}, errors.New("history consumer is required")
	}
	result, err := r.enumerate(ctx, func(ctx context.Context, record agent.HistoryRecord) error {
		if err := check(); err != nil {
			return err
		}
		if err := record.Validate(); err != nil {
			return err
		}
		if err := consume(ctx, record); err != nil {
			return err
		}
		return check()
	})
	if err == nil {
		err = check()
	}
	if err != nil {
		return agent.HistoryResult{}, err
	}
	return result, nil
}
