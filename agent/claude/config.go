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
)

// Config fixes the local Claude CLI process and its initialization. Session
// working directories and resume identities come from the unified operation.
type Config struct {
	CLIPath string
	// Env is the complete base environment: nil inherits at Open/Resume; a
	// non-nil slice replaces ambient variables, including an empty slice.
	Env []string
	// Tracer optionally creates a local span for each admitted StartOrSteer.
	Tracer agent.Tracer
	// TracerProvider and MeterProvider default to the host's OpenTelemetry providers.
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
	// ConfigDir optionally selects an absolute Claude storage root for resume.
	// If empty, resume uses CLAUDE_CONFIG_DIR or HOME/.claude from the
	// effective child environment. An explicit root must not conflict with
	// CLAUDE_CONFIG_DIR. Resume launches Claude against the selected root.
	ConfigDir string
	// DisableContextSampling keeps strict Replay fixtures on their recorded
	// request sequence when proactive context sampling is enabled.
	DisableContextSampling bool
	Initialize             *claudetypes.InitializeOptions
	ChildDetailPolicy      claude.ChildDetailPolicy
	Subagents              claude.SubagentOptions
	InitializeTimeout      time.Duration
	ShutdownTimeout        time.Duration
	Limits                 claude.Limits
}

func cloneConfig(config Config) Config {
	cloned := config
	cloned.Env = slices.Clone(config.Env)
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
