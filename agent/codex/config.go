package agentcodex

import (
	"encoding/json"
	"slices"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
)

type ConnectionOptions = codex.ConnectionOptions

type Config struct {
	Connection ConnectionOptions
	// Tracer optionally creates a local span for each admitted StartOrSteer.
	Tracer agent.Tracer

	// TracerProvider and MeterProvider default to the host's OpenTelemetry providers.
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
}

func freezeConnection(source ConnectionOptions) (ConnectionOptions, types.InitializeParams) {
	switch options := source.(type) {
	case *codex.StdioOptions:
		if options != nil {
			return freezeConnection(*options)
		}
	case *codex.UnixOptions:
		if options != nil {
			return freezeConnection(*options)
		}
	case *codex.WebSocketOptions:
		if options != nil {
			return freezeConnection(*options)
		}
	case codex.StdioOptions:
		options.Args = slices.Clone(options.Args)
		options.Env = options.Env.Clone()
		options.Initialize = cloneInitialize(options.Initialize)
		return options, options.Initialize
	case codex.UnixOptions:
		options.Initialize = cloneInitialize(options.Initialize)
		return options, options.Initialize
	case codex.WebSocketOptions:
		if options.TLSConfig != nil {
			options.TLSConfig = options.TLSConfig.Clone()
			if roots := options.TLSConfig.RootCAs; roots != nil {
				options.TLSConfig.RootCAs = roots.Clone()
			}
		}
		options.Initialize = cloneInitialize(options.Initialize)
		return options, options.Initialize
	}
	return nil, types.InitializeParams{}
}

func cloneInitialize(value types.InitializeParams) types.InitializeParams {
	cloned := codex.WithDefaultInitializeCapabilities(value)
	cloned.ClientInfo.UnknownFields = cloneRawMessages(value.ClientInfo.UnknownFields)
	cloned.UnknownFields = cloneRawMessages(value.UnknownFields)
	if capabilities, ok := cloned.Capabilities.Get(); ok {
		capabilities.UnknownFields = cloneRawMessages(capabilities.UnknownFields)
		capabilities.Extensions = cloneOptionalRawMessages(capabilities.Extensions)
		capabilities.OptOutNotificationMethods = cloneOptionalStrings(
			capabilities.OptOutNotificationMethods,
		)
		cloned.Capabilities = types.Some(capabilities)
	}
	return cloned
}

func cloneOptionalRawMessages(
	value types.Optional[map[string]json.RawMessage],
) types.Optional[map[string]json.RawMessage] {
	if value.IsNull() {
		return types.Null[map[string]json.RawMessage]()
	}
	items, ok := value.Get()
	if !ok {
		return types.Optional[map[string]json.RawMessage]{}
	}
	return types.Some(cloneRawMessages(items))
}

func cloneOptionalStrings(value types.Optional[[]string]) types.Optional[[]string] {
	if value.IsNull() {
		return types.Null[[]string]()
	}
	items, ok := value.Get()
	if !ok {
		return types.Optional[[]string]{}
	}
	return types.Some(slices.Clone(items))
}

func cloneRawMessages(value map[string]json.RawMessage) map[string]json.RawMessage {
	if value == nil {
		return nil
	}
	cloned := make(map[string]json.RawMessage, len(value))
	for key, raw := range value {
		cloned[key] = append(json.RawMessage(nil), raw...)
	}
	return cloned
}
