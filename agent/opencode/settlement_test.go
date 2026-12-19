package agentopencode

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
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
	require.NoError(t, s.publish(&opencode.Event{Type: "permission.asked", Data: []byte(approval)}))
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
	for _, scenario := range []string{"reply", "expire", "partial", "answer", "unadmitted"} {
		t.Run(scenario, func(t *testing.T) {
			s, reader := settlementSession(t, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			require.NoError(t, s.publish(&opencode.Event{ID: "run", Type: "session.execution.started", Data: []byte(approval)}))
			_, err := reader.Next(ctx)
			require.NoError(t, err)
			var expected []agent.InteractionRef
			for _, data := range []string{approval, `{"sessionID":"ses_test","id":"per_two","action":"probe","resources":[]}`} {
				require.NoError(t, s.publish(&opencode.Event{Type: "permission.asked", Data: []byte(data)}))
				event, err := reader.Next(ctx)
				require.NoError(t, err)
				expected = append(expected, event.Payload.(agent.InteractionRequestedPayload).Interaction)
			}
			delta := &opencode.Event{Type: "session.text.delta", Data: []byte(`{"sessionID":"ses_test","assistantMessageID":"m","delta":"x"}`)}
			unread := 4096
			if scenario == "partial" {
				unread-- // Admit exactly one of the two expirations.
			}
			for range unread {
				require.NoError(t, s.publish(delta))
			}
			first := agent.InteractionExpired
			switch scenario {
			case "reply":
				first = agent.InteractionAnswered
				err = s.publish(&opencode.Event{Type: "permission.replied", Data: []byte(`{"sessionID":"ses_test","requestID":"per_one"}`)})
			case "expire", "partial":
				err = s.publish(&opencode.Event{Type: "session.execution.succeeded", Data: []byte(approval)})
			case "answer":
				first = agent.InteractionFailed
				s.finishInteraction(expected[0], first)
				err = context.Cause(s.lifetime)
			case "unadmitted":
				err = s.publish(&opencode.Event{Type: "permission.asked", Data: []byte(`{"sessionID":"ses_test","id":"per_three","action":"probe","resources":[]}`)})
			}
			require.Equal(t, agent.ErrorResourceExhausted, agent.CodeOf(err))
			s.stream.ObservationEnded(err)
			require.ErrorIs(t, s.Wait(ctx), err)
			for range unread {
				_, err := reader.Next(ctx)
				require.NoError(t, err)
			}
			var actual []agent.InteractionRef
			for {
				event, readErr := reader.Next(ctx)
				if readErr != nil {
					require.ErrorIs(t, readErr, err)
					break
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
