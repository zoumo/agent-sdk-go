package agentopencode_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

func controlSession(t *testing.T) (context.Context, *peer, agent.Session, func() agent.Payload) {
	t.Helper()
	ctx, p, c := start(t)
	s, err := c.Open(ctx, agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	events, err := s.Events()
	require.NoError(t, err)
	return ctx, p, s, func() agent.Payload {
		t.Helper()
		event, err := events.Next(ctx)
		require.NoError(t, err)
		return event.Payload
	}
}

func (p *peer) serveControl(handler http.HandlerFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.control = handler
}

func TestSteerBeforeReceipt(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	release := make(chan struct{})
	input := agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}}}
	var calls atomic.Int32
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		var req opencode.SessionPromptRequest
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, new(opencode.SessionInboxDeliverySteer), req.Delivery)
		id := *req.ID
		if calls.Add(1) == 1 {
			p.frames <- fmt.Sprintf(`{"id":"start","created":11,"type":"session.execution.started","data":{"sessionID":%q}}`, s.ID())
			p.frames <- fmt.Sprintf(`{"id":"enqueue","type":"session.inbox.enqueued","data":{"sessionID":%q,"inboxID":%q,"item":{"type":"user","payload":{"text":"hello"}}}}`, s.ID(), id)
			select {
			case <-release:
			case <-ctx.Done():
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fmt.Fprintf(w, `{"data":{"sessionID":%q,"id":%q,"type":"user","delivery":"steer"}}`, s.ID(), id)
	})
	type result struct {
		receipt agent.InputReceipt
		err     error
	}
	done := make(chan result, 1)
	go func() { receipt, err := s.StartOrSteer(ctx, input); done <- result{receipt, err} }()
	require.Equal(t, agent.StateRunning, next().(agent.StateUpdatePayload).State)
	id := next().(agent.UserMessage).MessageID
	busy, err := s.StartOrSteer(ctx, input)
	require.NoError(t, err)
	require.Equal(t, agent.InputNotApplied, busy.Result)
	require.Empty(t, busy.Submission)
	require.Equal(t, new(false), busy.Acceptance.Sent)
	close(release)
	first := <-done
	require.NoError(t, first.err)
	require.Equal(t, id, first.receipt.Submission)
	require.Equal(t, new(true), first.receipt.Acceptance.NativeRecorded)
	p.frames <- fmt.Sprintf(`{"id":"step","type":"session.step.ended","data":{"sessionID":%q}}`, s.ID())
	second, err := s.StartOrSteer(ctx, input)
	require.NoError(t, err)
	require.Equal(t, agent.InputApplied, second.Result)
	require.NotEqual(t, id, second.Submission)
	require.EqualValues(t, 2, calls.Load())
	p.frames <- fmt.Sprintf(`{"id":"end","type":"session.execution.succeeded","data":{"sessionID":%q}}`, s.ID())
	require.Equal(t, agent.StateIdle, next().(agent.StateUpdatePayload).State)
}

func TestPromptEvidence(t *testing.T) {
	for _, scenario := range []string{"inbox", "message", "external", "rejected"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, p, s, _ := controlSession(t)
			var calls atomic.Int32
			var id string
			p.serveControl(func(w http.ResponseWriter, r *http.Request) {
				switch path.Base(r.URL.Path) {
				case "prompt":
					calls.Add(1)
					var req opencode.SessionPromptRequest
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
					id = *req.ID
					if scenario == "rejected" {
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					w.WriteHeader(http.StatusBadGateway)
				case "inbox":
					if scenario == "inbox" {
						fmt.Fprintf(w, `{"data":[{"id":%q,"sessionID":%q,"type":"user"}]}`, id, s.ID())
						return
					}
					fmt.Fprintf(w, `{"data":[{"id":"external","sessionID":%q,"type":"user"}]}`, s.ID())
				case id:
					if scenario == "message" {
						fmt.Fprintf(w, `{"data":{"type":"user","id":%q}}`, id)
						return
					}
					w.WriteHeader(http.StatusNotFound)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			})
			receipt, err := s.StartOrSteer(ctx, agent.Input{Content: []agent.ContentBlock{{Text: &agent.ContentBlockText{Text: "hello"}}}})
			require.EqualValues(t, 1, calls.Load())
			require.Equal(t, new(true), receipt.Acceptance.Sent)
			switch scenario {
			case "external":
				require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
				require.Empty(t, receipt.Result)
				require.NotEmpty(t, receipt.Submission)
				require.Nil(t, receipt.Acceptance.NativeAccepted)
				require.Nil(t, receipt.Acceptance.NativeRecorded)
			case "rejected":
				require.Equal(t, agent.ErrorNativeRejected, agent.CodeOf(err))
				require.Equal(t, agent.InputNotApplied, receipt.Result)
				require.Empty(t, receipt.Submission)
				require.Equal(t, new(false), receipt.Acceptance.NativeAccepted)
			default:
				require.NoError(t, err)
				require.Equal(t, agent.InputApplied, receipt.Result)
				require.Equal(t, new(true), receipt.Acceptance.NativeRecorded)
			}
		})
	}
}

func TestInterruptExternalExecution(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	var calls atomic.Int32
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"data":{"id":%q,"location":{"directory":"/remote"},"time":{"busy":42}}}`, s.ID())
			return
		}
		assert.True(t, strings.HasSuffix(r.URL.Path, "/interrupt"))
		calls.Add(1)
		fmt.Fprint(w, `{"interrupted":true}`)
	})
	opts := agent.InterruptOptions{OncePerTarget: true}
	idle, err := s.Interrupt(ctx, opts)
	require.NoError(t, err)
	require.Equal(t, agent.InterruptNoActiveWork, idle.Result)
	require.Equal(t, new(false), idle.Acceptance.Sent)
	for _, start := range []int{41, 42} {
		p.frames <- fmt.Sprintf(`{"id":"evt%d","type":"session.execution.started","created":%d,"data":{"sessionID":%q}}`, start, start, s.ID())
		require.Equal(t, agent.StateRunning, next().(agent.StateUpdatePayload).State)
		if start == 41 {
			rejected, err := s.Interrupt(ctx, opts)
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
			require.Equal(t, new(false), rejected.Acceptance.Sent)
		}
	}
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			receipt, err := s.Interrupt(ctx, opts)
			if err == nil && (receipt.Result != agent.InterruptAcknowledged || receipt.Acceptance.NativeRecorded != nil) {
				err = fmt.Errorf("unexpected interrupt receipt %v", receipt)
			}
			results <- err
		}()
	}
	for range cap(results) {
		require.NoError(t, <-results)
	}
	require.EqualValues(t, 1, calls.Load())
	require.NotImplements(t, (*agent.BackgroundCanceler)(nil), s)
	require.Equal(t, agent.StateRunning, s.Status().State)
	_, err = s.Interrupt(ctx, agent.InterruptOptions{})
	require.NoError(t, err)
	require.EqualValues(t, 2, calls.Load())
	p.frames <- fmt.Sprintf(`{"id":"stop","type":"session.execution.interrupted","data":{"sessionID":%q}}`, s.ID())
	require.Equal(t, "interrupted", next().(agent.StateUpdatePayload).StopReason)
	require.Equal(t, agent.StateIdle, s.Status().State)
}

func TestAnswerAuthority(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	require.False(t, s.Capabilities().Supports(agent.CapabilityElicitationForm))
	require.True(t, s.Capabilities().Supports(agent.CapabilityPermissionApprovalRequest))
	form := fmt.Sprintf(`{"sessionID":%q,"id":"frm_one","title":"Choice","fields":[{"type":"multiselect","key":"items","required":true,"options":[{"value":"a","label":"Alpha"}]},{"type":"integer","key":"count","minimum":1}]}`, s.ID())
	var calls atomic.Int32
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"data":[%s]}`, form)
			return
		}
		assert.Equal(t, "/api/session/"+s.ID()+"/form/frm_one/reply", r.URL.Path)
		var reply struct{ Answer map[string]any }
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&reply))
		assert.Equal(t, []any{"a"}, reply.Answer["items"])
		calls.Add(1)
		p.frames <- fmt.Sprintf(`{"id":"answered","type":"form.replied","data":{"sessionID":%q,"id":"frm_one","answer":{"items":["a"]}}}`, s.ID())
		w.WriteHeader(http.StatusNoContent)
	})
	p.frames <- fmt.Sprintf(`{"id":"request","type":"form.created","data":{"form":%s}}`, form)
	request := next().(agent.InteractionRequestedPayload)
	require.Equal(t, agent.StateRequiresAction, s.Status().State)
	require.Equal(t, agent.InteractionForm, request.Request.Kind)
	for _, data := range []map[string]any{{}, {"items": []string{"b"}}, {"items": []string{"a"}, "count": 0}, {"items": []string{"a"}, "extra": true}} {
		receipt, err := s.Answer(ctx, request.Interaction, agent.FormAnswer{Outcome: agent.FormAccept, Content: data})
		require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
		require.Equal(t, new(false), receipt.Acceptance.Sent)
	}
	answer := agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{"items": []string{"a"}}}
	_, _, other, _ := controlSession(t)
	_, err := other.Answer(ctx, request.Interaction, answer)
	require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.Answer(ctx, request.Interaction, answer); results <- err }()
	}
	first, second := <-results, <-results
	require.NotEqual(t, first == nil, second == nil)
	require.EqualValues(t, 1, calls.Load())
	closed := next().(agent.InteractionClosedPayload)
	require.Equal(t, agent.InteractionAnswered, closed.Outcome)
	require.Equal(t, request.Interaction, closed.Interaction)
	require.Equal(t, agent.StateIdle, s.Status().State)
	_, err = s.Answer(ctx, request.Interaction, answer)
	require.Error(t, err)
}

func TestPermissionAnswerScopeAndClose(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected native request %s", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	})
	var expected []agent.Payload
	for _, id := range []string{"per_one", "per_two"} {
		p.frames <- fmt.Sprintf(`{"id":%q,"type":"permission.asked","data":{"sessionID":%q,"id":%q,"action":"probe","resources":["demo"]}}`, id, s.ID(), id)
		req := next().(agent.InteractionRequestedPayload)
		assert.Equal(t, []agent.PermissionOption{{OptionID: "once", Name: "Allow once", Kind: agent.PermissionAllow, Scope: agent.PermissionScopeOnce}}, req.Request.Options)
		receipt, err := s.Answer(ctx, req.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionCancelled})
		assert.Equal(t, agent.ErrorUnsupported, agent.CodeOf(err))
		assert.ErrorContains(t, err, agent.ErrorReasonUnsupportedAnswer)
		assert.Equal(t, new(false), receipt.Acceptance.Sent)
		receipt, err = s.Answer(ctx, req.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "reject"})
		assert.ErrorContains(t, err, agent.ErrorReasonPermissionOptionNotOffered)
		assert.Equal(t, new(false), receipt.Acceptance.Sent)
		expected = append(expected, agent.InteractionClosedPayload{Interaction: req.Interaction, Outcome: agent.InteractionExpired, Reason: agent.ErrorReasonSessionClosed})
	}
	require.Equal(t, agent.StateRequiresAction, s.Status().State)
	require.NoError(t, s.Close(ctx))
	require.ElementsMatch(t, expected, []agent.Payload{next(), next()})
}

func TestExternalSettlement(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusConflict} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ctx, p, s, next := controlSession(t)
			data := fmt.Sprintf(`{"sessionID":%q,"id":"per_one","action":"probe","resources":["demo"]}`, s.ID())
			var checks, writes atomic.Int32
			p.serveControl(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if checks.Add(1) == 1 {
						fmt.Fprintf(w, `{"data":[%s]}`, data)
						return
					}
					fmt.Fprint(w, `{"data":[]}`)
					return
				}
				writes.Add(1)
				w.WriteHeader(status)
			})
			p.frames <- fmt.Sprintf(`{"id":"ask","type":"permission.asked","data":%s}`, data)
			request := next().(agent.InteractionRequestedPayload)
			_, err := s.Answer(ctx, request.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "unlisted"})
			require.Equal(t, agent.ErrorInvalidArgument, agent.CodeOf(err))
			answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"}
			receipt, err := s.Answer(ctx, request.Interaction, answer)
			require.Equal(t, agent.ErrorFailedPrecondition, agent.CodeOf(err))
			require.Equal(t, new(false), receipt.Acceptance.NativeAccepted)
			require.Equal(t, agent.InteractionExpired, next().(agent.InteractionClosedPayload).Outcome)
			_, err = s.Answer(ctx, request.Interaction, answer)
			require.Error(t, err)
			require.EqualValues(t, 2, checks.Load())
			require.EqualValues(t, 1, writes.Load())
		})
	}
}

func TestWorkExpiresPermission(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	p.frames <- fmt.Sprintf(`{"id":"started","type":"session.execution.started","created":25,"data":{"sessionID":%q}}`, s.ID())
	require.Equal(t, agent.StateRunning, next().(agent.StateUpdatePayload).State)
	p.frames <- fmt.Sprintf(`{"id":"ask","type":"permission.asked","data":{"sessionID":%q,"id":"per_one","action":"probe","resources":["demo"]}}`, s.ID())
	request := next().(agent.InteractionRequestedPayload)
	p.frames <- fmt.Sprintf(`{"id":"end","type":"session.execution.failed","data":{"sessionID":%q}}`, s.ID())
	require.Equal(t, agent.InteractionExpired, next().(agent.InteractionClosedPayload).Outcome)
	require.Equal(t, agent.StateIdle, next().(agent.StateUpdatePayload).State)
	_, err := s.Answer(ctx, request.Interaction, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"})
	require.Error(t, err)
}

func TestUnknownInterruptSharedOnlyWithinExecution(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	var calls atomic.Int32
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"data":{"id":%q,"location":{"directory":"/remote"},"time":{"busy":42}}}`, s.ID())
			return
		}
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	for i := 1; i <= 2; i++ {
		p.frames <- fmt.Sprintf(`{"id":"evt%d","type":"session.execution.started","created":42,"data":{"sessionID":%q}}`, i, s.ID())
		require.Equal(t, agent.StateRunning, next().(agent.StateUpdatePayload).State)
		for range 2 {
			receipt, err := s.Interrupt(ctx, agent.InterruptOptions{OncePerTarget: true})
			require.Equal(t, agent.ErrorOutcomeUnknown, agent.CodeOf(err))
			require.Equal(t, new(true), receipt.Acceptance.Sent)
			require.Nil(t, receipt.Acceptance.NativeAccepted)
			require.Empty(t, receipt.Result)
		}
		require.EqualValues(t, i, calls.Load())
		p.frames <- fmt.Sprintf(`{"id":"done%d","type":"session.execution.succeeded","data":{"sessionID":%q}}`, i, s.ID())
		require.Equal(t, agent.StateIdle, next().(agent.StateUpdatePayload).State)
	}
}

func TestCancelFormWithoutSettlementFrame(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	form := fmt.Sprintf(`{"sessionID":%q,"id":"frm_one","title":"Probe","fields":[{"type":"string","key":"q"}]}`, s.ID())
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, `{"data":[%s]}`, form)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	p.frames <- fmt.Sprintf(`{"id":"request","type":"form.created","data":{"form":%s}}`, form)
	ref := next().(agent.InteractionRequestedPayload).Interaction
	_, err := s.Answer(ctx, ref, &agent.FormAnswer{Outcome: agent.FormCancel})
	require.NoError(t, err)
	require.NoError(t, s.Close(ctx))
	require.Equal(t, agent.InteractionClosedPayload{Interaction: ref, Outcome: agent.InteractionCancelled}, next())
}

func TestExecutionEndPreservesSentAnswer(t *testing.T) {
	for _, outcome := range []agent.FormOutcome{agent.FormAccept, agent.FormCancel} {
		t.Run(string(outcome), func(t *testing.T) {
			ctx, p, s, next := controlSession(t)
			form := fmt.Sprintf(`{"sessionID":%q,"id":"frm_one","title":"Probe","fields":[{"type":"string","key":"q"}]}`, s.ID())
			p.serveControl(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					fmt.Fprintf(w, `{"data":[%s]}`, form)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			})
			p.frames <- fmt.Sprintf(`{"id":"start","type":"session.execution.started","data":{"sessionID":%q}}`, s.ID())
			require.Equal(t, agent.StateRunning, next().(agent.StateUpdatePayload).State)
			p.frames <- fmt.Sprintf(`{"id":"request","type":"form.created","data":{"form":%s}}`, form)
			ref := next().(agent.InteractionRequestedPayload).Interaction
			answer := agent.FormAnswer{Outcome: outcome}
			want := agent.InteractionCancelled
			if outcome == agent.FormAccept {
				answer.Content = map[string]any{"q": "yes"}
				want = agent.InteractionAnswered
			}
			_, err := s.Answer(ctx, ref, answer)
			require.NoError(t, err)
			p.frames <- fmt.Sprintf(`{"id":"end","type":"session.execution.succeeded","data":{"sessionID":%q}}`, s.ID())
			require.Equal(t, agent.InteractionClosedPayload{Interaction: ref, Outcome: want}, next())
			require.Equal(t, agent.StateIdle, next().(agent.StateUpdatePayload).State)
			p.frames <- fmt.Sprintf(`{"id":"late","type":"form.cancelled","data":{"sessionID":%q,"id":"frm_one"}}`, s.ID())
			p.frames <- fmt.Sprintf(`{"id":"again","type":"session.execution.started","data":{"sessionID":%q}}`, s.ID())
			require.IsType(t, agent.StateUpdatePayload{}, next())
		})
	}
}

func TestExecutionEndPermissionCheckFailure(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	var calls atomic.Int32
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/session/"+s.ID()+"/permission", r.URL.Path)
		calls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	})
	var refs []agent.InteractionRef
	for _, id := range []string{"one", "two"} {
		p.frames <- fmt.Sprintf(`{"id":%q,"type":"permission.asked","data":{"sessionID":%q,"id":%q,"action":"probe","resources":[]}}`, id, s.ID(), id)
		refs = append(refs, next().(agent.InteractionRequestedPayload).Interaction)
	}
	p.frames <- fmt.Sprintf(`{"id":"end","type":"session.execution.failed","data":{"sessionID":%q}}`, s.ID())
	require.Equal(t, "permission_check_failed", next().(agent.SessionErrorPayload).Reason)
	require.Equal(t, agent.StateRequiresAction, next().(agent.StateUpdatePayload).State)
	require.EqualValues(t, 1, calls.Load())
	p.frames <- fmt.Sprintf(`{"id":"reply","type":"permission.replied","data":{"sessionID":%q,"requestID":"one"}}`, s.ID())
	require.Equal(t, agent.InteractionClosedPayload{Interaction: refs[0], Outcome: agent.InteractionAnswered}, next())
	require.NoError(t, s.Close(ctx))
	require.Equal(t, refs[1], next().(agent.InteractionClosedPayload).Interaction)
}

func TestExecutionEndPermissionCheckClose(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	checking := make(chan struct{})
	stopped := make(chan struct{})
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		close(checking)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-ctx.Done():
		}
	})
	p.frames <- fmt.Sprintf(`{"id":"ask","type":"permission.asked","data":{"sessionID":%q,"id":"one","action":"probe","resources":[]}}`, s.ID())
	ref := next().(agent.InteractionRequestedPayload).Interaction
	p.frames <- fmt.Sprintf(`{"id":"end","type":"session.execution.failed","data":{"sessionID":%q}}`, s.ID())
	select {
	case <-checking:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.NoError(t, s.Close(ctx))
	require.NoError(t, s.Wait(ctx))
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("close did not cancel the pending check")
	}
	require.Equal(t, "failed", next().(agent.StateUpdatePayload).StopReason)
	require.Equal(t, ref, next().(agent.InteractionClosedPayload).Interaction)
}
