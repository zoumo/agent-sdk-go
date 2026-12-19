// Package opencode connects to an externally managed OpenCode v2 server.
package opencode

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/client/opencode/internal/wire"
)

// ConnectOptions specifies a server origin. HTTP is restricted to loopback.
// Timeout bounds control calls and the SSE handshake, not stream lifetime.
// A zero timeout selects 30 seconds. Each pool has its own connection limit.
type ConnectOptions struct {
	URL             string
	Username        string
	Password        string
	TLSConfig       *tls.Config
	Timeout         time.Duration
	MaxConnsPerHost int
}

type Client struct {
	api                *wire.Client
	origin             string
	username, password string
	control, events    *http.Client
	lifetime           context.Context
	cancel             context.CancelFunc
}

var (
	ErrClosed    = errors.New("opencode: client closed")
	ErrProtocol  = errors.New("opencode: invalid server response")
	ErrRequest   = errors.New("opencode: invalid request")
	ErrTransport = errors.New("opencode: transport failure")
)

// HTTPError omits server-controlled text and request data.
type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string { return fmt.Sprintf("opencode: HTTP %d", e.StatusCode) }

// New validates connection settings without contacting the server.
func New(opts ConnectOptions) (*Client, error) {
	u, err := url.Parse(opts.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || strings.ContainsAny(opts.URL, "?#%") || strings.HasSuffix(u.Host, ":") {
		return nil, ErrRequest
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	local := ip.IsLoopback() || strings.EqualFold(u.Hostname(), "localhost")
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return nil, ErrRequest
	}
	if opts.Timeout < 0 || opts.MaxConnsPerHost < 0 || strings.Contains(opts.Username, ":") {
		return nil, ErrRequest
	}
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}
	if opts.Username == "" && opts.Password != "" {
		opts.Username = "opencode"
	}
	var config *tls.Config
	if opts.TLSConfig != nil {
		config = opts.TLSConfig.Clone()
		if config.InsecureSkipVerify || (config.ServerName != "" && !strings.EqualFold(config.ServerName, u.Hostname())) {
			return nil, ErrRequest
		}
		if config.RootCAs != nil {
			config.RootCAs = config.RootCAs.Clone()
		}
	}
	pool := func(timeout time.Duration) *http.Client {
		return &http.Client{
			Transport: &http.Transport{
				TLSClientConfig:       config,
				MaxConnsPerHost:       opts.MaxConnsPerHost,
				ResponseHeaderTimeout: opts.Timeout,
				TLSHandshakeTimeout:   opts.Timeout,
				IdleConnTimeout:       90 * time.Second,
			},
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	lifetime, cancel := context.WithCancel(context.Background())
	client := &Client{
		origin:   u.Scheme + "://" + u.Host,
		username: opts.Username,
		password: opts.Password,
		control:  pool(opts.Timeout),
		events:   pool(0),
		lifetime: lifetime,
		cancel:   cancel,
	}
	client.api, err = wire.NewClient(client.origin, wire.WithHTTPClient(client.control), wire.WithRequestEditorFn(client.prepare))
	if err != nil {
		cancel()
		return nil, ErrRequest
	}
	return client, nil
}

// Close cancels local calls and subscriptions. The remote sessions survive.
func (c *Client) Close() error {
	c.cancel()
	c.control.CloseIdleConnections()
	c.events.CloseIdleConnections()
	return nil
}

func (c *Client) bind(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(c.lifetime, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (c *Client) failure(ctx context.Context, err error) error {
	if c.lifetime.Err() != nil {
		return ErrClosed
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return ErrTransport
}

func (c *Client) prepare(_ context.Context, req *http.Request) error {
	if c.lifetime.Err() != nil {
		return ErrClosed
	}
	if c.username != "" {
		req.SetBasicAuth(c.username, c.password)
	}
	req.Header.Set("Accept", "application/json")
	return nil
}

func (c *Client) subscribe(ctx context.Context) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.origin+"/api/event", http.NoBody)
	if err != nil {
		return nil, ErrRequest
	}
	if err := c.prepare(ctx, req); err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "text/event-stream")
	res, err := c.events.Do(req)
	if err != nil {
		return nil, c.failure(ctx, err)
	}
	return validateResponse(res, "text/event-stream")
}

func validateResponse(res *http.Response, accept string) (*http.Response, error) {
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		return nil, &HTTPError{StatusCode: res.StatusCode}
	}
	media, _, parseErr := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if (accept == "" && res.StatusCode != http.StatusNoContent) || (accept != "" && (parseErr != nil || media != accept || res.StatusCode != http.StatusOK)) {
		res.Body.Close()
		return nil, ErrProtocol
	}
	return res, nil
}

// Use generated operations with raw HTTP responses so status, media type
// and size are checked before decoding server-controlled data.
func (c *Client) call(ctx context.Context, output any, send func(context.Context) (*http.Response, error)) error {
	ctx, cancel := c.bind(ctx)
	defer cancel()
	res, err := send(ctx)
	if err != nil {
		var requestError *json.UnsupportedValueError
		var unsupported *json.UnsupportedTypeError
		if errors.As(err, &requestError) || errors.As(err, &unsupported) {
			return ErrRequest
		}
		return c.failure(ctx, err)
	}
	accept := "application/json"
	if output == nil {
		accept = ""
	}
	res, err = validateResponse(res, accept)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if output == nil {
		return nil
	}
	const limit = 32 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return c.failure(ctx, err)
	}
	if len(b) > limit || json.Unmarshal(b, output) != nil {
		return ErrProtocol
	}
	return nil
}
