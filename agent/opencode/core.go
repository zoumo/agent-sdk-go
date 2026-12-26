// Package agentopencode connects the unified agent API to OpenCode Server.
package agentopencode

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/agent/internal/corelease"
	"github.com/zoumo/agent-sdk-go/agent/internal/modelcatalog"
	"github.com/zoumo/agent-sdk-go/agent/internal/telemetry"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

type ConnectOptions = opencode.ConnectOptions

func Endpoint(address string) *ConnectOptions { return &ConnectOptions{URL: address} }

type Config struct {
	// Launch and Connect are mutually exclusive. The zero value launches opencode.
	Launch         *LaunchOptions
	Connect        *ConnectOptions
	Tracer         agent.Tracer
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
}

type Core struct {
	leases    *corelease.Core[*connection, *session]
	telemetry telemetry.Telemetry
	models    modelcatalog.Cache
}

var _ agent.Core = (*Core)(nil)

func capabilities() agent.Capabilities {
	return agent.Capabilities{
		Permissions: &agent.PermissionCapabilities{ApprovalRequest: true, Presets: &agent.PermissionPresetCapabilities{FullAccess: true}},
		Tools:       &agent.ToolCapabilities{RestrictLocal: true},
	}
}

func New(config Config) *Core {
	c := &Core{telemetry: telemetry.New("opencode", config.TracerProvider, config.MeterProvider, config.Tracer)}
	var launchOptions LaunchOptions
	if config.Launch != nil {
		launchOptions = *config.Launch
		launchOptions.Args = slices.Clone(launchOptions.Args)
		launchOptions.Env = launchOptions.Env.Clone()
	}
	var opts ConnectOptions
	if config.Connect != nil {
		opts = *config.Connect
		if opts.TLSConfig != nil {
			opts.TLSConfig = opts.TLSConfig.Clone()
			if opts.TLSConfig.RootCAs != nil {
				opts.TLSConfig.RootCAs = opts.TLSConfig.RootCAs.Clone()
			}
		}
	}
	c.leases = corelease.NewShared[*connection, *session](capabilities(), func(ctx context.Context) (*connection, error) {
		if config.Connect == nil {
			return launch(ctx, launchOptions)
		}
		if config.Launch != nil {
			return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "conflicting_connection_options"}
		}
		return connect(ctx, opts, nil)
	}, func(ctx context.Context, conn *connection) error {
		c.models.Clear()
		return releaseConnection(ctx, conn)
	}, (*connection).observe, nil)
	return c
}

func (c *Core) Start(ctx context.Context) (agent.Capabilities, error) {
	ctx, op := c.telemetry.Begin(ctx, telemetry.Start)
	caps, reused, err := c.leases.Start(ctx)
	op.EndLifecycle(reused, err)
	return caps, err
}

func (c *Core) Stop(ctx context.Context) error {
	ctx, op := c.telemetry.Begin(ctx, telemetry.Stop)
	reused, err := c.leases.Stop(ctx)
	op.EndLifecycle(reused, err)
	return err
}

func (c *Core) Wait(ctx context.Context) error { return c.leases.Wait(ctx) }

type connection struct {
	child       *serverProcess
	shutdownErr error
	client      *opencode.Client
	stream      *opencode.Stream
	done        chan struct{}
	cause       error
	mu          sync.Mutex
	sessions    map[string]*session
}

func connect(ctx context.Context, opts ConnectOptions, child *serverProcess) (*connection, error) {
	client, err := opencode.New(opts)
	if err != nil {
		return nil, &agent.Error{Code: agent.ErrorInvalidArgument, Reason: "invalid_endpoint", Cause: err}
	}
	if _, err = client.Info(ctx); err != nil {
		_ = client.Close()
		return nil, nativeError("server_info_failed", err)
	}
	// Start owns cancellation only until the handshake completes.
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	stream, err := client.Subscribe(context.WithoutCancel(ctx))
	if !stop() {
		err = ctx.Err()
	}
	if err != nil {
		_ = client.Close()
		return nil, nativeError("subscribe_failed", err)
	}
	conn := &connection{child: child, client: client, stream: stream, done: make(chan struct{}), sessions: make(map[string]*session)}
	go conn.read()
	return conn, nil
}

func (conn *connection) observe() (<-chan struct{}, func() error) {
	return conn.done, func() error { return conn.cause }
}

func releaseConnection(_ context.Context, conn *connection) error {
	_ = conn.stream.Close()
	<-conn.done
	return errors.Join(conn.shutdownErr, conn.client.Close())
}

func (conn *connection) read() {
	defer conn.finishRead()
	if conn.child != nil {
		defer func() { conn.shutdownErr = conn.child.stop() }()
	}
	for {
		event, err := conn.stream.Recv()
		if err != nil {
			conn.cause = &agent.Error{Code: agent.ErrorUnavailable, Reason: agent.ErrorReasonCoreTerminated, Cause: err}
			return
		}
		s := conn.route(event)
		if s != nil {
			_ = s.incoming.Push(event, 0)
		}
	}
}

func (conn *connection) finishRead() {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	for id, s := range conn.sessions {
		if id == s.id {
			_ = s.incoming.Close(conn.cause)
		}
	}
	close(conn.done)
}

func (conn *connection) detach(id string) {
	conn.mu.Lock()
	defer conn.mu.Unlock()
	for member, s := range conn.sessions {
		if s.id == id {
			delete(conn.sessions, member)
		}
	}
}

func (c *Core) Open(ctx context.Context, o agent.OpenOptions) (_ agent.Session, err error) {
	ctx, op := c.telemetry.Begin(ctx, telemetry.Open)
	defer func() { op.End("", err) }()
	return c.attach(ctx, o, "", false)
}

func (c *Core) Resume(ctx context.Context, o agent.ResumeOptions) (_ agent.Session, err error) {
	ctx, op := c.telemetry.Begin(ctx, telemetry.Resume)
	defer func() { op.End("", err) }()
	if err := o.Validate(); err != nil {
		return nil, corelease.OpenError(err)
	}
	return c.attach(ctx, o.OpenOptions, o.SessionID, o.RequireUnarchived)
}

func (c *Core) attach(ctx context.Context, o agent.OpenOptions, id string, requireUnarchived bool) (agent.Session, error) {
	cfg, err := prepare(o)
	if err != nil {
		return nil, corelease.OpenError(err)
	}
	resume := id != ""
	if !resume {
		id = "ses_" + rand.Text()
	}
	s, err := c.leases.Open(ctx, func(ctx context.Context, conn *connection) (*session, error) {
		conn.mu.Lock()
		select {
		case <-conn.done:
			conn.mu.Unlock()
			return nil, conn.cause
		default:
		}
		if conn.sessions[id] != nil {
			conn.mu.Unlock()
			return nil, &agent.Error{Code: agent.ErrorFailedPrecondition, Reason: "session_already_attached"}
		}
		s := newSession(c, conn, id, cfg)
		conn.sessions[id] = s
		conn.mu.Unlock()
		var err error
		if resume {
			err = s.resume(ctx, cfg, requireUnarchived)
		} else {
			err = s.create(ctx, cfg)
		}
		if err != nil {
			conn.detach(id)
			s.cancel(err)
			_ = s.incoming.Abort(err)
			s.stream.Discard()
			return nil, err
		}
		return s, nil
	})
	if err != nil {
		return nil, corelease.OpenError(err)
	}
	// Start delivery after the lease exists, even if SSE already ended.
	go s.observe()
	return s, nil
}

func unsupported(reason string) error {
	return &agent.Error{Code: agent.ErrorUnsupported, Reason: reason}
}

func nativeError(reason string, err error) error {
	code := agent.ErrorUnavailable
	if httpErr, ok := errors.AsType[*opencode.HTTPError](err); ok && httpErr.StatusCode >= 400 && httpErr.StatusCode < 500 {
		code = agent.ErrorNativeRejected
	}
	return &agent.Error{Code: code, Reason: reason, Cause: err}
}
