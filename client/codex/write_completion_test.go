package codex

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type gatedWriteTransport struct {
	writeEntered chan ID
	releaseWrite chan struct{}
	stopRead     chan struct{}
	writes       atomic.Int32
	writeErr     error
}

func (transport *gatedWriteTransport) ReadFrame() ([]byte, error) {
	<-transport.stopRead
	return nil, io.EOF
}

func (transport *gatedWriteTransport) WriteFrame(_ context.Context, frame []byte) error {
	transport.writes.Add(1)
	var request struct{ ID ID }
	if err := json.Unmarshal(frame, &request); err != nil {
		return err
	}
	transport.writeEntered <- request.ID
	<-transport.releaseWrite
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
		wantCause   error
		wantWritten bool
	}{
		{name: "complete frame", wantCause: io.EOF, wantWritten: true},
		{name: "short write", writeErr: io.ErrShortWrite, wantCause: io.ErrShortWrite},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			transport := &gatedWriteTransport{
				writeEntered: make(chan ID, 1),
				releaseWrite: make(chan struct{}),
				stopRead:     make(chan struct{}),
				writeErr:     test.writeErr,
			}
			releaseWrite := sync.OnceFunc(func() { close(transport.releaseWrite) })
			endStream := sync.OnceFunc(func() { close(transport.stopRead) })
			client := newClient(DefaultLimits())
			client.ready = true
			client.transport = transport
			writerDone := make(chan struct{})
			readerDone := make(chan struct{})
			go func() { defer close(writerDone); client.writeLoop() }()
			go func() { defer close(readerDone); client.readLoop() }()
			defer func() {
				releaseWrite()
				endStream()
				client.fail(ErrClosed)
				select {
				case <-writerDone:
				case <-ctx.Done():
					t.Error("writer did not exit")
				}
				select {
				case <-readerDone:
				case <-ctx.Done():
					t.Error("reader did not exit")
				}
				assert.EqualValues(t, 1, transport.writes.Load())
			}()

			result := make(chan error, 1)
			go func() { result <- client.Call(ctx, "probe/write", nil, nil) }()
			var id ID
			select {
			case id = <-transport.writeEntered:
			case <-ctx.Done():
				t.Fatal("request did not reach the writer")
			}

			if test.wantWritten {
				func() {
					client.mu.Lock()
					defer client.mu.Unlock()
					pending := client.pending[id]
					require.NotNil(t, pending)
					releaseWrite()
					// Confirm publication while the writer is unable to enter
					// its post-write critical section.
					require.Eventually(t, pending.written.Load, 5*time.Second, time.Millisecond)
				}()
				endStream()
			} else {
				// Leave the reader blocked so the actual write error must
				// settle the call without evidence of a complete frame.
				releaseWrite()
			}

			var err error
			select {
			case err = <-result:
			case <-ctx.Done():
				t.Fatal("call did not settle")
			}
			var call *CallError
			require.ErrorAs(t, err, &call)
			assert.Equal(t, id, call.ID)
			assert.Equal(t, OutcomeUnknown, call.Dispatch)
			assert.ErrorIs(t, err, test.wantCause)
			assert.Equal(t, test.wantWritten, call.Written)
		})
	}
}
