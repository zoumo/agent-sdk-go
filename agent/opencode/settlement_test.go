package agentopencode

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
	"github.com/zoumo/agent-sdk-go/client/opencode"
)

const approval = `{"sessionID":"ses_test","id":"per_one","action":"probe","resources":["demo"]}`

func settlementSession(t *testing.T, handler http.HandlerFunc) (*session, agent.EventStream) {
	t.Helper()
	conn := &connection{sessions: make(map[string]*session)}
	if handler != nil {
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		client, err := opencode.New(opencode.ConnectOptions{URL: server.URL})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, client.Close()) })
		conn.client = client
	}
	cfg, err := prepare(agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true})
	require.NoError(t, err)
	s := newSession(New(Config{}), conn, "ses_test", cfg)
	conn.sessions[s.id] = s
	reader, err := s.Events()
	require.NoError(t, err)
	return s, reader
}

func TestDetachedAnswerReleasesClaim(t *testing.T) {
	checked := make(chan struct{})
	resume := make(chan struct{})
	s, reader := settlementSession(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected answer after detach")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		close(checked)
		<-resume
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[`+approval+`]}`)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, s.publish(ctx, &opencode.Event{Type: "permission.asked", Data: []byte(approval)}))
	event, err := reader.Next(ctx)
	require.NoError(t, err)
	ref := event.Payload.(agent.InteractionRequestedPayload).Interaction
	done := make(chan error, 1)
	go func() {
		_, err := s.Answer(ctx, ref, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"})
		done <- err
	}()
	select {
	case <-checked:
	case <-ctx.Done():
		close(resume)
		t.Fatal(ctx.Err())
	}
	s.conn.detach(s.id)
	close(resume)
	require.ErrorContains(t, <-done, agent.ErrorReasonInteractionNotPending)
	s.stream.ObservationEnded(nil)
	require.NoError(t, s.Wait(ctx))
	event, err = reader.Next(ctx)
	require.NoError(t, err)
	require.Equal(t, agent.InteractionClosedPayload{Interaction: ref, Outcome: agent.InteractionExpired, Reason: agent.ErrorReasonSessionTerminated}, event.Payload)
}

func TestBacklogSettlesAdmittedRequests(t *testing.T) {
	for _, scenario := range []string{"reply", "expire", "answer", "unadmitted"} {
		t.Run(scenario, func(t *testing.T) {
			s, reader := settlementSession(t, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			require.NoError(t, s.publish(ctx, &opencode.Event{ID: "run", Type: "session.execution.started", Data: []byte(approval)}))
			_, err := reader.Next(ctx)
			require.NoError(t, err)
			var expected []agent.InteractionRef
			for _, data := range []string{approval, `{"sessionID":"ses_test","id":"per_two","action":"probe","resources":[]}`} {
				require.NoError(t, s.publish(ctx, &opencode.Event{Type: "permission.asked", Data: []byte(data)}))
				event, err := reader.Next(ctx)
				require.NoError(t, err)
				expected = append(expected, event.Payload.(agent.InteractionRequestedPayload).Interaction)
			}
			delta := &opencode.Event{Type: "session.text.delta", Data: []byte(`{"sessionID":"ses_test","assistantMessageID":"m","delta":"x"}`)}
			const unread = 4100
			for range unread {
				require.NoError(t, s.publish(ctx, delta))
			}
			first := agent.InteractionExpired
			switch scenario {
			case "reply":
				first = agent.InteractionAnswered
				err = s.publish(ctx, &opencode.Event{Type: "permission.replied", Data: []byte(`{"sessionID":"ses_test","requestID":"per_one"}`)})
			case "expire":
				err = s.publish(ctx, &opencode.Event{Type: "session.execution.succeeded", Data: []byte(approval)})
			case "answer":
				first = agent.InteractionFailed
				s.finishInteraction(expected[0], first)
			case "unadmitted":
				request := &opencode.Event{Type: "permission.asked", Data: []byte(`{"sessionID":"ses_test","id":"per_three","action":"probe","resources":[]}`)}
				_, projected, projectErr := s.project(ctx, request, s.id)
				require.NoError(t, projectErr)
				require.IsType(t, agent.InteractionRequestedPayload{}, projected)
			}
			require.NoError(t, err)
			cause := errors.New("observation lost")
			s.stream.ObservationEnded(cause)
			require.ErrorIs(t, s.Wait(ctx), cause)
			for range unread {
				_, err := reader.Next(ctx)
				require.NoError(t, err)
			}
			var actual []agent.InteractionRef
			for {
				event, readErr := reader.Next(ctx)
				if readErr != nil {
					require.ErrorIs(t, readErr, cause)
					break
				}
				if event.Type() == agent.EventSessionStateUpdate {
					require.Equal(t, "expire", scenario)
					continue
				}
				closed := event.Payload.(agent.InteractionClosedPayload)
				actual = append(actual, closed.Interaction)
				want := agent.InteractionExpired
				if closed.Interaction == expected[0] {
					want = first
				}
				require.Equal(t, want, closed.Outcome)
			}
			require.ElementsMatch(t, expected, actual)
		})
	}
}

func TestInboundQueueDrainsOnDisconnectAndAbortsOnClose(t *testing.T) {
	for _, terminate := range []string{"disconnect", "close"} {
		t.Run(terminate, func(t *testing.T) {
			s, reader := settlementSession(t, nil)
			s.conn.done = make(chan struct{})
			const frames = 300
			for index := range frames {
				frame := &opencode.Event{
					Type: "session.text.delta",
					Data: []byte(fmt.Sprintf(`{"sessionID":"ses_test","assistantMessageID":"message-%d","delta":"x"}`, index)),
				}
				require.NoError(t, s.incoming.Push(frame, 0))
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if terminate == "close" {
				closed := make(chan error, 1)
				go func() { closed <- s.Close(ctx) }()
				<-s.lifetime.Done()
				s.observe()
				require.NoError(t, <-closed)
				require.NoError(t, s.Wait(ctx))
			} else {
				cause := errors.New("SSE disconnected")
				s.conn.cause = cause
				s.conn.finishRead()
				s.observe()
				require.ErrorIs(t, s.Wait(ctx), cause)
				for index := range frames {
					event, err := reader.Next(ctx)
					require.NoError(t, err)
					require.Equal(t, fmt.Sprintf("message-%d", index), event.Payload.(agent.MessageChunk).MessageID)
				}
				_, err := reader.Next(ctx)
				require.ErrorIs(t, err, cause)
			}
			require.True(t, s.incoming.Stats().Closed)
			require.Zero(t, s.incoming.Stats().Items)
			reader.(agent.DiscardableEventStream).Discard()
		})
	}
}

func TestExecutionEndWaitsForAnswer(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			sent, release := make(chan struct{}), make(chan struct{})
			s, reader := settlementSession(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"data":[`+approval+`]}`)
					return
				}
				close(sent)
				select {
				case <-release:
				case <-ctx.Done():
				}
				w.WriteHeader(status)
			})
			require.NoError(t, s.publish(ctx, &opencode.Event{Type: "session.execution.started", ID: "run", Data: []byte(approval)}))
			_, err := reader.Next(ctx)
			require.NoError(t, err)
			require.NoError(t, s.publish(ctx, &opencode.Event{Type: "permission.asked", Data: []byte(approval)}))
			e, err := reader.Next(ctx)
			require.NoError(t, err)
			ref := e.Payload.(agent.InteractionRequestedPayload).Interaction
			answer := make(chan error, 1)
			go func() {
				_, err := s.Answer(ctx, ref, agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"})
				answer <- err
			}()
			select {
			case <-sent:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			end := make(chan error, 1)
			go func() {
				end <- s.publish(ctx, &opencode.Event{Type: "session.execution.succeeded", Data: []byte(approval)})
			}()
			require.Eventually(t, func() bool { return s.Status().State != agent.StateRequiresAction }, time.Second, time.Millisecond)
			close(release)
			want := agent.InteractionAnswered
			if status == http.StatusNoContent {
				require.NoError(t, <-answer)
			} else {
				require.Error(t, <-answer)
				want = agent.InteractionFailed
			}
			require.NoError(t, <-end)
			e, err = reader.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, agent.InteractionClosedPayload{Interaction: ref, Outcome: want}, e.Payload)
			e, err = reader.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, agent.StateIdle, e.Payload.(agent.StateUpdatePayload).State)
			s.stream.ObservationEnded(nil)
			require.NoError(t, s.Wait(ctx))
		})
	}
}

func TestExecutionEndWaitsForUnboundForm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, reader := settlementSession(t, nil)
		ctx := t.Context()
		form := []byte(`{"form":{"sessionID":"ses_test","id":"f","title":"Probe","fields":[{"type":"string","key":"q"}]}}`)
		require.NoError(t, s.publish(ctx, &opencode.Event{Type: "form.created", Data: form}))
		event, err := reader.Next(ctx)
		require.NoError(t, err)
		ref := event.Payload.(agent.InteractionRequestedPayload).Interaction
		entry := s.requests[ref]
		require.True(t, entry.slot.Claim())
		entry.answerDone = make(chan struct{})
		end := make(chan error, 1)
		go func() {
			end <- s.publish(ctx, &opencode.Event{Type: "session.execution.interrupted", Data: []byte(approval)})
		}()
		synctest.Wait()
		require.Empty(t, end)
		entry.slot.CompleteSent(agent.InteractionCancelled)
		close(entry.answerDone)
		require.NoError(t, <-end)
		event, err = reader.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.InteractionClosedPayload{Interaction: ref, Outcome: agent.InteractionCancelled}, event.Payload)
		event, err = reader.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.StateIdle, event.Payload.(agent.StateUpdatePayload).State)
		s.stream.ObservationEnded(nil)
		require.NoError(t, s.Wait(ctx))
	})
}
