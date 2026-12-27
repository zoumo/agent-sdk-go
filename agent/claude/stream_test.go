package agentclaude

import (
	"context"
	"strings"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/interactionledger"
	"github.com/zoumo/agent-sdk-go/client/claude"
	"github.com/zoumo/agent-sdk-go/internal/uuidv4"
)

// TestStreamOpen supplies one in-process native session to a provider. It
// exists only in test builds and never resolves or starts a CLI.
type TestStreamOpen struct {
	Transport claude.StreamTransport
	Workspace string
	Env       []string
	Started   func(*claude.Session)
}

// NewWithStream constructs a provider whose sessions use caller-supplied
// in-process streams.
func NewWithStream(config Config, next func(context.Context, claude.SessionOptions) (TestStreamOpen, error)) *Core {
	provider := New(config)
	provider.newSessionID = uuidv4.New
	provider.streams = func(ctx context.Context, options claude.SessionOptions) (streamOpen, error) {
		opened, err := next(ctx, options)
		return streamOpen(opened), err
	}
	return provider
}

func SetSubmissionIDGeneratorForTest(provider *Core, generate func() (string, error)) {
	provider.newSubmissionID = generate
}

func SetSessionIDGeneratorForTest(provider *Core, generate func() (string, error)) {
	provider.newSessionID = generate
}

func InjectSupportedForTest(public agent.Session) bool {
	s := public.(*session)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.injectSupported
}

// TestifyNativeArgs declares the reviewed stdio startup subset accepted by the
// pinned bridge. It is intentionally not a claim of full CLI argv equivalence:
// External MCP declarations, tool restrictions, effort, appended system
// prompts, assigned session IDs, and native permission options are outside
// that pin's reviewed subset.
// The complete options still go to OpenStreams and its native behavior. Leave
// all other arguments intact so unknown declarations fail closed upstream.
func TestifyNativeArgs(options claude.SessionOptions) ([]string, error) {
	args, err := claude.NativeArgs(options)
	if err != nil {
		return nil, err
	}
	declaration := make([]string, 0, len(args))
	for _, arg := range args {
		if !strings.HasPrefix(arg, "--disallowedTools=") &&
			!strings.HasPrefix(arg, "--mcp-config=") &&
			!strings.HasPrefix(arg, "--effort=") &&
			!strings.HasPrefix(arg, "--session-id=") &&
			!strings.HasPrefix(arg, "--append-system-prompt=") &&
			!strings.HasPrefix(arg, "--permission-mode=") &&
			!strings.HasPrefix(arg, "--settings=") &&
			arg != "--allow-dangerously-skip-permissions" {
			declaration = append(declaration, arg)
		}
	}
	return declaration, nil
}

// ObserveInteractionForTest captures read-only evidence for an admitted answer,
// including its native request lifetime even after authority leaves the registry.
func ObserveInteractionForTest(public agent.Session, ref agent.InteractionRef) (context.Context, func() (string, bool)) {
	s := public.(*session)
	s.mu.Lock()
	interaction := s.interactions.Get(ref)
	s.mu.Unlock()
	return interaction.request.Context(), func() (string, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		states := map[interactionledger.State]string{
			interactionledger.Pending:   "pending",
			interactionledger.Answering: "answering",
			interactionledger.Sent:      "sent",
			interactionledger.Settled:   "settled",
		}
		return states[interaction.State()], s.interactions.Get(ref) == interaction
	}
}
