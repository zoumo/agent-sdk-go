package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"strings"
	"time"

	"github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

// sessionOwnership coordinates all uses of native thread identities on one
// connection. Its state shares Client.mu with response admission, membership and
// request routing. Network waits never hold that mutex. Only this module changes
// registrations, reservations and attachment release fences; native membership
// and original request authority remain with Session and the request registry.
type sessionOwnership struct {
	client             *Client
	generation         uint64
	owners             map[string]*Session
	attachments        map[string]*sessionAttachment
	reservations       int
	operations         map[string]int
	lateStartSlots     int
	lateStarts         map[ID]struct{}
	lateFenceSlots     int
	lateReleaseReplies map[ID]lateReleaseTarget
}

func (o *sessionOwnership) ownerLocked(id string) *Session { return o.owners[id] }

// Callers iterate under Client.mu without receiving a mutable registry.
func (o *sessionOwnership) sessionsLocked() iter.Seq[*Session] { return maps.Values(o.owners) }

// Every confirmed member retains the attachment until Session cleanup.
// Closed observers may still be present while release is in progress.
func (o *sessionOwnership) observersLocked(id string) iter.Seq[*Session] {
	var observers map[*Session]struct{}
	if a := o.attachments[id]; a != nil {
		observers = a.observers
	}
	return maps.Keys(observers)
}

// open admits a Session under Client.mu. Resume already knows its identity.
// Start reserves capacity until its response supplies an identity.
func (o *sessionOwnership) open(ctx context.Context, s *Session, options SessionOptions) error {
	c := o.client
	var recovery <-chan struct{}
	if options.Resume != nil && ctx.Value(codexbridge.RecoveryKey{}) == true {
		recovery = ctx.Done()
	}
	c.mu.Lock()
	if recovery != nil && c.cause == nil && ctx.Err() == nil {
		id := options.Resume.ThreadID
		attachment, owner := o.attachments[id], o.owners[id]
		if owner != nil && owner.closed && attachment != nil && attachment.retryScope == recovery {
			delete(o.owners, id)
			attachment.uncertain = nil
			attachment.retryScope = nil
		}
	}
	var err error
	switch {
	case c.cause != nil:
		err = c.cause
	case len(o.owners)+o.reservations >= c.limits.Subscriptions:
		err = ErrLimit
	case options.Resume != nil:
		if bindErr := o.bindLocked(s, options.Resume.ThreadID); bindErr != nil {
			err = &CallError{Method: "thread/resume", Dispatch: NotSent, Cause: bindErr}
		}
	default:
		o.reservations++
	}
	c.mu.Unlock()
	if err == nil {
		if options.Resume != nil {
			err = o.resume(ctx, s, *options.Resume, recovery)
		} else {
			defer func() {
				c.mu.Lock()
				defer c.mu.Unlock()
				// A bound Session already converted its reservation to an owner.
				if s.root == "" {
					o.reservations--
				}
			}()
			err = c.callWithOptions(ctx, "thread/start", options.Thread, nil, callOptions{
				sharedStart: !s.owned,
				accept: func(raw json.RawMessage) error {
					id, err := startedThreadID(raw)
					if err != nil {
						return err
					}
					if err := o.bindLocked(s, id); err != nil {
						return err
					}
					o.reservations--
					o.attachments[id].managed = true
					s.startRaw = append(json.RawMessage(nil), raw...)
					return nil
				},
			})
		}
	}
	if err != nil {
		s.cancel()
		if s.owned {
			_ = c.Close()
		}
	}
	return err
}

func startedThreadID(raw json.RawMessage) (string, error) {
	var response types.ThreadStartResponse
	if err := json.Unmarshal(raw, &response); err != nil {
		return "", err
	}
	if response.Thread.ID == "" {
		return "", ErrProtocol
	}
	return response.Thread.ID, nil
}

func (o *sessionOwnership) rememberLateStartLocked(id ID) {
	if o.lateStartSlots >= o.client.limits.Subscriptions {
		// Only unanswered starts can be evicted. Running releases keep their slot.
		var oldest ID
		for candidate := range o.lateStarts {
			if !oldest.Valid() || candidate.number < oldest.number {
				oldest = candidate
			}
		}
		if !oldest.Valid() || oldest.number > id.number {
			return
		}
		delete(o.lateStarts, oldest)
	} else {
		o.lateStartSlots++
	}
	if o.lateStarts == nil {
		o.lateStarts = make(map[ID]struct{})
	}
	o.lateStarts[id] = struct{}{}
}

func (o *sessionOwnership) settleLateStartLocked(requestID ID, result json.RawMessage) bool {
	if _, ok := o.lateStarts[requestID]; !ok {
		return false
	}
	delete(o.lateStarts, requestID)
	c := o.client
	if c.closing || c.terminalClosed {
		o.lateStartSlots--
		return false
	}
	id, err := startedThreadID(result)
	if err != nil || o.owners[id] != nil || o.operations[id] > 0 || o.busyLocked(id) || o.lateFenceSlots >= max(2, c.limits.Subscriptions) {
		o.lateStartSlots--
		return true
	}
	if o.attachments == nil {
		o.attachments = make(map[string]*sessionAttachment)
	}
	attachment := &sessionAttachment{releasing: true, lateStart: true}
	o.attachments[id] = attachment
	o.lateFenceSlots++
	deadline := time.Now().Add(c.limits.ShutdownTimeout)
	c.workers.Go(func() { o.releaseLateStart(lateReleaseTarget{threadID: id, attachment: attachment}, deadline) })
	return true
}

type lateReleaseTarget struct {
	threadID   string
	attachment *sessionAttachment
}

func (o *sessionOwnership) releaseLateStart(target lateReleaseTarget, deadline time.Time) {
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	_ = o.releaseAttachment(ctx, target.threadID, &target)
}

func (o *sessionOwnership) rememberLateReleaseLocked(id ID, target lateReleaseTarget) {
	if o.lateReleaseReplies == nil {
		o.lateReleaseReplies = make(map[ID]lateReleaseTarget)
	}
	o.lateReleaseReplies[id] = target
}

func (o *sessionOwnership) settleLateReleaseLocked(id ID, result json.RawMessage) bool {
	target, ok := o.lateReleaseReplies[id]
	if !ok {
		return false
	}
	delete(o.lateReleaseReplies, id)
	var response types.ThreadUnsubscribeResponse
	if o.attachments[target.threadID] == target.attachment && json.Unmarshal(result, &response) == nil && unsubscribeConfirmed(response.Status) {
		delete(o.attachments, target.threadID)
		o.lateFenceSlots--
	}
	return true
}

func (o *sessionOwnership) clearLateStartsLocked() {
	o.lateStartSlots -= len(o.lateStarts)
	clear(o.lateStarts)
	clear(o.lateReleaseReplies)
	for id, attachment := range o.attachments {
		if attachment.lateStart {
			delete(o.attachments, id)
		}
	}
	o.lateFenceSlots = 0
}

// bindLocked registers identity before the reader processes the next record.
func (o *sessionOwnership) bindLocked(s *Session, id string) error {
	if o.operations[id] > 0 || o.owners[id] != nil {
		return ErrOwnershipConflict
	}
	if len(o.owners) >= o.client.limits.Subscriptions {
		return ErrLimit
	}
	if o.owners == nil {
		o.owners = make(map[string]*Session)
	}
	if err := s.parents.Root(id); err != nil {
		return err
	}
	if !o.retainLocked(s, id) {
		return ErrOwnershipConflict
	}
	s.members[id] = struct{}{}
	o.generation++
	s.generation = o.generation
	s.root = id
	o.owners[id] = s
	return nil
}

// Notifications may precede the resume response; saved turns remain separate
// from Receive. A possibly dispatched failure detaches once, retaining a fence
// if the release cannot be confirmed.
func (o *sessionOwnership) resume(ctx context.Context, s *Session, params types.ThreadResumeParams, recovery <-chan struct{}) error {
	c := o.client
	err := c.callOwned(ctx, "thread/resume", params, nil, false, func(raw json.RawMessage) error {
		result := resumeThreadResult{expectedID: params.ThreadID}
		if err := json.Unmarshal(raw, &result); err != nil {
			return fmt.Errorf("%w: decode thread/resume result: %w", ErrProtocol, err)
		}
		o.attachments[s.root].managed = true
		s.resumeRaw = append(json.RawMessage(nil), raw...)
		s.beforeResume = s.queue.Stats().Items
		return nil
	}, s)
	if err != nil {
		var call *CallError
		c.mu.Lock()
		if errors.As(err, &call) && call.Dispatch != NotSent {
			o.attachments[s.root].managed = true
		}
		c.mu.Unlock()
		// Open will not return this Session, so no caller can drain its events.
		wait := context.WithoutCancel(ctx)
		if recovery != nil {
			wait = ctx
		}
		discarded, cleanup := s.abort(wait)
		if recovery != nil && cleanup.err != nil && threadClosing(err) {
			c.mu.Lock()
			attachment := o.attachments[s.root]
			if o.owners[s.root] == s && attachment != nil && threadClosing(attachment.uncertain) {
				attachment.retryScope = recovery
			}
			c.mu.Unlock()
		}
		if _, local := c.LocalProcess(); local && discarded > 0 {
			err = errors.Join(err, ErrAttachmentOutputLost)
		}
		if cleanup.releaseConfirmed && call != nil && call.Dispatch == Responded {
			var rpc *RPCError
			if errors.As(call.Cause, &rpc) {
				return &ResumeReleasedError{cause: err}
			}
		}
		return errors.Join(err, cleanup.err)
	}
	return nil
}

func threadClosing(err error) bool {
	call, ok := errors.AsType[*CallError](err)
	if !ok || call.Dispatch != Responded {
		return false
	}
	rpc, ok := errors.AsType[*RPCError](call.Cause)
	return ok && rpc.Code == -32001 && strings.EqualFold(strings.TrimSpace(rpc.Message), "thread is closing")
}

// call reserves a low-level operation for its entire dispatch and wait. Multiple
// low-level operations may coexist; their count fences out Session admission and
// observation, rather than serializing unrelated native calls.
func (o *sessionOwnership) call(ctx context.Context, id, method string, params, result any) error {
	c := o.client
	c.mu.Lock()
	if o.busyLocked(id) || o.owners[id] != nil {
		c.mu.Unlock()
		return ErrOwnershipConflict
	}
	if o.operations == nil {
		o.operations = make(map[string]int)
	}
	o.operations[id]++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		o.operations[id]--
		if o.operations[id] == 0 {
			delete(o.operations, id)
		}
	}()
	return c.Call(ctx, method, params, result)
}

type sessionCleanup struct {
	err              error
	releaseConfirmed bool
}

// close stops admission before cleanup and leaves a fence on uncertain release.
// Session.cleanupOnce serializes callers, without blocking the reader on I/O.
func (o *sessionOwnership) close(ctx context.Context, s *Session) sessionCleanup {
	c := o.client
	c.mu.Lock()
	s.finishLocked(nil)
	c.mu.Unlock()
	var cleanup sessionCleanup
	if s.owned {
		cleanup.err = c.Close()
		_ = o.release(ctx, s)
	} else {
		cleanup = o.release(ctx, s)
	}
	c.mu.Lock()
	if o.owners[s.root] == s && (cleanup.err == nil || c.cause != nil) {
		delete(o.owners, s.root)
	} else {
		cleanup.releaseConfirmed = false
	}
	c.mu.Unlock()
	return cleanup
}

// Native subscriptions are sets of connection IDs, not one attachment per
// resume. Keep references for all confirmed observers separately from main
// ownership and request authority. All fields are protected by Client.mu.
type sessionAttachment struct {
	observers       map[*Session]struct{}
	managed         bool
	releasing       bool
	uncertain       error
	retryScope      <-chan struct{}
	inputHalfClosed bool
	lateStart       bool
}

func (o *sessionOwnership) retainLocked(s *Session, id string) bool {
	if o.operations[id] > 0 {
		return false
	}
	if o.attachments == nil {
		o.attachments = make(map[string]*sessionAttachment)
	}
	a := o.attachments[id]
	if a == nil {
		a = &sessionAttachment{observers: make(map[*Session]struct{})}
		o.attachments[id] = a
	}
	if a.releasing || a.uncertain != nil || a.inputHalfClosed {
		return false
	}
	a.observers[s] = struct{}{}
	return true
}

// release removes this observer and releases only physical
// attachments no remaining Session needs. Failed or impossible release keeps a
// fence; neither a new owner nor a new observer can silently reuse it.
func (o *sessionOwnership) release(ctx context.Context, s *Session) sessionCleanup {
	c := o.client
	c.mu.Lock()
	var release []string
	var cleanup sessionCleanup
	var rootDetached, unconfirmed bool
	for id, a := range o.attachments {
		if _, ok := a.observers[s]; !ok {
			continue
		}
		if c.cause != nil || c.terminalClosed {
			delete(a.observers, s)
			if len(a.observers) == 0 {
				delete(o.attachments, id)
			}
			continue
		}
		delete(a.observers, s)
		if len(a.observers) != 0 {
			continue
		}
		if a.uncertain != nil {
			cleanup.err = errors.Join(cleanup.err, a.uncertain)
			continue
		}
		if a.inputHalfClosed {
			unconfirmed = true
			continue
		}
		if !a.managed || c.cause != nil {
			delete(o.attachments, id)
			continue
		}
		a.releasing = true
		release = append(release, id)
	}
	c.mu.Unlock()
	for _, id := range release {
		releaseCtx, cancel := context.WithTimeout(ctx, c.limits.ShutdownTimeout)
		err := o.releaseAttachment(releaseCtx, id, nil)
		cancel()
		if err == nil {
			rootDetached = rootDetached || id == s.root
		} else {
			unconfirmed = true
		}
		if !errors.Is(err, ErrInputClosed) {
			cleanup.err = errors.Join(cleanup.err, err)
		}
	}
	cleanup.releaseConfirmed = rootDetached && !unconfirmed && cleanup.err == nil
	return cleanup
}

func (o *sessionOwnership) releaseAttachment(ctx context.Context, id string, target *lateReleaseTarget) error {
	c := o.client
	err := ErrInputClosed
	if !c.streamsInputHalfClosed() {
		var response types.ThreadUnsubscribeResponse
		err = c.callWithOptions(ctx, "thread/unsubscribe", types.ThreadUnsubscribeParams{ThreadID: id}, &response, callOptions{
			lateRelease: target,
		})
		if err == nil && !unsubscribeConfirmed(response.Status) {
			err = errors.New("codex: unknown unsubscribe result")
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if target != nil {
		o.lateStartSlots--
		if o.attachments[id] != target.attachment {
			return err
		}
	}
	if attachment := o.attachments[id]; attachment != nil {
		var call *CallError
		notSent := errors.Is(err, ErrInputClosed)
		if errors.As(err, &call) {
			notSent = call.Dispatch == NotSent
		}
		if err == nil || c.terminalClosed || (target != nil && notSent) {
			delete(o.attachments, id)
			if attachment.lateStart {
				o.lateFenceSlots--
			}
		} else {
			attachment.releasing = false
			if c.transport.StreamInput() != nil && errors.Is(err, ErrInputClosed) {
				attachment.inputHalfClosed = true
			} else {
				attachment.uncertain = err
			}
		}
	}
	return err
}

func unsubscribeConfirmed(status types.ThreadUnsubscribeStatus) bool {
	return status == types.ThreadUnsubscribeStatusUnsubscribed ||
		status == types.ThreadUnsubscribeStatusNotLoaded ||
		status == types.ThreadUnsubscribeStatusNotSubscribed
}

// busyLocked covers both active observers and release tombstones.
func (o *sessionOwnership) busyLocked(id string) bool {
	a := o.attachments[id]
	return a != nil && (len(a.observers) != 0 || a.releasing || a.uncertain != nil || a.inputHalfClosed)
}
