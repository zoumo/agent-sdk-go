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
	}, false, func(raw json.RawMessage) {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed && !s.admissionStopped {
			_ = s.deliver([]Received{{
				Kind:   claudecontrol.ContextSummaryObserved,
				Raw:    raw,
				Params: json.RawMessage(strconv.FormatUint(sample.Generation, 10)),
			}}, nil)
		}
	})
}
