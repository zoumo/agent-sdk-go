package agentpi

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
	"github.com/zoumo/agent-sdk-go/client/pi"
)

const usageSampleTimeout = 2 * time.Second

type usageSampler struct {
	session *session
	cancel  context.CancelFunc
	wake    chan struct{}
	done    chan struct{}

	mu         sync.Mutex
	generation uint64
	closed     bool
}

func (s *session) startUsageSampling(parent context.Context) {
	if s.usage != nil || s.core.config.DisableContextSampling {
		return
	}
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	s.usage = &usageSampler{
		session: s,
		cancel:  cancel,
		wake:    make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	go s.usage.run(ctx)
	s.usage.trigger()
}

func (s *session) closeUsageSampling() {
	if s.usage != nil {
		s.usage.close()
	}
}

func (s *session) waitUsageSampling() {
	if s.usage != nil {
		<-s.usage.done
	}
}

func (s *session) invalidateUsageContext() {
	if s.usage == nil {
		return
	}
	observedAt := time.Now().UTC()
	if !s.usage.invalidate() {
		return
	}
	event, err := s.usageEvent(agent.UsageUpdatePayload{
		Context: &agent.ContextUsagePayload{
			State:      agent.ContextUsageUnknown,
			ObservedAt: observedAt,
		},
	}, observedAt)
	if err == nil {
		_ = s.stream.Publish([]agent.Event{event})
	}
	s.usage.trigger()
}

func (s *session) afterNativeEvent(nativeType string) {
	if s.usage == nil {
		return
	}
	switch nativeType {
	case "agent_settled", "compaction_end":
		s.usage.trigger()
	}
}

func (s *session) usageEvent(payload agent.UsageUpdatePayload, observedAt time.Time) (agent.Event, error) {
	return (eventenvelope.Envelope{SessionID: s.ID()}).Event("", payload, observedAt, nil)
}

func (s *usageSampler) trigger() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.generation++
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *usageSampler) invalidate() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.generation++
	return true
}

func (s *usageSampler) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.generation++
	s.mu.Unlock()
	s.cancel()
}

func (s *usageSampler) run(ctx context.Context) {
	defer close(s.done)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
	sample:
		for {
			s.mu.Lock()
			if s.closed {
				s.mu.Unlock()
				return
			}
			generation := s.generation
			s.mu.Unlock()

			sampleCtx, cancel := context.WithTimeout(ctx, usageSampleTimeout)
			stats, err := s.session.native.StatsSnapshot(sampleCtx)
			cancel()
			if err == nil {
				observedAt := time.Now().UTC()
				event, eventErr := s.session.usageEvent(usagePayload(stats, observedAt), observedAt)
				if eventErr == nil {
					s.mu.Lock()
					if !s.closed && generation == s.generation {
						_ = s.session.stream.Publish([]agent.Event{event})
					}
					s.mu.Unlock()
				}
			}

			select {
			case <-ctx.Done():
				return
			case <-s.wake:
				continue
			default:
				break sample
			}
		}
	}
}

func usagePayload(stats pi.StatsSnapshot, observedAt time.Time) agent.UsageUpdatePayload {
	contextUsage := &agent.ContextUsagePayload{
		State:      agent.ContextUsageUnknown,
		ObservedAt: observedAt,
	}
	if stats.ContextUsage != nil && stats.ContextUsage.Tokens != nil && *stats.ContextUsage.Tokens >= 0 {
		contextUsage.State = agent.ContextUsageAvailable
		usedTokens := *stats.ContextUsage.Tokens
		contextUsage.UsedTokens = &usedTokens
		if stats.ContextUsage.ContextWindow > 0 {
			windowTokens := stats.ContextUsage.ContextWindow
			contextUsage.WindowTokens = &windowTokens
			if stats.ContextUsage.Percent != nil && validPercentage(*stats.ContextUsage.Percent) {
				usedPercent := *stats.ContextUsage.Percent
				contextUsage.UsedPercent = &usedPercent
			}
		}
	}

	payload := agent.UsageUpdatePayload{Context: contextUsage}
	if stats.TokensTotal == nil && stats.Cost == nil {
		return payload
	}
	totals := &agent.TotalsPayload{
		Scope:       agent.UsageScopeSession,
		Coverage:    agent.UsageCoverageNative,
		TotalTokens: stats.TokensTotal,
	}
	if stats.Cost != nil {
		totals.Cost = &agent.UsageCost{Amount: *stats.Cost, Currency: "USD"}
	}
	payload.Totals = totals
	return payload
}

func validPercentage(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 100
}
