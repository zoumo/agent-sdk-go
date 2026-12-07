package agentclaude

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/claudecontrol"
)

const contextSampleTimeout = 2 * time.Second

type contextSampling struct {
	requests   chan uint64
	cancel     context.CancelFunc
	generation uint64
	inFlight   bool
	pending    bool
	modelEdits int
}

func (s *session) startContextSampling() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.provider.config.DisableContextSampling || s.closed {
		return
	}
	lifetime, cancel := context.WithCancel(context.Background())
	s.contextSampling.requests = make(chan uint64, 1)
	s.contextSampling.cancel = cancel
	go s.sampleContexts(lifetime, s.contextSampling.requests)
	s.requestContextSampleLocked()
}

func (s *session) discardContextSampleLocked() {
	s.contextSampling.generation++
	s.contextSampling.pending = false
}

func (s *session) requestContextSampleLocked() {
	sampler := &s.contextSampling
	if sampler.requests == nil || s.closed {
		return
	}
	sampler.generation++
	sampler.pending = true
	s.startContextSampleLocked()
}

func (s *session) startContextSampleLocked() {
	sampler := &s.contextSampling
	if !sampler.pending || sampler.inFlight || sampler.modelEdits != 0 || s.closed {
		return
	}
	sampler.pending = false
	sampler.inFlight = true
	sampler.requests <- sampler.generation
}

func (s *session) sampleContexts(lifetime context.Context, requests <-chan uint64) {
	for {
		select {
		case <-lifetime.Done():
			return
		case generation := <-requests:
			s.sampleContext(lifetime, generation)
		}
	}
}

func (s *session) sampleContext(lifetime context.Context, generation uint64) {
	s.mu.Lock()
	if s.closed || s.contextSampling.generation != generation {
		s.contextSampling.inFlight = false
		s.startContextSampleLocked()
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(lifetime, contextSampleTimeout)
	defer cancel()
	s.native.ObserveContextSummary(ctx, claudecontrol.ContextSummary{Generation: generation})

	s.mu.Lock()
	defer s.mu.Unlock()
	s.contextSampling.inFlight = false
	s.startContextSampleLocked()
}

func (s *session) observeContextSummary(received claude.Received) {
	at := time.Now().UTC()
	var generation uint64
	if json.Unmarshal(received.Params, &generation) != nil {
		return
	}
	sample := decodeContextSummary(received.Raw, at)
	s.mu.Lock()
	defer s.mu.Unlock()
	if sample != nil && !s.closed && s.contextSampling.generation == generation {
		_ = s.publishContextLocked(*sample)
	}
}

func (s *session) compactEvent(received claude.Received) ([]agent.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.invalidateContextLocked(); err != nil {
		return nil, err
	}
	return s.unsupportedNativeEvent(received, "system", "compact_boundary",
		map[string]any{"eventType": "system", "eventSubtype": "compact_boundary"})
}

func (s *session) beginModelChange() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.contextSampling.requests != nil {
		s.contextSampling.modelEdits++
		s.contextSampling.generation++
		if s.contextSampling.inFlight {
			s.contextSampling.pending = true
		}
	}
}

func (s *session) endModelChange(accepted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.contextSampling.requests == nil {
		return
	}
	s.contextSampling.modelEdits--
	if accepted {
		_ = s.invalidateContextLocked()
	}
	s.startContextSampleLocked()
}

func (s *session) invalidateContextLocked() error {
	if s.contextSampling.requests == nil || s.closed {
		return nil
	}
	if err := s.publishContextLocked(agent.ContextUsagePayload{
		State: agent.ContextUsageUnknown, ObservedAt: time.Now().UTC(),
	}); err != nil {
		return err
	}
	s.requestContextSampleLocked()
	return nil
}

func (s *session) publishContextLocked(sample agent.ContextUsagePayload) error {
	event, err := s.newEvent(claude.Received{}, "", agent.UsageUpdatePayload{
		Context: &sample,
	}, sample.ObservedAt, nil)
	if err != nil {
		return err
	}
	return s.pushEvents([]agent.Event{event})
}

func decodeContextSummary(raw json.RawMessage, at time.Time) *agent.ContextUsagePayload {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	if bytes.Equal(fields["totalTokens"], []byte("null")) {
		return &agent.ContextUsagePayload{State: agent.ContextUsageUnknown, ObservedAt: at}
	}
	tokens := nonnegativeInt(fields["totalTokens"])
	if tokens == nil {
		return nil
	}
	sample := &agent.ContextUsagePayload{
		State:      agent.ContextUsageAvailable,
		ObservedAt: at,
		UsedTokens: tokens,
	}
	if window := nonnegativeInt(fields["maxTokens"]); window != nil && *window > 0 {
		sample.WindowTokens = window
		var percent *float64
		if json.Unmarshal(fields["percentage"], &percent) == nil && percent != nil && *percent >= 0 {
			sample.UsedPercent = percent
		}
	}
	var model string
	if json.Unmarshal(fields["model"], &model) == nil && model != "" {
		sample.Model = &model
	}
	return sample
}
