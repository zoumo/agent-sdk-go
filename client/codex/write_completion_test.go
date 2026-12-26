package codex

import (
	"context"
	"io"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type gatedWriteTransport struct {
	writeEntered   chan struct{}
	releaseWrite   chan struct{}
	writeReturning chan struct{}
	stopRead       chan struct{}
	writes         atomic.Int32
	writeErr       error
}

func (transport *gatedWriteTransport) ReadFrame() ([]byte, error) {
	<-transport.stopRead
	return nil, io.EOF
}

func (transport *gatedWriteTransport) WriteFrame(context.Context, []byte) error {
	transport.writes.Add(1)
	close(transport.writeEntered)
	<-transport.releaseWrite
	close(transport.writeReturning)
	return transport.writeErr
}

func (*gatedWriteTransport) StreamInput() streamInput { return nil }
func (*gatedWriteTransport) StderrReader() io.Reader  { return nil }
func (*gatedWriteTransport) Abort()                   {}
func (*gatedWriteTransport) Shutdown(_, _ <-chan struct{}, _ time.Duration) transportShutdown {
	return transportShutdown{}
}

func TestWriteCompletionIsPublishedBeforeReaderSettlement(t *testing.T) {
	for _, test := range []struct {
		name        string
		writeErr    error
		wantWritten bool
	}{
		{name: "complete frame", wantWritten: true},
		{name: "short write", writeErr: io.ErrShortWrite},
	} {
		t.Run(test.name, func(t *testing.T) {
			transport := &gatedWriteTransport{
				writeEntered:   make(chan struct{}),
				releaseWrite:   make(chan struct{}),
				writeReturning: make(chan struct{}),
				stopRead:       make(chan struct{}),
				writeErr:       test.writeErr,
			}
			client := newClient(DefaultLimits())
			client.ready = true
			client.transport = transport
			writerDone := make(chan struct{})
			readerDone := make(chan struct{})
			go func() { defer close(writerDone); client.writeLoop() }()
			go func() { defer close(readerDone); client.readLoop() }()
			defer func() {
				close(transport.stopRead)
				client.fail(ErrClosed)
				<-writerDone
				<-readerDone
				assert.EqualValues(t, 1, transport.writes.Load())
			}()

			result := make(chan error, 1)
			go func() {
				result <- client.Call(context.Background(), "probe/write", nil, nil)
			}()
			<-transport.writeEntered
			client.mu.Lock()
			close(transport.releaseWrite)
			<-transport.writeReturning
			for range 1000 {
				runtime.Gosched()
			}
			// WriteFrame has returned, while the reader can settle the call
			// before the writer reacquires client.mu.
			pending := client.pending[IntegerID(1)]
			require.NotNil(t, pending)
			client.finishLocked(pending, nil, &CallError{
				Method:   pending.method,
				ID:       pending.id,
				Dispatch: OutcomeUnknown,
				Cause:    io.ErrUnexpectedEOF,
			})
			client.mu.Unlock()

			err := <-result
			var call *CallError
			require.ErrorAs(t, err, &call)
			assert.Equal(t, OutcomeUnknown, call.Dispatch)
			assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
			assert.Equal(t, test.wantWritten, call.Written)
		})
	}
}
