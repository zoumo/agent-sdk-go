package codexbridge

import (
	"context"
	"io"
	"net"
)

type Transport struct {
	Reader io.ReadCloser
	Writer io.WriteCloser
	Stderr io.ReadCloser
	Wait   func(context.Context) error
}

var NewClient, NewCore any

type RecoveryKey struct{}

type (
	DialKey struct{}
	Dial    func(context.Context, string, string) (net.Conn, error)
)

var LaunchArgs func([]string, any) ([]string, error)

var (
	PendingEvents func(session any) (beforeResume, pending int)
	Discard       func(context.Context, any) error
)

// InputWrite tracks a single adapter input across an early RPC response.
// Done is set only when the RPC finishes during WriteFrame.
type InputWrite struct {
	Done <-chan struct{}
}

type InputWriteKey struct{}

func TrackInput(ctx context.Context, write *InputWrite) context.Context {
	if ctx == nil {
		return nil
	}
	return context.WithValue(ctx, InputWriteKey{}, write)
}
