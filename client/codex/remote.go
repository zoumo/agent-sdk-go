package codex

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	"github.com/coder/websocket"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

type websocketEndpoint struct {
	url             string
	unixPath        string
	header          http.Header
	tlsConfig       *tls.Config
	requireLoopback bool
}

type handshakeError int

func (status handshakeError) Error() string {
	return fmt.Sprintf("%s: handshake HTTP status %d", ErrRemoteTransport, status)
}

func (status handshakeError) HTTPStatusCode() int { return int(status) }
func (status handshakeError) Unwrap() error       { return ErrRemoteTransport }

func NewUnix(ctx context.Context, options UnixOptions) (*Client, error) {
	if !filepath.IsAbs(options.Path) || strings.ContainsRune(options.Path, 0) {
		return nil, errors.New("codex: absolute Unix socket path required")
	}
	endpoint := websocketEndpoint{url: "ws://localhost/", unixPath: options.Path}
	return endpoint.connect(ctx, options.Limits, options.Initialize)
}

// NewWebSocket opens exactly one WS/WSS connection, completes initialize, and
// writes initialized before returning. Context and CallTimeout bound the whole
// construction. Cancellation after construction does not close the client.
// Reconnecting requires a new explicit NewWebSocket call and initialization.
func NewWebSocket(ctx context.Context, options WebSocketOptions) (*Client, error) {
	u, err := url.Parse(options.URL)
	// Never quote a URL or a parser error: either may contain credentials.
	if err != nil || u == nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(options.URL, "#") {
		return nil, errors.New("codex: remote URL requires ws/wss and no user info, query, or fragment")
	}
	var header http.Header
	if options.BearerToken != "" {
		if !validBearer(options.BearerToken) {
			return nil, errors.New("codex: explicit valid bearer token is required")
		}
		if strings.Contains(options.URL, options.BearerToken) || strings.Contains(u.Path, options.BearerToken) {
			return nil, errors.New("codex: bearer token must not appear in remote URL")
		}
		header = http.Header{"Authorization": {"Bearer " + options.BearerToken}}
	}
	if u.Scheme == "ws" && !options.AllowInsecureWS && !loopbackHost(u.Hostname()) {
		return nil, errors.New("codex: non-loopback ws requires AllowInsecureWS; prefer wss")
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if options.TLSConfig != nil {
		config = options.TLSConfig.Clone()
		if config.InsecureSkipVerify {
			return nil, errors.New("codex: TLS certificate verification cannot be disabled")
		}
		if config.MinVersion < tls.VersionTLS12 {
			config.MinVersion = tls.VersionTLS12
		}
		if config.RootCAs != nil {
			config.RootCAs = config.RootCAs.Clone()
		}
	}
	endpoint := websocketEndpoint{
		url:             u.String(),
		header:          header,
		tlsConfig:       config,
		requireLoopback: u.Scheme == "ws" && !options.AllowInsecureWS,
	}
	return endpoint.connect(ctx, options.Limits, options.Initialize)
}

func (limits Limits) normalizedRemote() (Limits, error) {
	limits, err := limits.normalized()
	if err == nil && int64(limits.MaxFrameBytes) == math.MaxInt64 {
		return Limits{}, errors.New("codex: remote frame limit is too large")
	}
	return limits, err
}

func (endpoint websocketEndpoint) connect(ctx context.Context, limits Limits, initialize types.InitializeParams) (*Client, error) {
	if ctx == nil {
		return nil, errors.New("codex: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	limits, err := limits.normalizedRemote()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, limits.CallTimeout)
	defer cancel()
	// No ambient proxy or default-client mutation. Redirects are refused even
	// on the same origin, before a second Authorization header can be sent.
	dialer := &net.Dialer{Timeout: limits.CallTimeout}
	dial := dialer.DialContext
	if owned, ok := ctx.Value(codexbridge.DialKey{}).(codexbridge.Dial); ok {
		dial = func(_ context.Context, network, address string) (net.Conn, error) {
			return owned(ctx, network, address)
		}
	}
	var dialMu sync.Mutex
	var stopDialWatchers []func() bool
	stopWatchingDial := func() {
		dialMu.Lock()
		defer dialMu.Unlock()
		for _, stop := range stopDialWatchers {
			stop()
		}
		stopDialWatchers = nil
	}
	defer stopWatchingDial()
	dialContext := func(dialCtx context.Context, network, address string) (net.Conn, error) {
		if endpoint.unixPath != "" {
			network, address = "unix", endpoint.unixPath
		}
		conn, err := dial(dialCtx, network, address)
		if err != nil {
			return nil, err
		}
		if endpoint.requireLoopback {
			address, ok := conn.RemoteAddr().(*net.TCPAddr)
			if !ok || !address.IP.IsLoopback() {
				_ = conn.Close()
				return nil, ErrRemoteTransport
			}
		}
		// A malformed HTTP 101 upgrade can make a WebSocket library drain a
		// hijacked body after net/http has detached request cancellation. Keep
		// the actual socket deadline-bound until Dial finishes, then detach.
		stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
		dialMu.Lock()
		stopDialWatchers = append(stopDialWatchers, stop)
		dialMu.Unlock()
		return conn, nil
	}
	transport := &http.Transport{DialContext: dialContext, TLSClientConfig: endpoint.tlsConfig, TLSHandshakeTimeout: limits.CallTimeout, ResponseHeaderTimeout: limits.CallTimeout, MaxResponseHeaderBytes: 64 << 10}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: remoteRoundTripper{transport}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	conn, response, err := websocket.Dial(ctx, endpoint.url, &websocket.DialOptions{HTTPClient: client, HTTPHeader: endpoint.header, CompressionMode: websocket.CompressionDisabled}) //nolint:bodyclose // websocket.Dial owns the handshake body.
	stopWatchingDial()
	if err == nil && ctx.Err() != nil {
		_ = conn.CloseNow()
		err = ctx.Err()
	}
	if err != nil {
		cause := ctx.Err()
		var networkError net.Error
		if cause == nil && errors.Is(err, context.Canceled) {
			cause = context.Canceled
		}
		if cause == nil && (errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout())) {
			cause = context.DeadlineExceeded
		}
		if cause != nil {
			return nil, fmt.Errorf("%w: dial: %w", ErrRemoteTransport, cause)
		}
		if response != nil {
			// A 101 response with an unusable WebSocket body is a malformed
			// upgrade. Keep construction bounded by the caller context while
			// the dialer releases the upgraded socket.
			if response.StatusCode == http.StatusSwitchingProtocols {
				<-ctx.Done()
				return nil, fmt.Errorf("%w: dial: %w", ErrRemoteTransport, ctx.Err())
			}
			return nil, handshakeError(response.StatusCode)
		}
		return nil, fmt.Errorf("%w: dial or TLS handshake failed", ErrRemoteTransport)
	}
	conn.SetReadLimit(int64(limits.MaxFrameBytes))
	c := newClient(limits)
	frames := newWebsocketFrameTransport(conn, limits.MaxFrameBytes)
	c.transport = frames
	//nolint:contextcheck // The connection reader and its cleanup outlive initialization.
	c.workers.Go(func() { defer close(c.readDone); c.readLoop() })
	c.workers.Go(c.writeLoop)
	go c.cleanup()
	return c.initialize(ctx, initialize)
}

func validBearer(s string) bool {
	if s == "" {
		return false
	}
	padding := false
	for _, r := range s {
		if r == '=' {
			padding = true
			continue
		}
		if padding || (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("-._~+/", r) {
			return false
		}
	}
	return s[0] != '='
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
