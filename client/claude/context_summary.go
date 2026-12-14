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
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.admissionStopped {
			return nil
		}
		if ctx.Err() != nil {
			return s.acceptLiveFrameLocked(claudecontrol.LiveConsumed, event)
		}
		record := Received{
			Kind:   claudecontrol.ContextSummaryObserved,
			Raw:    event.Response.Response.Response,
			Params: json.RawMessage(strconv.FormatUint(sample.Generation, 10)),
		}
		if s.captureLiveFrames && s.ownsLiveFrame(event) {
			record.Event = &event
		}
		return s.deliver([]Received{record}, nil)
	})
}
