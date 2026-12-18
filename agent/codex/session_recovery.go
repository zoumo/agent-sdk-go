package agentcodex

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/codex"
	ct "github.com/zoumo/agent-sdk-go/client/codex/types"
	"github.com/zoumo/agent-sdk-go/internal/codexbridge"
)

type recoveryQueue struct {
	mu         sync.Mutex
	running    int
	background bool
	waiting    []*recoveryWaiter
}

type recoveryWaiter struct {
	idle  bool
	ready chan struct{}
}

func (queue *recoveryQueue) schedule() {
	for queue.running < 2 && len(queue.waiting) != 0 {
		next := queue.waiting[0]
		if next.idle && queue.background {
			return
		}
		queue.waiting = slices.Delete(queue.waiting, 0, 1)
		queue.running++
		queue.background = queue.background || next.idle
		close(next.ready)
	}
}

func (queue *recoveryQueue) acquire(ctx context.Context, idle bool) error {
	waiter := &recoveryWaiter{idle: idle, ready: make(chan struct{})}
	queue.mu.Lock()
	index := len(queue.waiting)
	for !idle && index > 0 && queue.waiting[index-1].idle {
		index--
	}
	queue.waiting = slices.Insert(queue.waiting, index, waiter)
	queue.schedule()
	queue.mu.Unlock()
	select {
	case <-waiter.ready:
		return nil
	case <-ctx.Done():
		queue.mu.Lock()
		if index := slices.Index(queue.waiting, waiter); index >= 0 {
			queue.waiting = slices.Delete(queue.waiting, index, index+1)
			queue.mu.Unlock()
		} else {
			queue.mu.Unlock()
			queue.release(idle)
		}
		return ctx.Err()
	}
}

func (queue *recoveryQueue) release(idle bool) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.running--
	if idle {
		queue.background = false
	}
	queue.schedule()
}

type recoveryPlan struct {
	params   ct.ThreadResumeParams
	home     string
	thread   ct.Thread
	policy   ct.AskForApproval
	reviewer ct.ApprovalsReviewer
	sandbox  ct.SandboxPolicy
	profile  ct.Optional[ct.ActivePermissionProfile]
}

func recoveryOptions(options codex.SessionOptions, native *codex.Session) *recoveryPlan {
	plan := &recoveryPlan{home: options.Client.ServerInfo().CodexHome}
	if options.Resume != nil {
		plan.params = *options.Resume
		response, _ := native.ResumeResponse()
		plan.params.Cwd = ct.Some(response.Cwd)
		plan.thread, plan.policy, plan.reviewer = response.Thread, response.ApprovalPolicy, response.ApprovalsReviewer
		plan.sandbox, plan.profile = response.Sandbox, response.ActivePermissionProfile
	} else {
		start := options.Thread
		plan.params = ct.ThreadResumeParams{
			ThreadID: native.ThreadID(), Config: start.Config,
			ApprovalPolicy: start.ApprovalPolicy, ApprovalsReviewer: start.ApprovalsReviewer,
			Permissions: start.Permissions, Sandbox: start.Sandbox, DeveloperInstructions: start.DeveloperInstructions,
		}
		response, _ := native.StartResponse()
		plan.params.Cwd = ct.Some(response.Cwd)
		plan.thread, plan.policy, plan.reviewer = response.Thread, response.ApprovalPolicy, response.ApprovalsReviewer
		plan.sandbox, plan.profile = response.Sandbox, response.ActivePermissionProfile
	}
	plan.thread.Turns = nil
	if _, ok := plan.params.ApprovalPolicy.Get(); ok {
		plan.params.ApprovalPolicy = ct.Some(plan.policy)
	}
	plan.params.Model = ct.Optional[string]{}
	if config, ok := plan.params.Config.Get(); ok {
		delete(config, "model_reasoning_effort")
	}
	plan.params.ExcludeTurns = ct.Some(true)
	plan.params.InitialTurnsPage = ct.Some(ct.ThreadResumeInitialTurnsPageParams{
		ItemsView: ct.Some(ct.TurnItemsViewFull), SortDirection: ct.Some(ct.SortDirectionDesc),
	})
	return plan
}

func (plan *recoveryPlan) verify(response ct.ThreadResumeResponse) (mainTurnOwnership, error) {
	before, after := plan.thread, response.Thread
	if before.ID != after.ID || before.SessionID == "" || before.SessionID != after.SessionID ||
		before.CreatedAt != after.CreatedAt || before.ModelProvider != after.ModelProvider ||
		before.Cwd != after.Cwd || response.Cwd != before.Cwd || before.Cwd != plan.params.Cwd.ValueOr("") ||
		before.ParentThreadID.ValueOr("") != after.ParentThreadID.ValueOr("") ||
		strings.Contains(after.Path.ValueOr(""), "/archived_sessions/") {
		return mainTurnOwnership{}, errors.New("codex: recovery thread identity or working directory mismatch")
	}
	if !reflect.DeepEqual(plan.policy, response.ApprovalPolicy) || plan.reviewer != response.ApprovalsReviewer ||
		!reflect.DeepEqual(plan.sandbox, response.Sandbox) || !reflect.DeepEqual(plan.profile, response.ActivePermissionProfile) {
		return mainTurnOwnership{}, adapterError(agent.ErrorNativeRejected, ErrorReasonPermissionPresetMismatch,
			"Codex recovery permissions changed", nil)
	}
	var work mainTurnOwnership
	turns := after.Turns
	if page, ok := response.InitialTurnsPage.Get(); ok {
		turns = page.Data
	}
	for _, turn := range turns {
		if turn.Status == ct.TurnStatusInProgress {
			if turn.ID == "" || work.activeTurn != "" {
				return work, errors.New("ambiguous active Codex turn")
			}
			work.activeTurn = turn.ID
		}
	}
	if (after.Status.Active == nil && after.Status.Idle == nil) || (after.Status.Active != nil) != (work.activeTurn != "") {
		return work, errUnconfirmedWork
	}
	return work, nil
}

var errUnconfirmedWork = errors.New("codex: recovery could not confirm current work")

func recoveringError() error {
	return adapterError(agent.ErrorUnavailable, "session_recovering", "Codex session is recovering; operation not sent", nil)
}

func (s *session) disconnectedLocked() bool {
	if s.client == nil {
		return false
	}
	select {
	case <-s.client.Done():
		return true
	default:
		return false
	}
}

func (s *session) recoveringLocked() bool {
	return s.reconciling || s.disconnectedLocked()
}

func (s *session) recoverAttachment(deliver func(codex.Received) error) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return context.Canceled
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.cancelRecovery = cancel
	idle := s.mainTurn.activeTurn == "" && !s.mainTurn.inputBlocked() && len(s.interactions) == 0 &&
		(s.state == nil && s.recovery.thread.Status.Idle != nil || s.state != nil && *s.state == agent.StateIdle)
	s.mu.Unlock()
	if err := s.expireAttachment(); err != nil {
		return err
	}
	client, err := s.provider.recoveryClient(ctx, idle)
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	delivered := map[string]turnFacts{s.checkpoint.current: s.checkpoint.facts}
	if s.carriedCommands == nil {
		s.carriedCommands = make(map[toolIdentityKey]bool)
	}
	for key := range s.toolIdentities {
		if s.pendingCommand(key) {
			s.carriedCommands[key] = false
		}
	}
	for delay := time.Second; ; {
		s.overlap = recoveryOverlap{candidate: s.checkpoint, delivered: delivered}
		discard, attemptErr := s.reattach(ctx, client)
		if attemptErr == nil {
			attemptErr = s.finishHandoff(ctx, deliver)
			if attemptErr == nil {
				s.provider.recoveries.release(idle)
				return nil
			}
			discard = s.native
			s.mu.Lock()
			if !s.closed {
				s.native = nil
			}
			s.mu.Unlock()
			attemptErr = errors.Join(attemptErr, s.expireAttachment())
		}
		s.overlap = recoveryOverlap{}
		if discard != nil {
			attemptErr = errors.Join(attemptErr, codexbridge.Discard(ctx, discard))
		}
		s.provider.recoveries.release(idle)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if client.Err() == nil {
			if !retryAttachment(attemptErr) {
				return attemptErr
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-client.Done():
			case <-time.After(delay):
				delay = min(delay*2, 8*time.Second)
			}
		}
		client, err = s.provider.recoveryClient(ctx, idle)
		if err != nil {
			return err
		}
	}
}

func (s *session) expireAttachment() error {
	s.mu.Lock()
	// Terminal observations are read-only. Keep the last confirmed list until
	// the replacement attachment can reconcile it.
	pending := s.clearInteractionsLocked()
	s.mu.Unlock()
	s.dynamicCalls = nil
	return s.pushEvents(s.closedInteractionEvents(pending, agent.InteractionExpired, agent.ErrorReasonNativeRequestEnded, time.Now().UTC()))
}

func (p *Core) recoveryClient(ctx context.Context, idle bool) (*codex.Client, error) {
	for ctx.Err() == nil {
		client, _, err := p.leases.AwaitResource(ctx)
		if err != nil {
			return nil, err
		}
		if err := p.recoveries.acquire(ctx, idle); err != nil {
			return nil, err
		}
		if client.Err() == nil && ctx.Err() == nil {
			return client, nil
		}
		p.recoveries.release(idle)
	}
	return nil, ctx.Err()
}

func retryAttachment(err error) bool {
	if errors.Is(err, errUnconfirmedWork) || errors.Is(err, codex.ErrLimit) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	rejection, ok := errors.AsType[*codex.RPCError](err)
	if !ok {
		return false
	}
	message := strings.ToLower(rejection.Message)
	return !strings.Contains(message, "archived") && (strings.Contains(message, "closing") ||
		strings.Contains(message, "temporarily unavailable") || strings.Contains(message, "busy") || rejection.Code == -32001)
}

func (s *session) reattach(ctx context.Context, client *codex.Client) (*codex.Session, error) {
	if client.ServerInfo().CodexHome != s.recovery.home {
		return nil, errors.New("codex: recovery home changed")
	}
	native, err := codex.Open(context.WithValue(ctx, codexbridge.RecoveryKey{}, true), codex.SessionOptions{Client: client, Resume: &s.recovery.params})
	if err != nil {
		return nil, err
	}
	response, _ := native.ResumeResponse()
	work, err := s.recovery.verify(response)
	if err == nil {
		err = s.compensate(ctx, client, response)
	}
	s.mu.Lock()
	deadline, _ := ctx.Deadline()
	switch {
	case s.closed:
		err = context.Canceled
	case !time.Now().Before(deadline):
		err = context.DeadlineExceeded
	case client.Err() != nil:
		err = client.Err()
	case err == nil:
		overlap := &s.overlap
		overlap.beforeResume, overlap.remaining = codexbridge.PendingEvents(native)
		s.reconciling = true
		s.native, s.client = native, client
		if work.activeTurn != "" {
			// The resume snapshot confirms the turn independently of whether
			// we already published a Running transition for it.
			work.confirmedByResume = true
			if s.state != nil && *s.state == agent.StateIdle {
				overlap.runningTurn = work.activeTurn
				work.suppressResumedRunning = true
			} else if s.state != nil && *s.state == agent.StateRunning && s.mainTurn.activeTurn == work.activeTurn {
				work.suppressResumedRunning = true
			}
			s.state = new(agent.StateRunning)
		} else if s.state != nil && *s.state != agent.StateIdle {
			overlap.idleFrom = s.state
			overlap.idleTurn = s.mainTurn.activeTurn
			if overlap.turns[overlap.candidate.current] {
				overlap.idleTurn = overlap.candidate.current
			}
			work.markRetired(overlap.idleTurn, 0, false)
		} else {
			s.state = new(agent.StateIdle)
		}
		for _, turnID := range []string{s.checkpoint.previous, s.checkpoint.current} {
			if turnID == "" || turnID == work.activeTurn || turnID == overlap.idleTurn {
				continue
			}
			if entry, ok := s.mainTurn.retiredState(turnID); ok && entry.completed {
				work.markRetired(turnID, entry.startedAt, true)
			}
		}
		if work.activeTurn != "" && work.activeTurn == s.mainTurn.activeTurn {
			work.interrupt = s.mainTurn.interrupt
		}
		s.mainTurn = work
		maps.DeleteFunc(s.toolIdentities, func(key toolIdentityKey, _ toolIdentity) bool { return !s.pendingCommand(key) })
		s.parentMu.Lock()
		clear(s.parents)
		s.parentMu.Unlock()
	}
	s.mu.Unlock()
	if err != nil {
		return native, err
	}
	return nil, nil
}

func (s *session) superseded(received codex.Received) bool {
	if s.overlap.beforeResume == 0 {
		return false
	}
	s.overlap.beforeResume--
	if received.Event == nil || received.Source.ThreadID != s.id {
		return false
	}
	switch received.Event.Method {
	case "thread/status/changed", "turn/started":
		return true
	case "turn/completed":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.overlap.idleFrom == nil || received.Source.TurnID != s.overlap.idleTurn
	}
	return false
}

func (s *session) finishHandoff(ctx context.Context, deliver func(codex.Received) error) error {
	native := s.native
	abort := context.AfterFunc(ctx, func() { _ = codexbridge.Discard(ctx, native) })
	defer abort()
	if turn := s.overlap.runningTurn; turn != "" {
		if err := s.publishHandoffState(turn, agent.StateIdle, agent.StateRunning); err != nil {
			return err
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.client.Err(); err != nil {
			return err
		}
		if s.overlap.remaining == 0 {
			break
		}
		received, err := native.Receive(ctx)
		if err != nil {
			return err
		}
		if err := deliver(received); err != nil {
			return err
		}
		s.overlap.remaining--
	}
	if err := s.publishHandoffIdle(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return context.Canceled
	}
	deadline, _ := ctx.Deadline()
	if !time.Now().Before(deadline) || !abort() {
		return context.DeadlineExceeded
	}
	if err := s.client.Err(); err != nil {
		return err
	}
	s.checkpoint = s.overlap.candidate
	s.overlap = recoveryOverlap{}
	s.reconciling = false
	s.cancelRecovery = nil
	return nil
}

func (s *session) publishHandoffIdle() error {
	s.mu.Lock()
	previous := s.overlap.idleFrom
	if previous == nil || s.state != previous || s.closed {
		s.mu.Unlock()
		return nil
	}
	s.state = new(agent.StateIdle)
	turn := s.overlap.idleTurn
	s.mu.Unlock()
	return s.publishHandoffState(turn, *previous, agent.StateIdle)
}

func (s *session) publishHandoffState(turn string, previous, next agent.SessionState) error {
	s.mu.Lock()
	statusSnapshot := s.background.Snapshot(next)
	s.mu.Unlock()
	source := ct.EventIdentity{ThreadID: s.id, TurnID: turn}
	event, err := s.newEvent(codex.Received{Source: source},
		"thread/resume", "", agent.StateUpdatePayload{PreviousState: previous, SessionStatus: statusSnapshot}, time.Now().UTC(), nil)
	if err != nil {
		return err
	}
	status := agent.WorkActive
	if next == agent.StateIdle {
		status = agent.WorkInactive
	}
	event.Work = &agent.WorkEvidence{ID: turn, Status: status}
	return s.publishObserved(codex.Received{Source: source}, []agent.Event{event})
}
