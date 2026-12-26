package antigravity

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
)

// ConnectionOptions selects capabilities and bounds ACP work on one connection.
type ConnectionOptions struct {
	ElicitationForm bool
	Limits          Limits
}

// Client owns one ACP connection and up to one session. Start or attach a
// fresh Client for each session. Initialize is the first RPC on a connection.
type Client struct {
	protocol  *acpV1
	transport *wireTransport
	process   *process

	lifetime      context.Context
	done          chan struct{}
	events        []queuedEvent
	eventMu       sync.Mutex
	eventReady    chan struct{}
	eventsClosed  bool
	eventsDrained chan struct{}

	sessionMu     sync.Mutex
	sessionOpened bool
	closeErr      error
	releaseErr    error
}

type queuedEvent struct {
	event     Event
	bootstrap bool
}

// Connect attaches to a caller-supplied framed endpoint.
func Connect(endpoint Transport, options ConnectionOptions) (*Client, error) {
	if endpoint == nil {
		return nil, errors.New("antigravity: nil transport")
	}
	limits, err := options.Limits.defaults()
	if err != nil {
		return nil, err
	}
	closeEndpoint := func(error) error { return endpoint.Close() }
	return newClient(newWireTransport(framedTransport{endpoint}, limits, closeEndpoint), options, nil), nil
}

// Attach attaches to newline-delimited ACP streams. Input writes go to the
// peer and output reads come from it. Close must unblock both streams.
func Attach(input io.WriteCloser, output io.ReadCloser, options ConnectionOptions) (*Client, error) {
	if input == nil || output == nil {
		return nil, errors.New("antigravity: nil stdio stream")
	}
	limits, err := options.Limits.defaults()
	if err != nil {
		return nil, err
	}
	return attach(input, output, limits, options, nil), nil
}

func attach(input io.WriteCloser, output io.ReadCloser, limits Limits, options ConnectionOptions, proc *process) *Client {
	closeEndpoint := func(error) error {
		return errors.Join(closeStream(input), closeStream(output))
	}
	if proc != nil {
		closeEndpoint = proc.disconnect
	}
	return newClient(newWireTransport(stdio(input, output, limits.MaxFrameBytes), limits, closeEndpoint), options, proc)
}

func closeStream(stream io.Closer) error {
	err := stream.Close()
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed) {
		return nil
	}
	return err
}

func newClient(transport *wireTransport, options ConnectionOptions, proc *process) *Client {
	lifetime, cancel := context.WithCancel(context.Background())
	c := &Client{
		transport: transport, process: proc, lifetime: lifetime,
		done: make(chan struct{}), eventReady: make(chan struct{}, 1),
		eventsDrained: make(chan struct{}),
	}
	c.protocol = newACPV1(c, options)
	go c.run(cancel)
	return c
}

func (c *Client) run(cancel context.CancelFunc) {
	err := c.protocol.run()
	if context.Cause(c.transport.ctx) == nil {
		if err == nil {
			err = ErrDisconnected
		}
		c.transport.stop(err)
	}
	cancel()
	drainErr := c.transport.discardInbound()
	if c.process != nil && drainErr != nil {
		// The binding can discover malformed accepted frames while draining EOF.
		c.process.beginShutdown(nil)
	}
	c.eventMu.Lock()
	c.eventsClosed = true
	close(c.eventReady)
	c.signalEventsDrained()
	c.eventMu.Unlock()
	cleanupErr := c.transport.Close()
	var closeWaitErr error
	if c.process != nil {
		var processErr error
		closeWaitErr, processErr = c.process.release()
		cleanupErr = errors.Join(cleanupErr, processErr)
	}
	c.closeErr = errors.Join(closeWaitErr, cleanupErr)
	c.releaseErr = errors.Join(cleanupErr, drainErr)
	close(c.done)
}

// Done closes when connection cleanup settles. Close reports any process
// shutdown failure, and LocalProcess can independently confirm exit.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err returns the connection's terminal cause, or nil while it is active.
func (c *Client) Err() error { return context.Cause(c.transport.ctx) }

// Close closes the connection and reaps its subprocess. It is safe to call
// Close concurrently. Already queued events remain available to Receive.
func (c *Client) Close() error {
	c.BeginClose()
	<-c.done
	return c.closeErr
}

// BeginClose accepts an explicit shutdown without waiting for cleanup.
func (c *Client) BeginClose() {
	if c.process != nil {
		c.process.beginShutdown(func() bool {
			c.transport.stop(ErrClosed)
			cause := c.Err()
			return errors.Is(cause, ErrClosed) || errors.Is(cause, io.EOF)
		})
		return
	}
	c.transport.stop(ErrClosed)
	_ = c.transport.Close()
}

// Receive returns the next event. Session updates retain wire order. Requests
// can be answered while further updates are received. After the queue drains,
// Receive returns the terminal error. Use a single consumer to preserve order.
func (c *Client) Receive(ctx context.Context) (Event, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Event{}, err
		}
		c.eventMu.Lock()
		if len(c.events) != 0 {
			entry := c.events[0]
			c.events[0] = queuedEvent{}
			c.events = c.events[1:]
			if len(c.events) == 0 {
				c.events = nil
				c.signalEventsDrained()
			}
			c.eventMu.Unlock()
			if !entry.bootstrap || c.transport.observation.Load() == 0 {
				return entry.event, nil
			}
			continue
		}
		closed := c.eventsClosed
		c.eventMu.Unlock()
		if closed {
			return Event{}, c.Err()
		}
		select {
		case <-c.eventReady:
		case <-ctx.Done():
			return Event{}, ctx.Err()
		}
	}
}

func (c *Client) signalEventsDrained() {
	if c.eventsClosed && len(c.events) == 0 {
		close(c.eventsDrained)
	}
}

func (c *Client) publish(event Event, bootstrap bool) error {
	if bootstrap && c.transport.observation.Load() != 0 {
		return nil
	}
	c.eventMu.Lock()
	defer c.eventMu.Unlock()
	if c.eventsClosed {
		return c.Err()
	}
	c.events = append(c.events, queuedEvent{event: event, bootstrap: bootstrap})
	select {
	case c.eventReady <- struct{}{}:
	default:
	}
	return nil
}
