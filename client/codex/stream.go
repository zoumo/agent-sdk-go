package codex

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

func init() {
	codexbridge.NewClient = newStreams
	codexbridge.PendingEvents = func(session any) (int, int) {
		native := session.(*Session)
		return native.beforeResume, native.queue.Stats().Items
	}
	codexbridge.Discard = func(ctx context.Context, session any) error {
		_, cleanup := session.(*Session).abort(ctx)
		return cleanup.err
	}
}

func newStreams(ctx context.Context, options StdioOptions, transport codexbridge.Transport) (*Client, error) {
	if ctx == nil {
		return nil, errors.New("codex: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if transport.Reader == nil || transport.Writer == nil {
		return nil, errors.New("codex: stream reader and writer are required")
	}
	if sameStreamEndpoint(transport.Reader, transport.Writer) {
		return nil, errors.New("codex: stream reader and writer must differ")
	}
	if err := validateStreamArgs(options.Args); err != nil {
		return nil, err
	}
	limits, err := options.Limits.normalized()
	if err != nil {
		return nil, err
	}
	c := newClient(limits)
	frames := newStreamFrameTransport(transport.Reader, transport.Writer, transport.Stderr, transport.Wait, limits.MaxFrameBytes)
	c.transport = frames
	//nolint:contextcheck // The connection reader and its cleanup outlive initialization.
	c.workers.Go(func() { defer close(c.readDone); c.readLoop() })
	c.workers.Go(c.writeLoop)
	if frames.StderrReader() != nil {
		c.workers.Go(c.drainStderr)
	}
	go c.cleanup()
	return c.initialize(ctx, options.Initialize)
}

func validateStreamArgs(args []string) error {
	seen := make(map[string]bool, len(args))
	for i := 0; i < len(args); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		if seen[name] {
			return fmt.Errorf("%w: duplicate native startup argument %q", ErrInvalidInput, name)
		}
		seen[name] = true
		switch name {
		case "app-server":
			if hasValue {
				return fmt.Errorf("%w: unsupported native startup argument %q", ErrInvalidInput, args[i])
			}
		case "--listen":
			if !hasValue {
				i++
				if i == len(args) {
					return fmt.Errorf("%w: missing value for --listen", ErrInvalidInput)
				}
				value = args[i]
			}
			if value != "stdio://" {
				return fmt.Errorf("%w: unsupported native transport %q", ErrInvalidInput, value)
			}
		case "--enable", "--disable":
			if !hasValue {
				i++
				if i == len(args) {
					return fmt.Errorf("%w: missing value for %s", ErrInvalidInput, name)
				}
				value = args[i]
			}
			if value != modernMCPFeature {
				return fmt.Errorf("%w: unsupported native feature %q", ErrInvalidInput, value)
			}
		default:
			return fmt.Errorf("%w: unsupported native startup argument %q", ErrInvalidInput, name)
		}
	}
	return nil
}

func sameStreamEndpoint(left, right any) bool {
	leftValue, rightValue := reflect.ValueOf(left), reflect.ValueOf(right)
	if !leftValue.IsValid() || !rightValue.IsValid() || leftValue.Type() != rightValue.Type() {
		return false
	}
	if leftValue.Type().Comparable() {
		return leftValue.Interface() == rightValue.Interface()
	}
	if leftValue.Kind() == reflect.Pointer {
		return leftValue.Pointer() == rightValue.Pointer()
	}
	return false
}
