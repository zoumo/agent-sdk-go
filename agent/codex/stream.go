package agentcodex

import (
	"context"

	"github.com/zoumo/agent-sdk-go/client/codex"
)

// NewWithStream constructs a Core backed by caller-owned connection endpoints.
// After a successful Start, the Core owns closing the endpoints. The optional
// callback receives the initialized client. No native process is launched.
func NewWithStream(config Config, transport codex.StreamTransport, started func(*codex.Client)) *Core {
	provider := New(config)
	provider.streams = func(context.Context) (streamStart, error) {
		return streamStart{Transport: transport, Started: started}, nil
	}
	return provider
}
