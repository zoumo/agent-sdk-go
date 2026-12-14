package claude

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/zoumo/agent-sdk-go/internal/claudecontrol"
)

func (s *Session) ObserveContextSummary(ctx context.Context, sample claudecontrol.ContextSummary) {
	const subtype = "get_context_usage"
	_, _ = s.client.controlWithObservation(ctx, subtype, map[string]string{
		"subtype": subtype,
		"detail":  "summary",
	}, false, func(event Event) error {
		record := Received{
			Kind:   claudecontrol.ContextSummaryObserved,
			Raw:    event.Response.Response.Response,
			Params: json.RawMessage(strconv.FormatUint(sample.Generation, 10)),
		}
		_, err := s.acceptObservedControl(event, record, func() bool { return ctx.Err() == nil })
		return err
	})
}

// A business observation and its optional original response share one FIFO
// record. Only the reader admits it, before completing the control waiter.
func (s *Session) acceptObservedControl(event Event, record Received, admit func() bool) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.admissionStopped || !s.ownsLiveFrame(event) {
		return false, nil
	}
	if admit != nil && !admit() {
		return false, s.acceptLiveFrameLocked(claudecontrol.LiveConsumed, event)
	}
	if s.captureLiveFrames {
		record.Event = &event
	}
	err := s.deliver([]Received{record}, nil)
	return err == nil, err
}
