package pi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zoumo/agent-sdk-go/internal/pirpc"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

// Session owns the two protocol streams and, for Open, the local process.
type Session struct {
	id          string
	input       io.WriteCloser
	output      io.ReadCloser
	process     *process
	events      queue.Queue[queuedEvent]
	decodeEvent bool
	writeToken  chan struct{}
	done        chan struct{}
	outputDone  chan struct{}
	closeOnce   sync.Once
	closeInput  sync.Once
	closeOutput sync.Once
	writes      sync.WaitGroup

	promptWriting atomic.Bool

	inputCloseErr  error
	outputCloseErr error

	mu                     sync.Mutex
	closing                bool
	closeRequested         bool
	outputSettled          bool
	releaseErr             error
	terminal               error
	nextID                 uint64
	pending                map[string]chan response
	startupComplete        bool
	failedMCPRegistrations map[string]bool
}

type response struct {
	command string
	data    json.RawMessage
	err     error
}

type record struct {
	ID      string          `json:"id"`
	Command string          `json:"command"`
	Success *bool           `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
}

// Attach takes ownership of input and output and performs the same get_state
// handshake as Open. Closing each endpoint must unblock any operation on it.
func Attach(ctx context.Context, input io.WriteCloser, output io.ReadCloser, expectedID string) (*Session, error) {
	return attach(ctx, input, output, expectedID, nil)
}

func attach(ctx context.Context, input io.WriteCloser, output io.ReadCloser, expectedID string, proc *process) (*Session, error) {
	if input == nil || output == nil {
		if input != nil {
			_ = input.Close()
		}
		if output != nil {
			_ = output.Close()
		}
		return nil, errors.New("pi: both protocol streams are required")
	}
	s := startRPC(ctx, input, output, proc)
	state, err := s.State(ctx)
	if err == nil && expectedID != "" && state.SessionID != expectedID {
		err = fmt.Errorf("pi: expected session %q, got %q", expectedID, state.SessionID)
	}
	if err != nil {
		s.BeginCleanup()
		_ = s.CloseAndDiscard()
		return nil, err
	}
	s.id = state.SessionID
	return s, nil
}

func startRPC(ctx context.Context, input io.WriteCloser, output io.ReadCloser, proc *process) *Session {
	s := &Session{
		input:       input,
		decodeEvent: pirpc.FromContext(ctx) != nil,
		output:      output,
		process:     proc,
		done:        make(chan struct{}),
		outputDone:  make(chan struct{}),
		writeToken:  make(chan struct{}, 1),
		pending:     make(map[string]chan response),
	}
	s.writeToken <- struct{}{}
	go s.read()
	return s
}

func (s *Session) ID() string            { return s.id }
func (s *Session) Done() <-chan struct{} { return s.done }
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminal
}

// Receive consumes the next native event. Already accepted events remain available after Close.
func (s *Session) Receive(ctx context.Context) (Event, error) {
	event, err := s.events.Pop(ctx)
	if s.process != nil {
		s.mu.Lock()
		s.settleOutputLocked()
		s.mu.Unlock()
	}
	if s.decodeEvent {
		if r := pirpc.FromContext(ctx); r != nil {
			r.Fields = event.fields
		}
	}
	return event.Event, err
}

// BeginClose stops admission and sends stdin EOF for an explicit shutdown.
func (s *Session) BeginClose() { s.beginClose(true) }

// BeginCleanup stops admission and sends stdin EOF after an observation failure.
func (s *Session) BeginCleanup() { s.beginClose(false) }

func (s *Session) beginClose(explicit bool) {
	s.mu.Lock()
	if !s.closing {
		s.closing = true
		s.closeRequested = explicit
	}
	s.mu.Unlock()
	s.closeWriter()
}

// Close releases resources once. An owned process receives stdin EOF before forced termination.
func (s *Session) Close() error {
	s.closeOnce.Do(func() {
		s.BeginClose()
		if s.process == nil {
			s.closeReader()
		} else {
			select {
			case <-s.done:
			case <-time.After(shutdownGrace):
				s.process.forceShutdown()
				s.closeReader()
			}
		}
		<-s.done
	})
	return s.Err()
}

// CloseAndDiscard releases the session and discards any unread events.
func (s *Session) CloseAndDiscard() error {
	err := s.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	discarded, _ := s.events.AbortAndCount(err)
	if s.process != nil && !s.outputSettled && discarded != 0 {
		s.releaseErr = errors.Join(s.releaseErr, ErrOutputAbandoned)
	}
	s.settleOutputLocked()
	return err
}

func (s *Session) closeWriter() { s.closeInput.Do(func() { s.inputCloseErr = s.input.Close() }) }
func (s *Session) closeReader() { s.closeOutput.Do(func() { s.outputCloseErr = s.output.Close() }) }

func (s *Session) read() {
	var processCleanup chan error
	if s.process != nil {
		processCleanup = make(chan error, 1)
		go s.waitProcess(processCleanup)
	}

	scanner := bufio.NewScanner(s.output)
	scanner.Buffer(make([]byte, 4096), 64<<20)
	scanner.Split(splitRecord)
	var err error
	for scanner.Scan() {
		if err = s.deliver(scanner.Bytes()); err != nil {
			break
		}
	}
	if err == nil {
		err = scanner.Err()
	}
	s.mu.Lock()
	if (s.closing || s.process != nil) && (errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed)) {
		err = nil
	}
	if s.terminal != nil {
		err = s.terminal
	} else if err == nil && !s.closing {
		err = io.ErrUnexpectedEOF
	}
	s.closing = true
	s.mu.Unlock()

	s.closeWriter()
	s.closeReader()
	s.writes.Wait()
	var releaseErr error
	if processCleanup != nil {
		timer := time.AfterFunc(shutdownGrace, s.process.forceShutdown)
		promptErr := <-processCleanup
		stderrErr := s.process.waitStderr()
		timer.Stop()
		releaseErr = errors.Join(s.process.evidenceErr, promptErr, stderrErr, closeError(s.inputCloseErr), closeError(s.outputCloseErr))
		processErr := errors.Join(s.process.exit.WaitErr, promptErr)
		if processErr == nil {
			processErr = stderrErr
		}
		err = errors.Join(err, processErr)
	}
	s.mu.Lock()
	s.terminal = err
	s.releaseErr = releaseErr
	clear(s.pending)
	_ = s.events.Close(err)
	close(s.done)
	s.settleOutputLocked()
	s.mu.Unlock()
}

func (s *Session) waitProcess(cleanup chan<- error) {
	waitErr := s.process.cmd.Wait()
	s.mu.Lock()
	s.process.exit = ProcessExit{Expected: s.closeRequested, WaitErr: waitErr}
	if s.process.cmd.ProcessState == nil {
		s.process.evidenceErr = errors.Join(errProcessExitUnconfirmed, waitErr)
	}
	close(s.process.exited)
	s.mu.Unlock()
	cleanup <- s.process.removePrompt()
	// A descendant can keep pipes open after Pi has been reaped.
	select {
	case <-s.done:
	case <-time.After(shutdownGrace):
		s.closeReader()
		s.process.stopStderr()
	}
}

// fail prevents further writes when the transport or live identity can no longer be trusted.
func (s *Session) fail(cause error) {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return
	}
	s.closing = true
	s.terminal = cause
	s.mu.Unlock()
	s.closeWriter()
	s.closeReader()
}

// Pi uses strict LF framing. A partial last record is a transport failure.
func splitRecord(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, bytes.TrimSuffix(data[:i], []byte{'\r'}), nil
	}
	if atEOF && len(data) > 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return 0, nil, nil
}

type queuedEvent struct {
	Event
	fields *pirpc.Fields
}

func (s *Session) deliver(line []byte) error {
	if s.decodeEvent {
		// The adapter and the envelope share one decode on well-typed frames.
		// A field of another frame kind may legally have an unrelated type.
		// Retry with the original, narrower schemas to preserve that distinction.
		var frame struct {
			Type string
			pirpc.Fields
			record
		}
		if json.Unmarshal(line, &frame) == nil {
			if frame.Type == "response" {
				return s.respond(line, frame.record)
			}
			frame.record = record{} // Drop unrelated response fields before queuing.
			return s.enqueue(line, frame.Type, &frame.Fields)
		}
	}
	var envelope struct{ Type string }
	if err := json.Unmarshal(line, &envelope); err != nil {
		return fmt.Errorf("pi: invalid RPC record: %w", err)
	}
	if envelope.Type != "response" {
		var fields *pirpc.Fields
		if s.decodeEvent {
			fields = new(pirpc.Fields)
			if json.Unmarshal(line, fields) != nil {
				fields = nil
			}
		}
		return s.enqueue(line, envelope.Type, fields)
	}
	var r record
	if err := json.Unmarshal(line, &r); err != nil {
		return fmt.Errorf("pi: invalid RPC response: %w", err)
	}
	return s.respond(line, r)
}

func (s *Session) enqueue(line []byte, kind string, fields *pirpc.Fields) error {
	if kind == "" {
		return errors.New("pi: RPC record missing type")
	}
	if kind == "extension_error" {
		s.recordStartupMCPError(line)
	}
	event := queuedEvent{Event: Event{Type: kind, Raw: bytes.Clone(line)}, fields: fields}
	return s.events.Push(event, int64(len(line)))
}

func (s *Session) respond(line []byte, r record) error {
	if r.ID == "" || r.Command == "" || r.Success == nil {
		return errors.New("pi: malformed RPC response envelope")
	}
	result := response{command: r.Command, data: r.Data}
	if !*r.Success {
		result.err = &CommandError{Command: r.Command, Message: r.Error, Raw: bytes.Clone(line)}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch := s.pending[r.ID]; ch != nil {
		if r.Command == "get_state" {
			s.startupComplete = true
		}
		ch <- result
		delete(s.pending, r.ID)
	}
	return nil
}

// request serializes writes but never waits for another command's response.
// Once registered, a request may receive a response before the write goroutine returns.
func (s *Session) request(ctx context.Context, command string, fields map[string]any) (json.RawMessage, error) {
	if ctx == nil {
		return nil, errors.New("pi: nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done:
		return nil, io.ErrClosedPipe
	case <-s.writeToken:
	}
	s.mu.Lock()
	if s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		s.writeToken <- struct{}{}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, io.ErrClosedPipe
	}
	s.nextID++
	id := strconv.FormatUint(s.nextID, 10)
	s.mu.Unlock()
	if fields == nil {
		fields = map[string]any{}
	}
	fields["id"], fields["type"] = id, command
	frame, err := json.Marshal(fields)
	if err != nil {
		s.writeToken <- struct{}{}
		return nil, err
	}
	frame = append(frame, '\n')
	ch := make(chan response, 1)
	s.mu.Lock()
	err = ctx.Err()
	if err == nil && s.closing {
		err = io.ErrClosedPipe
	}
	if err != nil {
		s.mu.Unlock()
		s.writeToken <- struct{}{}
		return nil, err
	}
	s.pending[id] = ch
	s.writes.Add(1)
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.pending, id); s.mu.Unlock() }()
	s.promptWriting.Store(command == "prompt")
	written := s.writeFrame(frame)
	sent := false
	for {
		select {
		case reply := <-ch:
			// A prompt response can beat the writer. Finish the write before
			// admitting the next input, but keep the reply if waiting stops.
			if command == "prompt" && written != nil {
				select {
				case writeErr := <-written:
					_ = writeErr // The reply settles this command. writeFrame handles write failures.
				case <-ctx.Done():
				case <-s.done:
				}
			}
			return checkResponse(command, reply)
		case writeErr := <-written:
			if writeErr != nil {
				return nil, &DispatchError{Err: writeErr}
			}
			sent = true
			written = nil
		case <-ctx.Done():
			select {
			case reply := <-ch:
				return checkResponse(command, reply)
			default:
			}
			return nil, dispatchError(written, sent, ctx.Err())
		case <-s.done:
			select {
			case reply := <-ch:
				return checkResponse(command, reply)
			default:
			}
			cause := s.Err()
			if cause == nil {
				cause = io.ErrClosedPipe
			}
			return nil, dispatchError(written, sent, cause)
		}
	}
}

// PromptWritePending reports an unfinished prompt write, including when the
// caller has stopped waiting. Waiting for a response alone does not count.
func (s *Session) PromptWritePending() bool {
	return s.promptWriting.Load()
}

// writeFrame starts a write after its caller acquires writeToken and registers
// it with writes. Close can unblock the write through the owned input stream.
func (s *Session) writeFrame(frame []byte) <-chan error {
	written := make(chan error, 1)
	go func() {
		defer s.writes.Done()
		n, writeErr := s.input.Write(frame)
		s.promptWriting.Store(false)
		if writeErr == nil && n != len(frame) {
			writeErr = io.ErrShortWrite
		}
		written <- writeErr
		if writeErr != nil {
			s.fail(writeErr)
		}
		s.writeToken <- struct{}{}
	}()
	return written
}

// A write may have finished before the caller selects cancellation or Done.
func dispatchError(written <-chan error, sent bool, cause error) *DispatchError {
	select {
	case err := <-written:
		sent = err == nil
	default:
	}
	return &DispatchError{Sent: sent, Err: cause}
}

func checkResponse(command string, r response) (json.RawMessage, error) {
	if r.command != command {
		return nil, &DispatchError{Sent: true, Err: fmt.Errorf("pi: expected %q response, received %q", command, r.command)}
	}
	return r.data, r.err
}
