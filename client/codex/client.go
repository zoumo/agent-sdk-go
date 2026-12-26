// Package codex provides native long-running Sessions over Codex app-server.
// Open fixes a main identity. Session.Receive is the single FIFO for
// native events, real IncomingRequests and observation evidence.
// Submit retains native turn semantics; results do not close the Session.
// Client is the explicit shared I/O resource and raw extension seam. Native
// request handles retain single-use authority. See README.md for the
// pinned source target and evidence limits.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

type pendingCall struct {
	id        ID
	method    string
	started   bool
	writing   bool
	writeDone chan struct{}
	written   atomic.Bool
	done      chan struct{}
	result    json.RawMessage
	err       error
	finished  bool
	accept    func(json.RawMessage) error
	owner     *Session
}
type outbound struct {
	frame         []byte
	call          *pendingCall
	answer        *answerAttempt
	ctx           context.Context
	written       chan error
	detachedWrite bool
}

// Client owns one app-server connection and, for stdio only, its child process.
// It never reconnects or replays requests. Calls are
// safe concurrently; a context only cancels local waiting, never server execution.
type Client struct {
	mu                 sync.Mutex
	limits             Limits
	terminalClosed     bool
	closing            bool
	transport          connectionTransport
	queue              chan outbound
	pending            map[ID]*pendingCall
	lateReleaseQueue   chan outbound
	lateRelease        *pendingCall
	lateReleaseReady   chan struct{}
	reverse            map[ID]*requestState
	requestHistory     map[requestKey]*requestState
	ownership          sessionOwnership
	quarantine         []UnattributedRecord
	quarantineBytes    int
	quarantineSequence uint64
	quarantineEvicted  uint64
	quarantineExpired  uint64
	quarantineTimer    *time.Timer
	nextID             int64
	ready              bool
	experimentalAPI    bool
	cause              error
	done               chan struct{}
	cleaned            chan struct{}
	readDone           chan struct{}
	closeErr           error
	serverInfo         json.RawMessage
	diag               DiagnosticSnapshot
	workers            sync.WaitGroup
}

// NewStdio starts the explicitly selected executable, completes initialize then
// writes initialized before returning. SDK-owned app-server invocations enable
// mcp_2026_07_28 unless the caller already selected the feature. The context
// bounds construction only.
func NewStdio(ctx context.Context, options StdioOptions) (*Client, error) {
	if ctx == nil {
		return nil, errors.New("codex: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if options.Executable == "" {
		return nil, errors.New("codex: executable is required")
	}
	options.Args = withModernMCPArgs(options.Args)
	limits, err := options.Limits.normalized()
	if err != nil {
		return nil, err
	}
	transport, err := startStdioFrameTransport(ctx, options, limits)
	if err != nil {
		return nil, err
	}
	c := newClient(limits)
	c.transport = transport
	//nolint:contextcheck // The connection reader and its cleanup outlive initialization.
	c.workers.Go(func() { defer close(c.readDone); c.readLoop() })
	c.workers.Go(c.writeLoop)
	c.workers.Go(c.drainStderr)
	c.workers.Go(func() { c.watchOwnedProcessExit(transport.process) })
	go c.cleanup()
	return c.initialize(ctx, options.Initialize)
}

func newClient(limits Limits) *Client {
	c := &Client{
		limits: limits, queue: make(chan outbound, limits.OutboundQueue), pending: make(map[ID]*pendingCall),
		lateReleaseQueue: make(chan outbound, 1),
		reverse:          make(map[ID]*requestState), requestHistory: make(map[requestKey]*requestState),
		done: make(chan struct{}), cleaned: make(chan struct{}), readDone: make(chan struct{}),
	}
	c.ownership.client = c
	return c
}

// WithDefaultInitializeCapabilities enables experimentalApi when it is omitted.
// It preserves explicit capability options and other handshake fields.
func WithDefaultInitializeCapabilities(params types.InitializeParams) types.InitializeParams {
	capabilities, _ := params.Capabilities.Get()
	if !capabilities.ExperimentalAPI.IsSet() {
		capabilities.ExperimentalAPI = types.Some(true)
		params.Capabilities = types.Some(capabilities)
	}
	return params
}

func (c *Client) initialize(ctx context.Context, params types.InitializeParams) (*Client, error) {
	params = WithDefaultInitializeCapabilities(params)
	capabilities, _ := params.Capabilities.Get()
	c.experimentalAPI = capabilities.ExperimentalAPI.ValueOr(false)
	var info types.InitializeResponse
	err := c.call(ctx, "initialize", params, &info, true)
	if err != nil {
		c.fail(err)
		_ = c.Close()
		return nil, err
	}
	// Keep immutable raw server info: caller mutations cannot race the client.
	c.serverInfo, err = json.Marshal(info)
	if err == nil {
		err = c.notify(ctx, "initialized")
	}
	if err != nil {
		c.fail(err)
		_ = c.Close()
		return nil, err
	}
	c.mu.Lock()
	if c.cause != nil {
		err = c.cause
	} else {
		c.ready = true
	}
	c.mu.Unlock()
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) ServerInfo() types.InitializeResponse {
	var v types.InitializeResponse
	_ = json.Unmarshal(c.serverInfo, &v)
	return v
}

func (c *Client) StartThread(ctx context.Context, p types.ThreadStartParams) (types.ThreadStartResponse, error) {
	var r types.ThreadStartResponse
	err := c.Call(ctx, "thread/start", p, &r)
	return r, err
}

// ListThreads returns one native thread/list page. It does not create a Session,
// attach threads, or fetch further pages. Defaults and filters belong to the server.
func (c *Client) ListThreads(ctx context.Context, p types.ThreadListParams) (types.ThreadListResponse, error) {
	var r types.ThreadListResponse
	err := c.Call(ctx, "thread/list", p, &r)
	return r, err
}

// ReadThread reads native metadata (prefer IncludeTurns: types.Some(false)).
// It does not resume or subscribe, even when this connection owns a Session.
func (c *Client) ReadThread(ctx context.Context, p types.ThreadReadParams) (types.ThreadReadResponse, error) {
	var r types.ThreadReadResponse
	err := c.Call(ctx, "thread/read", p, &r)
	return r, err
}

// StartTurn returns only the native response. Events, including early or stale
// completions, never change its result. Open a Session before starting a turn to retain its native facts.
func (c *Client) StartTurn(ctx context.Context, p types.TurnStartParams) (types.TurnStartResponse, error) {
	var r types.TurnStartResponse
	err := c.ownership.call(ctx, p.ThreadID, "turn/start", p, &r)
	return r, err
}

// InterruptTurn explicitly requests interruption of the caller's native turn.
// A successful acknowledgement is not evidence that execution has completed.
func (c *Client) InterruptTurn(ctx context.Context, p types.TurnInterruptParams) (types.TurnInterruptResponse, error) {
	var r types.TurnInterruptResponse
	err := c.Call(ctx, "turn/interrupt", p, &r)
	return r, err
}

// Call invokes a raw protocol extension with the same bounds and no-replay rules
// as typed operations. nil params omits params; json.RawMessage("null") sends null.
// A nil result discards the result. Raw calls do not certify method support.
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	return c.call(ctx, method, params, result, false)
}

func (c *Client) call(ctx context.Context, method string, params, result any, initializing bool) error {
	return c.callOwned(ctx, method, params, result, initializing, nil, nil)
}

func (c *Client) callOwned(ctx context.Context, method string, params, result any, initializing bool, accept func(json.RawMessage) error, owner *Session) error {
	return c.callOwnedWithTrace(ctx, method, params, result, initializing, accept, owner, nil)
}

func (c *Client) callOwnedWithTrace(ctx context.Context, method string, params, result any, initializing bool, accept func(json.RawMessage) error, owner *Session, trace *types.W3cTraceContext) error {
	return c.callWithOptions(ctx, method, params, result, callOptions{
		initializing: initializing, accept: accept, owner: owner, trace: trace,
	})
}

type callOptions struct {
	initializing bool
	accept       func(json.RawMessage) error
	owner        *Session
	trace        *types.W3cTraceContext
	sharedStart  bool
	lateRelease  *lateReleaseTarget
}

func (c *Client) callWithOptions(ctx context.Context, method string, params, result any, options callOptions) error {
	fail := func(id ID, dispatch DispatchState, err error) error {
		return &CallError{Method: method, ID: id, Dispatch: dispatch, Cause: err}
	}
	if ctx == nil {
		return fail(ID{}, NotSent, errors.New("codex: nil context"))
	}
	ctx, cancel := context.WithTimeout(ctx, c.limits.CallTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return fail(ID{}, NotSent, err)
	}
	if method == "" || (!options.initializing && (method == "initialize" || method == "initialized")) {
		return fail(ID{}, NotSent, fmt.Errorf("%w: reserved or empty method", ErrProtocol))
	}
	var raw json.RawMessage
	if params != nil {
		var err error
		raw, err = json.Marshal(params)
		if err != nil {
			return fail(ID{}, NotSent, err)
		}
	}
	lateRelease := options.lateRelease != nil
	c.mu.Lock()
	for lateRelease && !c.closing && !c.terminalClosed && !c.streamsInputHalfClosed() &&
		c.nextID < math.MaxInt64 && (c.lateRelease != nil || len(c.lateReleaseQueue) != 0) {
		if c.lateReleaseReady == nil {
			c.lateReleaseReady = make(chan struct{})
		}
		capacity := c.lateReleaseReady
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return fail(ID{}, NotSent, ctx.Err())
		case <-capacity:
		}
		c.mu.Lock()
	}
	if c.cause != nil {
		err := c.cause
		c.mu.Unlock()
		return fail(ID{}, NotSent, err)
	}
	if lateRelease && (c.closing || c.terminalClosed) {
		c.mu.Unlock()
		return fail(ID{}, NotSent, ErrClosed)
	}
	if c.streamsInputHalfClosed() {
		c.mu.Unlock()
		return fail(ID{}, NotSent, ErrInputClosed)
	}
	if options.owner != nil && options.owner.closed {
		c.mu.Unlock()
		return fail(ID{}, NotSent, ErrClosed)
	}
	if !options.initializing && !c.ready {
		c.mu.Unlock()
		return fail(ID{}, NotSent, fmt.Errorf("%w: not initialized", ErrProtocol))
	}
	if (!lateRelease && len(c.pending) >= c.limits.PendingCalls) || c.nextID == math.MaxInt64 {
		c.mu.Unlock()
		return fail(ID{}, NotSent, ErrLimit)
	}
	c.nextID++
	id := IntegerID(c.nextID)
	frame, err := json.Marshal(struct {
		ID     ID                     `json:"id"`
		Method string                 `json:"method"`
		Params json.RawMessage        `json:"params,omitempty"`
		Trace  *types.W3cTraceContext `json:"trace,omitempty"`
	}{id, method, raw, options.trace})
	if err != nil {
		c.mu.Unlock()
		return fail(id, NotSent, err)
	}
	if len(frame) > c.limits.MaxFrameBytes {
		c.mu.Unlock()
		return fail(id, NotSent, ErrFrameTooLarge)
	}
	if err = ctx.Err(); err != nil {
		c.mu.Unlock()
		return fail(id, NotSent, err)
	}
	p := &pendingCall{id: id, method: method, done: make(chan struct{}), accept: options.accept, owner: options.owner}
	target := c.queue
	if lateRelease {
		target = c.lateReleaseQueue
	}
	detachedWrite := options.sharedStart || lateRelease
	select {
	case target <- outbound{frame: frame, call: p, ctx: ctx, detachedWrite: detachedWrite}:
		if lateRelease {
			c.lateRelease = p
		} else {
			c.pending[id] = p
		}
	default:
		c.mu.Unlock()
		return fail(id, NotSent, ErrLimit)
	}
	c.mu.Unlock()
	select {
	case <-p.done:
	case <-ctx.Done():
		c.mu.Lock()
		writing := false
		if !p.finished {
			writing = p.writing && !detachedWrite
			dispatch := NotSent
			if p.started {
				dispatch = OutcomeUnknown
				if !c.closing && !c.terminalClosed {
					if options.sharedStart {
						c.ownership.rememberLateStartLocked(id)
					}
					if lateRelease {
						// The reader can match a late reply as soon as the pending slot is freed.
						c.ownership.rememberLateReleaseLocked(id, *options.lateRelease)
					}
				}
			}
			c.finishLocked(p, nil, fail(id, dispatch, ctx.Err()))
		}
		c.mu.Unlock()
		// Shared Open and its cleanup leave already-started writes to the writer deadline.
		if writing {
			c.fail(ctx.Err())
		}
	}
	// The reader can finish an input RPC before WriteFrame returns.
	// Keep the response authoritative even if the caller stops waiting.
	if input, ok := ctx.Value(codexbridge.InputWriteKey{}).(*codexbridge.InputWrite); ok && p.owner != nil {
		c.mu.Lock()
		if p.writing {
			p.writeDone = make(chan struct{})
			input.Done = p.writeDone
		}
		c.mu.Unlock()
		if input.Done != nil {
			select {
			case <-input.Done:
			case <-ctx.Done():
			case <-c.done:
			case <-p.owner.done:
			}
		}
	}
	if p.err != nil {
		return p.err
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(p.result, result); err != nil {
		return fail(id, Responded, fmt.Errorf("%w: decode %s result: %w", ErrProtocol, method, err))
	}
	return nil
}

func (c *Client) notify(ctx context.Context, method string) error {
	ctx, cancel := context.WithTimeout(ctx, c.limits.CallTimeout)
	defer cancel()
	frame, err := json.Marshal(struct {
		Method string `json:"method"`
	}{method})
	if err != nil {
		return err
	}
	written := make(chan error, 1)
	select {
	case <-c.done:
		return c.Err()
	case <-ctx.Done():
		return ctx.Err()
	case c.queue <- outbound{frame: frame, ctx: ctx, written: written}:
	}
	select {
	case err := <-written:
		return err
	case <-c.done:
		return c.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) writeLoop() {
	for {
		var m outbound
		var lateRelease bool
		select {
		case <-c.done:
			return
		case m = <-c.queue:
		case m = <-c.lateReleaseQueue:
			lateRelease = true
		}
		c.mu.Lock()
		if lateRelease {
			c.signalLateReleaseCapacityLocked()
		}
		if c.cause != nil {
			c.mu.Unlock()
			return
		}
		if c.streamsInputHalfClosed() {
			if m.answer != nil {
				m.answer.finishLocked(ErrInputClosed)
			}
			if m.call != nil {
				c.finishLocked(m.call, nil, &CallError{Method: m.call.method, ID: m.call.id, Dispatch: NotSent, Cause: ErrInputClosed})
			}
			c.mu.Unlock()
			if m.written != nil {
				m.written <- ErrInputClosed
			}
			continue
		}
		if err := m.ctx.Err(); err != nil {
			if m.answer != nil {
				m.answer.finishLocked(err)
			}
			if m.call != nil {
				c.finishLocked(m.call, nil, &CallError{Method: m.call.method, ID: m.call.id, Dispatch: NotSent, Cause: err})
			}
			c.mu.Unlock()
			if m.written != nil {
				m.written <- err
			}
			continue
		}
		if m.answer != nil {
			if m.answer.finished {
				c.mu.Unlock()
				continue
			}
			m.answer.started = true
			m.answer.writing = true
		}
		if m.call != nil {
			if m.call.finished {
				c.mu.Unlock()
				continue
			}
			m.call.started = true
			m.call.writing = true
		}
		c.mu.Unlock()
		var finished atomic.Bool
		timer := time.AfterFunc(c.limits.WriteTimeout, func() {
			if finished.CompareAndSwap(false, true) {
				c.fail(ErrWriteTimeout)
			}
		})
		writeCtx := m.ctx
		if m.detachedWrite {
			writeCtx = context.WithoutCancel(writeCtx)
		}
		err := c.transport.WriteFrame(writeCtx, m.frame)
		if m.call != nil {
			// The reader can settle this call with EOF while this goroutine
			// waits for c.mu after WriteFrame returns.
			m.call.written.Store(err == nil)
		}
		finished.Store(true)
		timer.Stop()
		c.mu.Lock()
		if m.answer != nil {
			m.answer.writing = false
			m.answer.finishLocked(err)
		}
		if m.call != nil {
			m.call.writing = false
			if m.call.writeDone != nil {
				close(m.call.writeDone)
			}
			if errors.Is(err, ErrInputClosed) {
				dispatch := NotSent
				if m.call.started {
					dispatch = OutcomeUnknown
				}
				c.finishLocked(m.call, nil, &CallError{Method: m.call.method, ID: m.call.id, Dispatch: dispatch, Cause: ErrInputClosed})
			}
		}
		c.mu.Unlock()
		if m.written != nil {
			m.written <- err
		}
		if err != nil && !errors.Is(err, ErrInputClosed) {
			c.fail(err)
			return
		}
	}
}

func (c *Client) finishLocked(p *pendingCall, result json.RawMessage, err error) {
	if p.finished {
		return
	}
	if c.lateRelease == p {
		c.lateRelease = nil
		c.signalLateReleaseCapacityLocked()
	} else {
		delete(c.pending, p.id)
	}
	p.result = result
	if failure, ok := errors.AsType[*CallError](err); ok {
		failure.Written = p.written.Load()
	}
	p.err = err
	p.finished = true
	close(p.done)
}

func (c *Client) signalLateReleaseCapacityLocked() {
	if c.lateReleaseReady != nil {
		close(c.lateReleaseReady)
		c.lateReleaseReady = nil
	}
}

func (c *Client) finishLateReleaseLocked(cause error) {
	if p := c.lateRelease; p != nil {
		dispatch := NotSent
		if p.started {
			dispatch = OutcomeUnknown
		}
		c.finishLocked(p, nil, &CallError{Method: p.method, ID: p.id, Dispatch: dispatch, Cause: cause})
	}
	c.signalLateReleaseCapacityLocked()
}

func (c *Client) fail(cause error) {
	c.terminate(cause, true)
}

func (c *Client) terminate(cause error, abort bool) {
	if cause == nil {
		cause = ErrClosed
	}
	c.mu.Lock()
	if c.cause != nil || c.terminalClosed {
		c.mu.Unlock()
		return
	}
	if !abort {
		if process, ok := c.LocalProcess(); ok {
			process.expectExit()
		}
	}
	c.cause = cause
	c.terminalClosed = true
	c.finishLateReleaseLocked(cause)
	c.ownership.clearLateStartsLocked()
	for _, p := range c.pending {
		state := NotSent
		if p.started {
			state = OutcomeUnknown
		}
		c.finishLocked(p, nil, &CallError{Method: p.method, ID: p.id, Dispatch: state, Cause: cause})
	}
	for _, r := range c.reverse {
		if r.attempt != nil {
			r.attempt.finishLocked(cause)
		} else {
			r.finishLocked(cause)
		}
	}
	for s := range c.ownership.sessionsLocked() {
		terminal := cause
		if errors.Is(cause, ErrClosed) {
			terminal = nil
		}
		s.finishLocked(terminal)
	}
	c.requestHistory = nil
	close(c.done)
	c.mu.Unlock()
	if abort && c.transport != nil {
		c.transport.Abort()
	}
}

func (c *Client) cleanup() {
	shutdown := c.transport.Shutdown(c.done, c.readDone, c.limits.ShutdownTimeout)
	c.applyTransportShutdown(shutdown)
	c.finishCleanup()
}

func (c *Client) finishCleanup() {
	c.workers.Wait()
	// Release queued frame payloads after the writer has exited.
	for {
		select {
		case <-c.queue:
		case <-c.lateReleaseQueue:
		default:
			if process, ok := c.LocalProcess(); ok {
				process.recordRelease(c.closeErr)
			}
			close(c.cleaned)
			return
		}
	}
}

func (c *Client) applyTransportShutdown(shutdown transportShutdown) {
	input := c.transport.StreamInput()
	if shutdown.waitErr != nil {
		// Close is a request to stop this connection, not permission to hide
		// the peer's authoritative completion failure. Replace only a generic
		// local-close or premature-EOF cause; a specific terminal cause wins.
		c.authoritativeStreamFailure(shutdown.waitErr)
	}

	c.mu.Lock()
	terminal := c.terminalClosed
	closing := c.closing
	c.mu.Unlock()
	switch {
	case terminal:
	case shutdown.waitErr != nil:
		c.fail(shutdown.waitErr)
	case input == nil:
		c.fail(ErrShutdownTimeout)
	case !input.InputHalfClosed():
		c.fail(ErrShutdownTimeout)
	case !shutdown.readEOF || !shutdown.readComplete:
		if !closing {
			c.fail(fmt.Errorf("%w: peer ended without an input-acknowledged EOF", ErrUnexpectedEOF))
		}
	default:
		c.completeStream()
	}

	c.mu.Lock()
	if c.closeErr == nil && shutdown.closeErr != nil {
		c.closeErr = shutdown.closeErr
	}
	if input != nil && c.closeErr == nil && c.cause != nil && !errors.Is(c.cause, ErrClosed) {
		c.closeErr = c.cause
	}
	c.mu.Unlock()
}

func (c *Client) authoritativeStreamFailure(cause error) {
	c.mu.Lock()
	terminal := c.terminalClosed
	generic := c.cause == nil || errors.Is(c.cause, ErrClosed) || errors.Is(c.cause, ErrUnexpectedEOF)
	if terminal && generic {
		c.cause = cause
	}
	c.mu.Unlock()
	if !terminal {
		c.fail(cause)
	}
}

func (c *Client) completeStream() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.terminalClosed {
		return
	}
	c.terminalClosed = true
	c.cause = nil
	c.finishLateReleaseLocked(ErrClosed)
	c.ownership.clearLateStartsLocked()
	for session := range c.ownership.sessionsLocked() {
		session.finishLocked(nil)
	}
	close(c.done)
}

func (c *Client) streamsInputHalfClosed() bool {
	input := c.transport.StreamInput()
	return input != nil && input.InputHalfClosed()
}

// CloseInput half-closes the SDK outbound writer while retaining the reader for
// final peer frames. It is intended for stream transports.
func (c *Client) CloseInput() error {
	input := c.transport.StreamInput()
	if input == nil {
		return ErrStreamRequired
	}
	return input.CloseInput()
}

func awaitUntil(ch <-chan struct{}, until time.Time) bool {
	timer := time.NewTimer(max(time.Until(until), 0))
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

// Close is idempotent and bounded. A remote client closes only its socket. A
// stdio client closes stdin, allows a bounded grace period, then kills only the
// child it started and waits for reaping. It never sends a protocol shutdown RPC
// or kills an unrelated process, process group, or remote server.
func (c *Client) Close() error {
	c.mu.Lock()
	if c.transport.StreamInput() != nil {
		c.closing = true
	}
	terminal := c.terminalClosed
	c.mu.Unlock()
	if !terminal {
		c.terminate(ErrClosed, false)
	}
	<-c.cleaned
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeErr
}
func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) Err() error            { c.mu.Lock(); defer c.mu.Unlock(); return c.cause }

// Diagnostics returns a point-in-time snapshot for this connection.
func (c *Client) Diagnostics() DiagnosticSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	snapshot := c.diag
	snapshot.RequestIdentitiesLimit = c.limits.RequestIdentities
	return snapshot
}

func saturatingAdd(a, b uint64) uint64 {
	if math.MaxUint64-a < b {
		return math.MaxUint64
	}
	return a + b
}

func (c *Client) drainStderr() {
	reader := c.transport.StderrReader()
	if reader == nil {
		return
	}
	buf := make([]byte, 4096)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			c.mu.Lock()
			c.diag.StderrBytes = saturatingAdd(c.diag.StderrBytes, uint64(n))
			c.diag.Tail += "[stderr redacted]\n"
			if len(c.diag.Tail) > c.limits.DiagnosticBytes {
				c.diag.Tail = c.diag.Tail[len(c.diag.Tail)-c.limits.DiagnosticBytes:]
			}
			c.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}
