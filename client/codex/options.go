package codex

import (
	"crypto/tls"
	"errors"
	"time"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/processenv"
)

// Limits are per connection. Zero values select DefaultLimits. Negative values
// are rejected. Incoming and outgoing frame limits bound JSON payload bytes, excluding
// stdio delimiters and WebSocket frame headers.
// Late shared Open cleanup has one separate outbound slot and one pending call slot.
// Unanswered starts and running cleanups share a budget of Subscriptions entries.
// Cleanup fences have a separate budget of max(2, Subscriptions) entries.
type Limits struct {
	QuarantineRecords   int
	QuarantineBytes     int
	QuarantineRetention time.Duration
	MaxFrameBytes       int
	OutboundQueue       int
	PendingCalls        int
	Subscriptions       int
	// EventQueue is ignored; event delivery grows with unread backlog.

	// Deprecated: retained for source compatibility; negative values remain invalid.
	EventQueue      int
	DiagnosticBytes int
	// ActiveRequests bounds received server requests until a terminal state.
	ActiveRequests int
	// RequestIdentities bounds distinct request identities retained for this connection.
	// Exhaustion fails explicitly; terminal/replayed requests never regain authority.
	// Use Client.Diagnostics to monitor the remaining capacity.
	RequestIdentities int
	// RequestQueue bounds queued server requests, including terminal unread ones.
	RequestQueue int
	// RequestTimeout is ignored. Native pending requests have no SDK deadline.

	// Deprecated: retained temporarily for source compatibility; negatives are invalid.
	RequestTimeout  time.Duration
	CallTimeout     time.Duration
	WriteTimeout    time.Duration
	ShutdownTimeout time.Duration
}

func DefaultLimits() Limits {
	return Limits{
		QuarantineRecords: 128, QuarantineBytes: 4 << 20, QuarantineRetention: 5 * time.Second,
		MaxFrameBytes: 8 << 20, OutboundQueue: 32, PendingCalls: 128,
		Subscriptions: 32, EventQueue: 128, DiagnosticBytes: 64 << 10,
		RequestIdentities: 4096, ActiveRequests: 128, RequestQueue: 32, RequestTimeout: 0,
		CallTimeout: 30 * time.Second, WriteTimeout: 10 * time.Second,
		ShutdownTimeout: 2 * time.Second,
	}
}

func (limits Limits) normalized() (Limits, error) {
	d := DefaultLimits()
	ints := []struct {
		v   *int
		def int
	}{{&limits.QuarantineRecords, d.QuarantineRecords}, {&limits.QuarantineBytes, d.QuarantineBytes}, {&limits.MaxFrameBytes, d.MaxFrameBytes}, {&limits.OutboundQueue, d.OutboundQueue}, {&limits.PendingCalls, d.PendingCalls}, {&limits.Subscriptions, d.Subscriptions}, {&limits.EventQueue, d.EventQueue}, {&limits.DiagnosticBytes, d.DiagnosticBytes}, {&limits.ActiveRequests, d.ActiveRequests}, {&limits.RequestIdentities, d.RequestIdentities}, {&limits.RequestQueue, d.RequestQueue}}
	for _, x := range ints {
		if *x.v < 0 {
			return limits, errors.New("codex: limits must be nonnegative")
		}
		if *x.v == 0 {
			*x.v = x.def
		}
	}
	ds := []struct {
		v   *time.Duration
		def time.Duration
	}{{&limits.QuarantineRetention, d.QuarantineRetention}, {&limits.CallTimeout, d.CallTimeout}, {&limits.WriteTimeout, d.WriteTimeout}, {&limits.ShutdownTimeout, d.ShutdownTimeout}, {&limits.RequestTimeout, d.RequestTimeout}}
	for _, x := range ds {
		if *x.v < 0 {
			return limits, errors.New("codex: timeouts must be nonnegative")
		}
		if *x.v == 0 {
			*x.v = x.def
		}
	}
	return limits, nil
}

// StdioOptions explicitly selects the child and its initialization. No shell is
// invoked and no executable, credentials, or account is discovered by the SDK.
// Env inherits by default. Use processenv.Complete for an isolated environment.
type StdioOptions struct {
	Executable string
	Args       []string
	Env        processenv.Declaration
	Dir        string
	Initialize types.InitializeParams
	Limits     Limits
}

type ConnectionOptions interface{ codexConnection() }

// DiagnosticSnapshot never contains the child's raw stderr or wire payloads.
// Tail is a bounded sequence of redaction markers. The uint64 counters saturate.
type DiagnosticSnapshot struct {
	StderrBytes        uint64
	UnmatchedResponses uint64
	Notifications      uint64
	Tail               string

	// RequestIdentitiesUsed counts distinct server request identities admitted
	// over this connection's lifetime, including terminal requests. Exact
	// replays do not increase it. The final count is available after close.
	RequestIdentitiesUsed int
	// RequestIdentitiesLimit is the effective Limits.RequestIdentities.
	RequestIdentitiesLimit int
}

type UnixOptions struct {
	Path       string
	Initialize types.InitializeParams
	Limits     Limits
}

// WebSocketOptions selects one optionally authenticated WebSocket endpoint. URL
// must use ws or wss and contain no user info, query, or fragment. BearerToken
// is optional and when set is sent only in the Authorization header.
// TLSConfig is cloned and certificate verification cannot be disabled. Set
// RootCAs to explicitly trust a private certificate authority. Do not mutate
// referenced certificate/configuration data concurrently with construction.
// No HTTP redirects, environment proxies, reconnects, or token refresh occur.
type WebSocketOptions struct {
	URL         string
	BearerToken string
	Initialize  types.InitializeParams
	Limits      Limits
	TLSConfig   *tls.Config
	// AllowInsecureWS permits unencrypted ws to non-loopback hosts. This can
	// expose the bearer token and all protocol data; prefer wss instead.
	AllowInsecureWS bool
}

func (StdioOptions) codexConnection()     {}
func (UnixOptions) codexConnection()      {}
func (WebSocketOptions) codexConnection() {}
