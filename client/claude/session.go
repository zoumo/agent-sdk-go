// SPDX-License-Identifier: Apache-2.0

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/internal/claudecontrol"
	"github.com/zoumo/agent-sdk-go/internal/queue"
)

// SessionOptions carries native owned-process options and observation bounds.
type SessionOptions Options

type ReceivedKind string

const (
	ReceivedNative      ReceivedKind = "event"
	ReceivedRequest     ReceivedKind = "request"
	ReceivedObservation ReceivedKind = "observation"
	ReceivedIdentity    ReceivedKind = "identity"
)

// Received retains the original native envelope. Parent knowledge is optional;
// it does not gate membership or determine the order of the live FIFO.
type Received struct {
	Kind        ReceivedKind
	Event       *Event
	Request     *IncomingRequest
	Observation *Observation
	Identity    *SessionIdentityResult
	Raw         json.RawMessage
	Params      json.RawMessage
	Source      SubagentIdentity
	Parent      *SubagentIdentity
	Origin      string
}
type Observation struct {
	Reason, Evidence string
	Source           SubagentIdentity
	Parent           *SubagentIdentity
}

// Submission proves only a complete local write, never CLI acceptance.
type (
	Submission       struct{ Written bool }
	InterruptOptions struct{}
)

// Session owns lifecycle and the single delivery FIFO. liveAdmission interprets
// observation evidence; interaction owns I/O and authoritative control handles.
type Session struct {
	discovery     discoveryScope
	admission     *liveAdmission
	client        *interaction
	done          chan struct{}
	clientReady   chan struct{}
	outputDone    chan struct{}
	requestedID   string
	settingsGate  chan struct{}
	traceBaseline TraceContext
	traceCurrent  TraceContext
	traceKnown    bool
	mu            sync.Mutex
	fifo          queue.Queue[Received]
	closed        bool
	outputSettled bool
	outputErr     error
	cause         error

	observeLiveGaps   bool
	captureLiveFrames bool
	resumeStaging     resumeStaging
	admissionStopped  bool
	writesLostSeen    bool
}

// Open starts one owned native process and completes startup. SessionID assigns
// the main identity before input; ClaimSession obtains it from claim_session.
// Otherwise received evidence establishes it. The context bounds startup, not
// Session lifetime.
func Open(ctx context.Context, options SessionOptions) (_ *Session, err error) {
	var session *Session
	defer func() {
		if err != nil && (session == nil || session.client == nil || session.client.processReleased()) {
			err = &OpenReleasedError{cause: err}
		}
	}()
	if ctx == nil {
		return nil, queue.ErrNilContext
	}
	o := Options(options)
	if err := o.resolveEnvironment(); err != nil {
		return nil, err
	}
	if err := o.defaults(); err != nil {
		return nil, err
	}
	session, err = newSession(o)
	if err != nil {
		return nil, err
	}
	session.configureLiveProjection(ctx)
	_, err = openInteraction(ctx, o, session)
	if err != nil {
		_ = session.fifo.Abort(err)
		return nil, err
	}
	return session, nil
}

type OpenReleasedError struct{ cause error }

func (failure *OpenReleasedError) Error() string { return failure.cause.Error() }
func (failure *OpenReleasedError) Unwrap() error { return failure.cause }

func (c *interaction) processReleased() bool {
	select {
	case <-c.processDone:
	default:
		return false
	}
	select {
	case <-c.cleaned:
		return c.cleanupErr == nil && c.processEvidenceErr == nil
	default:
		return false
	}
}

func newSession(o Options) (*Session, error) {
	s := &Session{
		done: make(chan struct{}), clientReady: make(chan struct{}),
		outputDone:  make(chan struct{}),
		requestedID: o.ResumeID, discovery: freezeDiscoveryScope(&o),
		settingsGate: make(chan struct{}, 1),
	}
	s.traceBaseline = startupTrace(o.Env.Entries())
	s.traceCurrent, s.traceKnown = s.traceBaseline, true
	admission, err := newLiveAdmission(o, &s.mu)
	if err != nil {
		return nil, err
	}
	s.admission = admission
	if o.SessionID != "" {
		for _, record := range admission.confirmRoot(o.SessionID) {
			_ = s.fifo.Push(record, 0)
		}
	}
	if o.Initialize == nil || o.Initialize.ForwardSubagentText != nil && *o.Initialize.ForwardSubagentText {
		_ = s.fifo.Push(liveObservation("forwarding-not-confirmed", "initialize-forwardSubagentText-is-a-request", SubagentIdentity{}, nil), 0)
	}
	return s, nil
}

// configureLiveProjection runs before either transport starts the native reader.
func (s *Session) configureLiveProjection(ctx context.Context) {
	s.observeLiveGaps, s.captureLiveFrames = claudecontrol.LiveProjection(ctx)
	if s.observeLiveGaps && s.requestedID != "" {
		s.resumeStaging.active = true
		s.resumeStaging.business.events = s.fifo.Stats().Items
	}
}

// confirmClaimedRoot fixes the identity reported by claim_session and commits
// any observations the admission layer derives from caller-supplied history.
func (s *Session) confirmClaimedRoot(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.admissionStopped {
		return ErrClosed
	}
	for _, record := range s.admission.claimRoot(sessionID) {
		if err := s.fifo.Push(record, 0); err != nil {
			return err
		}
	}
	return nil
}

// bindClient publishes the process before initialize completes.
func (s *Session) bindClient(c *interaction) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.client = c
	close(s.clientReady)
	return s.closed
}

func (s *Session) Receive(ctx context.Context) (Received, error) {
	received, err := s.fifo.Pop(ctx)
	select {
	case <-s.done:
		s.mu.Lock()
		s.settleOutputLocked()
		s.mu.Unlock()
	default:
	}
	return received, err
}

// InitialPermissionMode reports the permission mode confirmed by initialize.
// An empty result means the CLI did not report a recognized mode.
func (s *Session) InitialPermissionMode() PermissionMode {
	return s.client.initialPermissionMode
}

func (s *Session) SessionID() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.admission.sessionID()
	return id, id != ""
}
func (s *Session) RequestedResumeID() string { return s.requestedID }
func (s *Session) Done() <-chan struct{}     { return s.done }
func (s *Session) Err() error                { s.mu.Lock(); defer s.mu.Unlock(); return s.cause }
func (s *Session) Submit(ctx context.Context, input Input) (Submission, error) {
	if ctx == nil {
		return Submission{}, dispatchFailure("submit", queue.ErrNilContext)
	}
	if err := s.acquireSettingsGate(ctx); err != nil {
		return Submission{}, dispatchFailure("submit", err)
	}
	defer s.releaseSettingsGate()
	if err := s.applyPromptTrace(ctx); err != nil {
		return Submission{}, err
	}
	err := s.client.sendInput(ctx, input)
	return Submission{Written: err == nil}, err
}

func (s *Session) acquireSettingsGate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.settingsGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-s.settingsGate
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Session) releaseSettingsGate() { <-s.settingsGate }

func (s *Session) Interrupt(ctx context.Context, _ InterruptOptions) error {
	if ctx == nil {
		return queue.ErrNilContext
	}
	select {
	case <-s.clientReady:
		s.mu.Lock()
		c := s.client
		s.mu.Unlock()
		return c.Interrupt(ctx)
	case <-s.done:
		if err := s.Err(); err != nil {
			return err
		}
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Session) Close() error {
	s.mu.Lock()
	c := s.client
	s.mu.Unlock()
	if c != nil {
		return c.Close()
	}
	return nil
}

// BeginClose stops normal admission and starts native shutdown without waiting
// for cleanup. A shutdown diagnostic can still arrive before stdout drains.
func (s *Session) BeginClose() {
	s.beginClose(true)
}

// BeginCleanup starts native shutdown after an observation failure, without
// classifying the subsequent process exit as an explicit shutdown.
func (s *Session) BeginCleanup() {
	s.beginClose(false)
}

func (s *Session) beginClose(explicit bool) {
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	if client != nil {
		client.beginClose(explicit)
	}
}

// CloseInput half-closes the SDK outbound writer while retaining the reader for
// final native frames. It is available only for stream-backed Sessions.
func (s *Session) CloseInput() error {
	s.mu.Lock()
	c := s.client
	s.mu.Unlock()
	if c == nil {
		return ErrClosed
	}
	return c.CloseInput()
}

func (s *Session) AbortWithRelease() (bool, error) {
	err := s.Abort()
	process, owned := s.LocalProcess()
	return owned && process.client.processReleased(), err
}

func (s *Session) Abort() error {
	err := s.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	discarded, _ := s.fifo.AbortAndCount(s.cause)
	if !s.outputSettled && discarded != 0 {
		s.outputErr = ErrOutputAbandoned
	}
	s.settleOutputLocked()
	return err
}

func (s *Session) settleOutputLocked() {
	if s.closed && !s.outputSettled && s.fifo.Stats().Items == 0 {
		s.outputSettled = true
		close(s.outputDone)
	}
}

func (s *Session) stopAdmission() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.admissionStopped = true
}

func (s *Session) finish(cause error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		if cause != nil && (s.cause == nil ||
			errors.Is(s.cause, ErrUnexpectedEOF) ||
			errors.Is(s.cause, ErrClosed)) {
			// Local Close and premature stream EOF are not authoritative peer
			// outcomes. A later completion failure still becomes observable.
			s.cause = cause
		}
		return
	}
	s.closed = true
	s.cause = cause
	close(s.done)
	s.admission.release()
	_ = s.fifo.Close(cause)
	s.settleOutputLocked()
}
func (c *interaction) acceptEvent(e Event) error { return c.session.accept(e) }

// accept runs in the native reader. Keep admission and FIFO commit under the
// lifecycle lock so requests and termination cannot overtake an accepted frame.
func (s *Session) accept(e Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if s.admissionStopped {
		return nil
	}
	records, err := s.admission.event(e)
	if s.observeLiveGaps && err == nil && s.ownsLiveFrame(e) &&
		(len(records) == 0 || records[0].Kind != ReceivedNative) {
		kind := ReceivedKind(claudecontrol.LiveConsumed)
		if !isTreeRootEvent(e) && e.RateLimit == nil && e.Reset == nil &&
			(e.IsReplay == nil || !*e.IsReplay) {
			kind = claudecontrol.LiveUnmapped
		}
		if s.captureLiveFrames || kind == claudecontrol.LiveUnmapped {
			records = append([]Received{s.liveFrame(kind, e)}, records...)
		}
	}
	return s.deliver(records, err)
}

// ownsLiveFrame is used for observation only. It cannot establish identity or
// confer control request authority. The process connection covers ID-less frames.
func (s *Session) ownsLiveFrame(e Event) bool {
	id := s.admission.sessionID()
	if id == "" {
		id = s.requestedID
	}
	return e.SessionID == "" || e.SessionID == id
}

func (s *Session) liveFrame(kind ReceivedKind, e Event) Received {
	if !s.captureLiveFrames && kind == claudecontrol.LiveUnmapped {
		e = Event{Type: e.Type, Subtype: e.Subtype, SessionID: e.SessionID}
	}
	return Received{Kind: kind, Event: &e, Raw: e.Raw, Origin: "live"}
}

func (s *Session) acceptLiveFrame(kind ReceivedKind, e Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.admissionStopped {
		return nil
	}
	return s.acceptLiveFrameLocked(kind, e)
}

func (s *Session) acceptLiveFrameLocked(kind ReceivedKind, e Event) error {
	if s.closed || !s.ownsLiveFrame(e) ||
		(!s.captureLiveFrames && (!s.observeLiveGaps || kind != claudecontrol.LiveUnmapped)) {
		return nil
	}
	return s.deliver([]Received{s.liveFrame(kind, e)}, nil)
}

func (s *Session) acceptWritesLost(event Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if s.writesLostSeen || event.IsReplay != nil && *event.IsReplay {
		return s.acceptLiveFrameLocked(claudecontrol.LiveConsumed, event)
	}
	fields := struct {
		Type                 string   `json:"type"`
		Subtype              string   `json:"subtype"`
		SessionID            string   `json:"session_id"`
		Lost                 []string `json:"lost"`
		ErrorCode            string   `json:"error_code"`
		TranscriptSessionIDs []string `json:"transcript_session_ids,omitempty"`
	}{}
	if json.Unmarshal(event.Raw, &fields) != nil || fields.SessionID == "" ||
		len(fields.Lost) == 0 || fields.ErrorCode == "" {
		return s.acceptLiveFrameLocked(claudecontrol.LiveUnmapped, event)
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	sanitized, err := parseEvent(raw)
	if err != nil {
		return err
	}
	s.writesLostSeen = true
	record := s.liveFrame(ReceivedNative, sanitized)
	if s.captureLiveFrames && s.ownsLiveFrame(event) {
		record.Raw = event.Raw
	}
	return s.deliver([]Received{record}, nil)
}

const (
	maxResumeBusinessEvents    = 128
	maxResumeObservationEvents = 1024
	maxResumeStagedBytes       = 4 << 20 // Per budget.
)

type resumeBudget struct {
	events int
	bytes  int
}

func (b *resumeBudget) add(size, eventLimit int) error {
	if b.events >= eventLimit {
		return &ResourceLimitError{Resource: claudecontrol.ResumeStaging, Limit: eventLimit}
	}
	if size > maxResumeStagedBytes-b.bytes {
		return &ResourceLimitError{Resource: claudecontrol.ResumeStaging, Limit: maxResumeStagedBytes}
	}
	b.events++
	b.bytes += size
	return nil
}

type resumeStaging struct {
	active                bool
	business, observation resumeBudget
}

// deliver commits one frame's records while mu is held. A terminal admission
// error may accompany an offending native frame that must remain drainable.
func (s *Session) deliver(records []Received, admissionErr error) error {
	items := make([]queue.Item[Received], 0, len(records))
	staging := s.resumeStaging
	for _, r := range records {
		size := len(r.Raw)
		if r.Event != nil {
			size = max(size, len(r.Event.Raw))
		}
		if staging.active {
			// The adapter awaits identity before draining the FIFO. Bound
			// both classes on admission without changing their order.
			budget, eventLimit := &staging.business, maxResumeBusinessEvents
			switch r.Kind {
			case claudecontrol.LiveConsumed, claudecontrol.LiveUnmapped:
				budget, eventLimit = &staging.observation, maxResumeObservationEvents
			}
			if err := budget.add(size, eventLimit); err != nil {
				return err
			}
		}
		items = append(items, queue.Item[Received]{Value: r, Bytes: int64(size)})
	}
	err := s.fifo.PushBatch(items)
	if err == nil {
		s.resumeStaging = staging
	}
	if admissionErr != nil {
		return admissionErr
	}
	return err
}

// UnattributedRecord is diagnostic material, never a live fact or answer handle.
type UnattributedRecord struct {
	Event      Event
	ReceivedAt time.Time
	Reason     string
}

// UnattributedSnapshot declares exactly the bounded retention and coverage gap.
type UnattributedSnapshot struct {
	Records              []UnattributedRecord
	Bytes                int
	Dropped, Expired     uint64
	MaxRecords, MaxBytes int
	Retention            time.Duration
	CoverageGap          bool
}

func (s *Session) Unattributed() UnattributedSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.admission.snapshot()
}
