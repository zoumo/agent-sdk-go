package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	acp "github.com/ironpark/acp-go"

	"github.com/zoumo/agent-sdk-go/internal/antigravitycontrol"
)

// Transport exchanges complete JSON-RPC frames without delimiters. Connect
// owns it, reads and writes concurrently, and calls Close to unblock both.
// A successful WriteFrame confirms the entire frame was written.
type Transport interface {
	ReadFrame(context.Context) (json.RawMessage, error)
	WriteFrame(context.Context, json.RawMessage) error
	Close() error
}

// Limits bounds a single frame and each inbound backlog for dispatch,
// RPC responses, and event delivery. Zero selects defaults of 8 MiB, 128
// frames, and 32 MiB. MaxPendingFrames also caps outstanding calls.
// MaxPendingBytes also bounds the message frames retained by LoadSessionHistory.
// Session cancellation notifications have a separate outbound allowance.
// In session observation, dispatch and event delivery each reserve one extra
// frame for matched control observations within the same byte budget.
type Limits struct {
	MaxFrameBytes    int
	MaxPendingFrames int
	MaxPendingBytes  int
}

func (l Limits) defaults() (Limits, error) {
	if l.MaxFrameBytes == 0 {
		l.MaxFrameBytes = 8 << 20
	}
	if l.MaxPendingFrames == 0 {
		l.MaxPendingFrames = 128
	}
	if l.MaxPendingBytes == 0 {
		l.MaxPendingBytes = 32 << 20
	}
	// The upstream stdio scanner also has a fixed 50 MiB ceiling.
	if l.MaxFrameBytes < 1 || l.MaxFrameBytes > 32<<20 || l.MaxPendingFrames < 1 || l.MaxPendingFrames > 65536 || l.MaxPendingBytes < 1 {
		return Limits{}, errors.New("antigravity: invalid transport limits")
	}
	return l, nil
}

type frameClass uint8

const (
	regularFrame frameClass = iota
	controlFrame
	bootstrapFrame
)

const controlFrameReserve = 1

type budget struct {
	frames   int
	controls int
	bytes    int
}

func (b *budget) add(l Limits, size int, class frameClass) bool {
	if size > l.MaxPendingBytes-b.bytes || b.frames >= l.MaxPendingFrames+controlFrameReserve {
		return false
	}
	if class == controlFrame {
		b.controls++
	} else if b.frames-b.controls >= l.MaxPendingFrames {
		return false
	}
	b.frames++
	b.bytes += size
	return true
}

func (b *budget) remove(size int, class frameClass) {
	if class == controlFrame {
		b.controls--
	}
	b.frames--
	b.bytes -= size
}

// stdio keeps framing with acp-go. The reader rejects oversized or incomplete
// lines before the binding's scanner can buffer or dispatch them.
func stdio(input io.Writer, output io.Reader, maxFrameBytes int) acp.Transport {
	return acp.NewStdioTransport(&boundedLineReader{
		reader: bufio.NewReaderSize(output, min(maxFrameBytes+2, 64<<10)),
		max:    maxFrameBytes,
	}, fullWriter{input})
}

type fullWriter struct{ io.Writer }

func (w fullWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	return n, err
}

type boundedLineReader struct {
	reader *bufio.Reader
	max    int
	line   []byte
}

func (r *boundedLineReader) Read(p []byte) (int, error) {
	if len(r.line) == 0 {
		for {
			if _, err := r.reader.Peek(1); err != nil {
				if len(r.line) != 0 && errors.Is(err, io.EOF) {
					return 0, io.ErrUnexpectedEOF
				}
				return 0, err
			}
			// Inspect all buffered input without waiting for the rest of a line.
			part, _ := r.reader.Peek(r.reader.Buffered())
			newline := bytes.IndexByte(part, '\n')
			payload := part
			if newline >= 0 {
				part = part[:newline+1]
				payload = part[:newline]
			}
			size := len(r.line) + len(payload)
			endsInCR := bytes.HasSuffix(payload, []byte{'\r'}) ||
				(len(payload) == 0 && bytes.HasSuffix(r.line, []byte{'\r'}))
			if size > r.max+1 || (size == r.max+1 && !endsInCR) {
				return 0, ErrFrameTooLarge
			}
			r.line = append(r.line, part...)
			_, _ = r.reader.Discard(len(part))
			if newline >= 0 {
				break
			}
		}
	}
	n := copy(p, r.line)
	r.line = r.line[n:]
	return n, nil
}

type framedTransport struct{ Transport }

func (t framedTransport) ReadMessage(ctx context.Context) (jsontext.Value, error) {
	raw, err := t.ReadFrame(ctx)
	return raw, err
}

func (t framedTransport) WriteMessage(ctx context.Context, data jsontext.Value) error {
	return t.WriteFrame(ctx, data)
}

type envelope struct {
	Version string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id,omitzero"`
	Method  string         `json:"method,omitzero"`
	Params  jsontext.Value `json:"params,omitzero"`
	Result  jsontext.Value `json:"result,omitzero"`
	Error   jsontext.Value `json:"error,omitzero"`
}

type inboundFrame struct {
	raw           json.RawMessage
	params        jsontext.Value
	method        string
	reply         *replyWrite
	promptID      string
	requestReady  chan struct{}
	beforeSession bool
	class         frameClass
	cancelSeen    bool // Guarded by wireTransport.mu.
	handled       bool
}

type replyWrite struct {
	mu          sync.Mutex
	claimed     bool
	replacement jsontext.Value
	done        chan struct{}
	err         error
}

func (r *replyWrite) withdraw(replacement jsontext.Value) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.claimed || r.replacement != nil {
		return false
	}
	r.replacement = replacement
	r.complete(ErrAnswerWithdrawn)
	return true
}

func (r *replyWrite) claim() jsontext.Value {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claimed = true
	return r.replacement
}

func (r *replyWrite) complete(err error) {
	r.err = err
	close(r.done)
}

type wireCall struct {
	method        string
	id            string
	ready         chan struct{}
	claimed       bool
	abandoned     bool
	attempted     bool
	sent          bool
	response      json.RawMessage
	observationID string
	sessionID     string
	promptWrite   *PromptWrite
	cancelPrompt  context.CancelFunc
	promptState   *antigravitycontrol.PromptWriteState
	load          *loadObservation
}

const (
	localMethod          = "antigravity.local/"
	localPromptToken     = "antigravity.local.call"
	localPromptResponse  = "antigravity.local/prompt-response"
	localObservation     = "antigravity.local/observation"
	localInvalidResponse = "antigravity.local/invalid-response"
	cancelRequestMethod  = "$/cancel_request"
	maxPendingCancels    = 2
)

const (
	observeBusiness uint32 = iota + 1
	observeNative
)

type wireTransport struct {
	wire          acp.Transport
	limits        Limits
	ctx           context.Context
	stop          context.CancelCauseFunc
	closeEndpoint func(error) error

	observation atomic.Uint32

	// Only the binding read loop accesses these dispatch barriers.
	deferredFrame   jsontext.Value
	requestReady    <-chan struct{}
	sessionAttached bool

	shutdownOnce sync.Once
	closeErr     error

	mu             sync.Mutex
	nextIn         uint64
	nextOut        uint64
	inbound        budget
	responses      budget
	inByToken      map[string]*inboundFrame
	inByID         map[string]string
	outByToken     map[string]*wireCall
	outByID        map[string]*wireCall
	activeLoad     *loadObservation
	skippedPrompts map[string]struct{}
	numCancels     int
	drainErr       error
}

func newWireTransport(wire acp.Transport, limits Limits, closeEndpoint func(error) error) *wireTransport {
	ctx, stop := context.WithCancelCause(context.Background())
	return &wireTransport{
		wire: wire, limits: limits, ctx: ctx, stop: stop, closeEndpoint: closeEndpoint,
		inByToken: make(map[string]*inboundFrame), inByID: make(map[string]string),
		outByToken: make(map[string]*wireCall), outByID: make(map[string]*wireCall),
	}
}

func (t *wireTransport) Close() error {
	t.shutdownOnce.Do(func() { t.closeErr = t.closeEndpoint(context.Cause(t.ctx)) })
	return t.closeErr
}

func (t *wireTransport) fail(err error) error {
	if errors.Is(err, ErrProtocol) || errors.Is(err, ErrFrameTooLarge) || errors.Is(err, ErrInboundOverflow) || errors.Is(err, os.ErrDeadlineExceeded) {
		t.failDrain(err)
	}
	t.stop(err)
	// Explicit Close gives the subprocess time to exit after stdin EOF.
	if !errors.Is(context.Cause(t.ctx), ErrClosed) {
		_ = t.Close()
	}
	return err
}

func (t *wireTransport) failDrain(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.drainErr == nil {
		t.drainErr = err
	}
}

func rpcID(id jsontext.Value) (string, error) {
	switch id.Kind() {
	case '"', '0':
		id = id.Clone()
		if err := id.Canonicalize(); err == nil {
			return string(id), nil
		}
	}
	return "", ErrProtocol
}

func sessionIDIn(payload jsontext.Value) string {
	var scope struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(payload, &scope)
	return scope.SessionID
}

func (t *wireTransport) ReadMessage(ctx context.Context) (jsontext.Value, error) {
	if t.requestReady != nil {
		// The binding dispatches requests concurrently. Wait only for
		// admission into Receive, before reading another peer frame.
		select {
		case <-t.requestReady:
			t.requestReady = nil
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-t.ctx.Done():
			return nil, context.Cause(t.ctx) //nolint:contextcheck // Inspect the transport lifetime cause.
		}
	}
	if t.deferredFrame != nil {
		frame := t.deferredFrame
		t.deferredFrame = nil
		return frame, nil
	}
	frame, err := t.wire.ReadMessage(ctx)
	if err != nil {
		switch {
		case errors.Is(err, ErrFrameTooLarge):
			return nil, t.fail(ErrFrameTooLarge)
		case errors.Is(err, io.ErrUnexpectedEOF):
			return nil, t.fail(fmt.Errorf("%w: incomplete frame: %w", ErrProtocol, io.ErrUnexpectedEOF))
		case errors.Is(err, io.EOF):
			return nil, t.fail(fmt.Errorf("%w: %w", ErrDisconnected, io.EOF))
		case errors.Is(err, os.ErrDeadlineExceeded):
			return nil, t.fail(fmt.Errorf("%w: stdout drain: %w", ErrDisconnected, os.ErrDeadlineExceeded))
		default:
			readErr := fmt.Errorf("%w: reading frame", ErrDisconnected)
			if t.ctx.Err() == nil {
				t.failDrain(readErr)
			}
			return nil, t.fail(readErr)
		}
	}
	if len(frame) == 0 {
		return nil, nil
	}
	if len(frame) > t.limits.MaxFrameBytes {
		return nil, t.fail(ErrFrameTooLarge)
	}
	if cause := context.Cause(t.ctx); cause != nil { //nolint:contextcheck // Inspects transport lifetime cause, not a new context.
		return nil, cause
	}
	var msg envelope
	if err := jsonv2.Unmarshal(frame, &msg); err != nil || msg.Version != "2.0" {
		return nil, t.fail(ErrProtocol)
	}
	if msg.Method == cancelRequestMethod && len(msg.ID) == 0 {
		if t.observation.Load() == observeNative && (t.sessionAttached || sessionIDIn(msg.Params) != "") {
			class := regularFrame
			if t.matchCancellation(msg.Params) {
				class = controlFrame
			}
			return t.observeBeforeDispatch(frame, localObservation, "", class)
		}
		return frame, nil
	}
	if msg.Method != "" {
		if captured, err := t.captureLoadFrame(frame, msg); err != nil {
			return nil, t.fail(err)
		} else if captured {
			return nil, nil
		}
		tagged, err := t.admit(frame, msg, "", regularFrame)
		if err != nil {
			return nil, t.fail(err)
		}
		return tagged, nil
	}
	id, err := rpcID(msg.ID)
	if err != nil || (len(msg.Result) == 0) == (len(msg.Error) == 0) {
		return nil, t.fail(ErrProtocol)
	}
	var observationID, matchedMethod string
	observation := t.observation.Load()
	t.mu.Lock()
	if call := t.outByID[id]; call != nil && call.response == nil {
		if call.load != nil {
			t.activeLoad = nil
			if err := call.load.checkResult(msg.Result); err != nil {
				t.mu.Unlock()
				return nil, t.fail(err)
			}
		}
		if !t.responses.add(t.limits, len(frame), regularFrame) {
			t.mu.Unlock()
			return nil, t.fail(ErrInboundOverflow)
		}
		call.response = frame.Clone()
		observationID = call.observationID
		matchedMethod = call.method
	}
	t.mu.Unlock()

	// Observe in receive order and then let the binding settle the original RPC.
	if observationID != "" {
		return t.observeBeforeDispatch(frame, localPromptResponse, observationID, controlFrame)
	}
	if (matchedMethod == "session/new" || matchedMethod == "session/resume") && len(msg.Error) == 0 {
		// The caller validates the attachment before exposing the session.
		// Mark the boundary on the reader so observations stay in wire order.
		t.sessionAttached = true
		if observation == observeNative {
			return t.observeBeforeDispatch(frame, localObservation, "", controlFrame)
		}
	}
	if observation != 0 {
		var target any
		switch matchedMethod {
		case setSessionConfigMethod:
			target = &ConfigResponse{}
		case setSessionModeMethod:
			target = &Response{}
		}
		if target != nil && errors.Is(decodeRPCPayload(frame, msg.Result, msg.Error, target), ErrProtocol) {
			return t.observeBeforeDispatch(frame, localInvalidResponse, "", controlFrame)
		}
		if observation == observeNative && (target != nil || matchedMethod == "") &&
			(t.sessionAttached || sessionIDIn(msg.Result) != "") {
			class := regularFrame
			if target != nil {
				class = controlFrame
			}
			return t.observeBeforeDispatch(frame, localObservation, "", class)
		}
	}
	return frame, nil
}

// Only the first cancellation of a pending inbound request can use the
// control allowance. Repeats and unmatched notifications use ordinary slots.
func (t *wireTransport) matchCancellation(params jsontext.Value) bool {
	var payload struct {
		RequestID jsontext.Value `json:"requestId"`
	}
	if jsonv2.Unmarshal(params, &payload) != nil {
		return false
	}
	id, err := rpcID(payload.RequestID)
	if err != nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	request := t.inByToken[t.inByID[id]]
	if request == nil || request.cancelSeen {
		return false
	}
	request.cancelSeen = true
	return true
}

func (t *wireTransport) observeBeforeDispatch(frame jsontext.Value, method, promptID string, class frameClass) (jsontext.Value, error) {
	tagged, err := t.admit(frame, envelope{Version: "2.0", Method: method}, promptID, class)
	if err != nil {
		return nil, t.fail(err)
	}
	t.deferredFrame = frame
	return tagged, nil
}

func (t *wireTransport) admit(frame jsontext.Value, msg envelope, promptID string, class frameClass) (jsontext.Value, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	request := len(msg.ID) != 0
	var id string
	if request {
		var err error
		id, err = rpcID(msg.ID)
		if err != nil || t.inByID[id] != "" {
			return nil, ErrProtocol
		}
	}
	if !t.inbound.add(t.limits, len(frame), class) {
		return nil, ErrInboundOverflow
	}
	t.nextIn++
	token := localMethod + strconv.FormatUint(t.nextIn, 10)
	incoming := &inboundFrame{
		raw: frame.Clone(), params: msg.Params, method: msg.Method, promptID: promptID,
		beforeSession: !t.sessionAttached, class: class,
	}
	if request {
		incoming.reply = &replyWrite{done: make(chan struct{})}
		t.inByID[id] = token
		if t.observation.Load() != 0 {
			incoming.requestReady = make(chan struct{})
			t.requestReady = incoming.requestReady
		}
	}
	t.inByToken[token] = incoming
	// ACP middleware receives method and params, without the envelope or ID.
	// Use a local method token to link it to the exact frame even when two
	// concurrent requests have identical params. Middleware restores both fields
	// from incoming. Keep the ID for cancellation and the original frame size
	// for accounting, regardless of how small this local message is.
	if !request && len(msg.Result) == 0 && len(msg.Error) == 0 {
		// Tokens consist only of the fixed local prefix and decimal digits.
		return jsontext.Value(`{"jsonrpc":"2.0","method":"` + token + `"}`), nil
	}
	msg.Method, msg.Params = token, nil
	tagged, err := jsonv2.Marshal(&msg)
	if err != nil {
		return nil, ErrProtocol
	}
	return jsontext.Value(tagged), nil
}

func (t *wireTransport) inboundFrame(token string) *inboundFrame {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.inByToken[token]
}

func (t *wireTransport) releaseInbound(token string) {
	if frame := t.inByToken[token]; frame != nil {
		t.inbound.remove(len(frame.raw), frame.class)
		delete(t.inByToken, token)
	}
}

func (t *wireTransport) discardInbound() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, frame := range t.inByToken {
		if !frame.handled && t.drainErr == nil {
			t.drainErr = fmt.Errorf("%w: accepted frame was not dispatched", ErrDisconnected)
		}
		if frame.reply != nil && frame.reply.claim() == nil {
			frame.reply.complete(context.Cause(t.ctx))
		}
	}
	clear(t.inByID)
	clear(t.inByToken)
	return t.drainErr
}

func (t *wireTransport) begin(method string) (string, *wireCall, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if cause := context.Cause(t.ctx); cause != nil {
		return "", nil, cause
	}
	if method == sessionCancelMethod {
		if t.numCancels >= maxPendingCancels {
			return "", nil, ErrTooManyCalls
		}
		t.numCancels++
	} else if len(t.outByToken)-t.numCancels >= t.limits.MaxPendingFrames {
		return "", nil, ErrTooManyCalls
	}
	t.nextOut++
	token := localMethod + strconv.FormatUint(t.nextOut, 10)
	call := &wireCall{method: method, ready: make(chan struct{})}
	t.outByToken[token] = call
	return token, call, nil
}

func (t *wireTransport) abandonUnclaimed(call *wireCall) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if call.claimed {
		return false
	}
	call.abandoned = true
	return true
}

func (t *wireTransport) releaseCall(token string, call *wireCall) {
	delete(t.outByToken, token)
	if call.method == sessionCancelMethod {
		t.numCancels--
	}
}

func (t *wireTransport) finish(token string, call *wireCall, bindingErr error) (bool, json.RawMessage) {
	t.mu.Lock()
	if !call.claimed {
		if call.id != "" && !errors.Is(bindingErr, context.Canceled) {
			delete(t.skippedPrompts, call.id)
		}
		t.releaseCall(token, call)
		t.mu.Unlock()
		return false, nil
	}
	t.mu.Unlock()

	<-call.ready
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.outByID, call.id)
	if call.load != nil {
		t.activeLoad = nil
	}
	t.releaseCall(token, call)
	if call.response != nil {
		t.responses.remove(len(call.response), regularFrame)
	}
	return call.sent, call.response
}

func (t *wireTransport) WriteMessage(ctx context.Context, frame jsontext.Value) error {
	var msg envelope
	if err := jsonv2.Unmarshal(frame, &msg); err != nil {
		return t.fail(ErrProtocol)
	}
	token, err := outboundToken(&msg)
	if err != nil {
		return t.fail(ErrProtocol)
	}
	if token == "" {
		if msg.Method == cancelRequestMethod {
			var params struct {
				RequestID jsontext.Value `json:"requestId"`
			}
			if err := jsonv2.Unmarshal(msg.Params, &params); err != nil {
				return t.fail(ErrProtocol)
			}
			id := string(params.RequestID)
			t.mu.Lock()
			_, skipped := t.skippedPrompts[id]
			delete(t.skippedPrompts, id)
			t.mu.Unlock()
			if skipped {
				return nil
			}
		}
		if msg.Method != "" {
			return t.write(ctx, frame, nil)
		}
		return t.writeReply(ctx, frame, msg)
	}

	t.mu.Lock()
	call := t.outByToken[token]
	if call == nil || call.abandoned {
		if len(msg.ID) != 0 {
			if t.skippedPrompts == nil {
				t.skippedPrompts = make(map[string]struct{})
			}
			t.skippedPrompts[string(msg.ID)] = struct{}{}
		}
		t.mu.Unlock()
		return nil // the originator canceled before the write began
	}
	if call.promptWrite != nil && !call.promptWrite.state.CompareAndSwap(promptUnclaimed, promptClaimed) {
		t.releaseCall(token, call)
		if t.skippedPrompts == nil {
			t.skippedPrompts = make(map[string]struct{})
		}
		call.id = string(msg.ID)
		t.skippedPrompts[call.id] = struct{}{}
		t.mu.Unlock()
		call.cancelPrompt()
		return nil
	}
	call.claimed = true
	if call.load != nil {
		t.activeLoad = call.load
	}
	if len(msg.ID) != 0 {
		// The binding generates integer request IDs.
		call.id = string(msg.ID)
		t.outByID[call.id] = call
	}
	t.mu.Unlock()

	msg.Method = call.method
	encoded, err := jsonv2.Marshal(&msg)
	if err != nil {
		err = t.fail(ErrProtocol)
	} else {
		err = t.write(ctx, encoded, call)
	}
	call.sent = err == nil
	close(call.ready)
	return err
}

func (t *wireTransport) writeReply(ctx context.Context, frame jsontext.Value, msg envelope) error {
	id, err := rpcID(msg.ID)
	if err != nil {
		return t.fail(err)
	}
	t.mu.Lock()
	token := t.inByID[id]
	request := t.inByToken[token]
	delete(t.inByID, id)
	t.mu.Unlock()

	if request == nil {
		return t.write(ctx, frame, nil)
	}
	replacement := request.reply.claim()
	if replacement != nil && len(msg.Error) == 0 {
		msg.Result = replacement
		frame, err = jsonv2.Marshal(&msg)
		if err != nil {
			err = t.fail(ErrProtocol)
		}
	}
	if err == nil {
		err = t.write(ctx, frame, nil)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if replacement == nil {
		replyErr := err
		if replyErr == nil && len(msg.Error) > 0 {
			replyErr = ErrInteractionResolved
		}
		request.reply.complete(replyErr)
	}
	t.releaseInbound(token)
	return err
}

func outboundToken(msg *envelope) (string, error) {
	if strings.HasPrefix(msg.Method, localMethod) {
		return msg.Method, nil
	}
	if msg.Method != "session/prompt" {
		return "", nil
	}
	var params map[string]jsontext.Value
	if err := jsonv2.Unmarshal(msg.Params, &params); err != nil {
		return "", err
	}
	var meta map[string]jsontext.Value
	if err := jsonv2.Unmarshal(params["_meta"], &meta); err != nil {
		return "", err
	}
	var token string
	if err := jsonv2.Unmarshal(meta[localPromptToken], &token); err != nil {
		return "", err
	}
	// Prompt has no wire-level metadata of its own. Per-block metadata
	// lives in the prompt array and is left intact.
	delete(params, "_meta")
	encoded, err := jsonv2.Marshal(params)
	msg.Params = encoded
	return token, err
}

func (t *wireTransport) write(ctx context.Context, frame jsontext.Value, call *wireCall) error {
	if len(frame) > t.limits.MaxFrameBytes {
		return t.fail(ErrFrameTooLarge)
	}
	if cause := context.Cause(t.ctx); cause != nil { //nolint:contextcheck // Inspects transport lifetime cause, not a new context.
		return cause
	}
	if call != nil && (call.promptState != nil || call.method == sessionCancelMethod) {
		t.recordPromptControlAttempt(call)
		call.attempted = true
	}
	if err := t.wire.WriteMessage(ctx, frame); err != nil {
		return t.fail(fmt.Errorf("%w: writing frame", ErrDisconnected))
	}
	return nil
}

func (t *wireTransport) recordPromptControlAttempt(call *wireCall) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, other := range t.outByID {
		if other == call || other.sessionID != call.sessionID || other.response != nil ||
			other.promptState == nil || !other.promptState.Attempted() {
			continue
		}
		other.promptState.MarkAmbiguous()
		if call.promptState != nil {
			call.promptState.MarkAmbiguous()
		}
	}
	if call.promptState != nil {
		call.promptState.MarkAttempted()
	}
}
