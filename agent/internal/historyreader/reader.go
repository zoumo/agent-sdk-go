// Package historyreader converts retained native content into unified events.
package historyreader

import (
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/eventenvelope"
)

// Record describes a content fact delivered by a provider's enumerator.
type Record struct {
	NativeRecordID string
	NativeParentID string
	ItemID         string
	Time           *time.Time
	Native         json.RawMessage
	Meta           map[string]any
	Payload        agent.Payload
}

type (
	Consume   = func(context.Context, Record) error
	Enumerate = func(context.Context, Consume) (agent.ReplayCompletedPayload, error)
)

func Events(sessionID string, enumerate Enumerate) func(context.Context, func(agent.Event) error) (agent.Event, error) {
	envelope := eventenvelope.Envelope{SessionID: sessionID}
	return func(ctx context.Context, emit func(agent.Event) error) (agent.Event, error) {
		result, err := enumerate(ctx, func(ctx context.Context, record Record) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			meta := maps.Clone(record.Meta)
			if meta == nil {
				meta = make(map[string]any)
			}
			var occurred time.Time
			if record.Time != nil {
				occurred = *record.Time
			}
			if occurred.IsZero() {
				meta["timeSource"] = "import_observation"
			} else if _, ok := meta["timeSource"]; !ok {
				meta["timeSource"] = "native_record"
			}
			event, err := envelope.ReplayEvent(record.ItemID, record.Payload, occurred, meta, agent.ReplaySource{
				NativeRecordID: record.NativeRecordID, NativeParentID: record.NativeParentID, Native: record.Native,
			})
			if err != nil {
				return err
			}
			return emit(event)
		})
		if err != nil {
			return agent.Event{}, err
		}
		return envelope.Event("", result, time.Time{}, nil)
	}
}
