package agentclaude

import (
	"bytes"
	"slices"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/claude"
	claudetypes "github.com/zoumo/agent-sdk-go/client/claude/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// LaunchOptions selects the local Claude CLI and its environment.
type LaunchOptions struct {
	Executable string
	Args       []string
	Dir        string
	Env        processenv.Declaration
}

type Config struct {
	Launch *LaunchOptions
	// Tracer optionally creates a local span for each admitted StartOrSteer.
	Tracer agent.Tracer
	// TracerProvider and MeterProvider default to the host's OpenTelemetry providers.
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
	// DisableContextSampling keeps strict Replay fixtures on their recorded
	// request sequence when proactive context sampling is enabled.
	DisableContextSampling bool
	Initialize             *claudetypes.InitializeOptions
	ChildDetailPolicy      claude.ChildDetailPolicy
	Subagents              claude.SubagentOptions
	InitializeTimeout      time.Duration
	ShutdownTimeout        time.Duration
	Limits                 claude.Limits
	// ReplayUserMessages explicitly requests native --replay-user-messages on
	// stream-json launches. False leaves the default launch flags unchanged.
	ReplayUserMessages bool
}

func cloneConfig(config Config) Config {
	cloned := config
	launch := LaunchOptions{}
	if config.Launch != nil {
		launch = *config.Launch
		launch.Args = slices.Clone(launch.Args)
		launch.Env = launch.Env.Clone()
	}
	cloned.Launch = &launch
	cloned.Subagents.History = slices.Clone(config.Subagents.History)
	if config.Initialize != nil {
		initialize := *config.Initialize
		initialize.Hooks = bytes.Clone(config.Initialize.Hooks)
		initialize.Agents = bytes.Clone(config.Initialize.Agents)
		if config.Initialize.ForwardSubagentText != nil {
			value := *config.Initialize.ForwardSubagentText
			initialize.ForwardSubagentText = &value
		}
		if config.Initialize.SystemPromptSnapshot != nil {
			value := *config.Initialize.SystemPromptSnapshot
			initialize.SystemPromptSnapshot = &value
		}
		cloned.Initialize = &initialize
	}
	return cloned
}

// Keep the native client's implicit forwarding default when adding fields to
// an attachment with no Core initialize options.
func initializeOptionsForAttachment(options *claudetypes.InitializeOptions) claudetypes.InitializeOptions {
	if options == nil {
		return claudetypes.InitializeOptions{ForwardSubagentText: new(true)}
	}
	return *options
}
