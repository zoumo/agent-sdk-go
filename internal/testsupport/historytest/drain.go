// Package historytest provides assertions over the public replay event stream.
package historytest

import (
	"context"
	"fmt"

	"github.com/zoumo/agent-sdk-go/agent"
)

func Read(ctx context.Context, session agent.ReplaySession, consume func(context.Context, agent.Event) error) (agent.ReplayCompletedPayload, error) {
	stream, err := session.Events()
	if err != nil {
		return agent.ReplayCompletedPayload{}, err
	}
	return Drain(ctx, stream, consume)
}

func Drain(ctx context.Context, stream agent.EventStream, consume func(context.Context, agent.Event) error) (agent.ReplayCompletedPayload, error) {
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			return agent.ReplayCompletedPayload{}, err
		}
		if err := event.Validate(); err != nil {
			return agent.ReplayCompletedPayload{}, err
		}
		if completed, ok := event.Payload.(agent.ReplayCompletedPayload); ok {
			return completed, nil
		}
		if event.Replay == nil {
			return agent.ReplayCompletedPayload{}, fmt.Errorf("live event %s arrived before replay completed", event.Type())
		}
		if err := consume(ctx, event); err != nil {
			return agent.ReplayCompletedPayload{}, err
		}
	}
}
