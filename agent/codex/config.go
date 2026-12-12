package agentcodex

import (
	"cmp"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

type LaunchOptions struct {
	Executable string
	Args       []string
	Env        processenv.Declaration
	Dir        string
	Listen     string
}

type ConnectOptions struct {
	URL       string
	TLSConfig *tls.Config
}

func Endpoint(address string) *ConnectOptions { return &ConnectOptions{URL: address} }

type Config struct {
	Launch     *LaunchOptions
	Connect    *ConnectOptions
	Initialize types.InitializeParams
	Limits     codex.Limits
	// Tracer optionally creates a local span for each admitted StartOrSteer.
	Tracer agent.Tracer

	// TracerProvider and MeterProvider default to the host's OpenTelemetry providers.
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
}

func freezeConnection(config Config) (codex.ConnectionOptions, *codex.StdioOptions, error) {
	invalid := func(message string) (codex.ConnectionOptions, *codex.StdioOptions, error) {
		return nil, nil, adapterError(agent.ErrorInvalidArgument, ErrorReasonCoreStartFailed, message, nil)
	}
	if config.Connect != nil && config.Launch != nil {
		return invalid("Launch and Connect are mutually exclusive")
	}
	var child *codex.StdioOptions
	endpoint := config.Connect
	if endpoint == nil {
		launch := LaunchOptions{}
		if config.Launch != nil {
			launch = *config.Launch
		}
		args := slices.Clone(launch.Args)
		for _, arg := range args {
			flag, _, _ := strings.Cut(arg, "=")
			if flag == "--listen" || flag == "--stdio" || strings.HasPrefix(flag, "--ws-") {
				return invalid("transport flags are reserved for Launch.Listen")
			}
		}
		if len(args) == 0 {
			args = []string{"app-server"}
		}
		child = &codex.StdioOptions{Executable: cmp.Or(launch.Executable, "codex"), Args: args, Env: launch.Env.Clone(), Dir: launch.Dir, Initialize: config.Initialize, Limits: config.Limits}
		if launch.Listen == "" {
			return *child, nil, nil
		}
		if !slices.Contains(args, "app-server") {
			args = append(args, "app-server")
		}
		args = append(args, "--listen", launch.Listen)
		child.Args = args
		endpoint = Endpoint(launch.Listen)
	}
	parsed, err := url.Parse(endpoint.URL)
	if err != nil || parsed.User != nil || parsed.Opaque != "" || strings.ContainsAny(endpoint.URL, "?#") || strings.ContainsRune(parsed.Path, 0) {
		return invalid("invalid Codex endpoint")
	}
	if endpoint.TLSConfig != nil && (parsed.Scheme != "wss" || endpoint.TLSConfig.InsecureSkipVerify) {
		return invalid("TLS requires verified wss")
	}
	switch parsed.Scheme {
	case "unix":
		if parsed.Host != "" || !strings.HasPrefix(endpoint.URL, "unix:///") || !strings.HasPrefix(parsed.Path, "/") || parsed.Path == "/" {
			return invalid("absolute Unix socket path required")
		}
		return codex.UnixOptions{Path: parsed.Path, Initialize: config.Initialize, Limits: config.Limits}, child, nil
	case "ws", "wss":
		host := parsed.Hostname()
		ip := net.ParseIP(host)
		if host == "" || strings.HasSuffix(parsed.Host, ":") || (parsed.Scheme == "ws" && !ip.IsLoopback() && !strings.EqualFold(host, "localhost")) {
			return invalid("invalid WebSocket host or non-loopback ws")
		}
		if parsed.Port() != "" {
			port, err := strconv.ParseUint(parsed.Port(), 10, 16)
			if err != nil || port == 0 {
				return invalid("invalid WebSocket port")
			}
		}
		if child != nil && (parsed.Scheme != "ws" || !ip.IsLoopback() || parsed.Port() == "" || parsed.Path != "") {
			return invalid("Listen requires ws://loopback-IP:port")
		}
		options := codex.WebSocketOptions{URL: endpoint.URL, Initialize: config.Initialize, Limits: config.Limits}
		if endpoint.TLSConfig != nil {
			options.TLSConfig = endpoint.TLSConfig.Clone()
			if roots := options.TLSConfig.RootCAs; roots != nil {
				options.TLSConfig.RootCAs = roots.Clone()
			}
		}
		return options, child, nil
	default:
		return invalid("expected unix, ws or wss endpoint")
	}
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
