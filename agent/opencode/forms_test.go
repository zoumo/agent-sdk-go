package agentopencode_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestGlobalFormReportsOnlyToRegistrationOwner(t *testing.T) {
	ctx, peer, core := start(t)
	caps, err := core.Start(ctx)
	require.NoError(t, err)
	require.False(t, caps.Supports(agent.CapabilityElicitationForm))
	var ownerID string
	readers := make(map[string]agent.EventStream)
	for _, label := range []string{"A", "B"} {
		opts := options(label)
		opts.DisableNativeEvents = label == "B"
		s, err := core.Open(ctx, opts)
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close(ctx) })
		reader, err := s.Events()
		require.NoError(t, err)
		if !opts.DisableNativeEvents {
			e, err := reader.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, agent.EventSessionNativeEvent, e.Type())
		}
		if label == "A" {
			ownerID = s.ID()
		} else {
			peer.frames <- fmt.Sprintf(`{"id":"spoof","type":"mcp_elicitation_unattributed","data":{"sessionID":%q}}`, s.ID())
		}
		readers[s.ID()] = reader
	}
	peer.mu.Lock()
	var name string
	for alias, label := range peer.registered {
		if label == "A" {
			name = alias
		}
	}
	peer.mu.Unlock()
	require.NotEmpty(t, name)
	send := func(dir, server, kind string) {
		peer.frames <- fmt.Sprintf(`{"id":"evt","type":"form.created","location":{"directory":%q},"data":{"form":{"sessionID":"global","id":"frm_secret","metadata":{"kind":%q,"server":%q,"message":"private"},"title":"private","fields":[{"type":"string","key":"secret"}]}}}`, dir, kind, server)
	}
	send("/elsewhere", name, "mcp-elicitation")
	send("/remote", name+"_other", "mcp-elicitation")
	send("/remote", name, "other")
	send("/remote", name, "mcp-elicitation")
	peer.frames <- `{"id":"answer","type":"form.replied","data":{"sessionID":"global","id":"frm_secret","answer":{"secret":"private"}}}`
	for id, reader := range readers {
		peer.frames <- fmt.Sprintf(`{"id":"barrier","type":"session.execution.started","data":{"sessionID":%q}}`, id)
		if id == ownerID {
			e, err := reader.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, id, e.SessionID)
			require.Nil(t, e.Native)
			require.Equal(t, "mcp_elicitation_unattributed", e.Payload.(agent.SessionErrorPayload).Reason)
			require.NotContains(t, fmt.Sprint(e.Payload), "private")
		}
		e, err := reader.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, agent.StateRunning, e.Payload.(agent.StateUpdatePayload).State)
	}
}

func TestUnsupportedFormDiagnostic(t *testing.T) {
	_, p, s, next := controlSession(t)
	for _, field := range []string{
		`{"key":"secret","type":"string","hidden":true}`,
		`{"key":"secret","type":"external","url":"https://example.org"}`,
		`{"key":"secret","type":"string","format":"email"}`,
		`{"key":"secret","type":"integer","minimum":"9999999999999999"}`,
		`{"key":"secret","type":"string","when":[{"key":"other","op":"eq","value":"yes"}]}`,
	} {
		p.frames <- fmt.Sprintf(`{"id":"evt","type":"form.created","data":{"form":{"sessionID":%q,"id":"frm_secret","title":"secret","fields":[%s]}}}`, s.ID(), field)
		notice := next().(agent.SessionErrorPayload)
		require.Equal(t, "form_schema_unsupported", notice.Reason)
		require.NotContains(t, notice.Message, "secret")
		require.Equal(t, agent.StateIdle, s.Status().State)
	}
}

func TestQuestionDisabledAndSessionFormAvailable(t *testing.T) {
	ctx, p, s, next := controlSession(t)
	p.frames <- fmt.Sprintf(`{"id":"q","type":"form.created","data":{"form":{"sessionID":%q,"id":"frm_q","title":"Question","metadata":{"kind":"question"},"fields":[{"key":"q","type":"string"}]}}}`, s.ID())
	require.Equal(t, agent.ErrorReasonElicitationToolDisabled, next().(agent.SessionErrorPayload).Reason)
	require.Equal(t, agent.StateIdle, s.Status().State)
	p.frames <- fmt.Sprintf(`{"id":"manual","type":"form.created","data":{"form":{"sessionID":%q,"id":"frm_manual","title":"Choice","fields":[{"key":"flag","type":"boolean","default":false,"extension":true}]}}}`, s.ID())
	request := next().(agent.InteractionRequestedPayload)
	props := request.Request.RequestedSchema["properties"].(map[string]any)
	require.Equal(t, false, props["flag"].(map[string]any)["default"])

	// A replacement can keep the ID, title and fields but change who is asking.
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected %s for a replaced form", r.Method)
		}
		fmt.Fprintf(w, `{"data":[{"sessionID":%q,"id":"frm_manual","title":"Choice","metadata":{"kind":"question"},"fields":[{"key":"flag","type":"boolean","default":false,"extension":true}]}]}`, s.ID())
	})
	receipt, err := s.Answer(ctx, request.Interaction, agent.FormAnswer{Outcome: agent.FormAccept, Content: map[string]any{"flag": true}})
	require.Error(t, err)
	require.Equal(t, new(false), receipt.Acceptance.Sent)
}

func TestGlobalFormFollowsQueuedEvents(t *testing.T) {
	ctx, p, core := start(t)
	barrier, err := core.Open(ctx, agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = barrier.Close(ctx) })
	ready, err := barrier.Events()
	require.NoError(t, err)
	// Hold Open until the shared SSE reader reaches the other session.
	// The registering session cannot drain its incoming queue before then.
	p.mu.Lock()
	p.onInstruction = func(id string) {
		p.frames <- fmt.Sprintf(`{"id":"before","type":"session.text.delta","data":{"sessionID":%q,"assistantMessageID":"m","delta":"first"}}`, id)
		for name := range p.registered {
			p.frames <- fmt.Sprintf(`{"id":"private-id","created":1234,"type":"form.created","location":{"directory":"/remote"},"data":{"form":{"sessionID":"global","id":"frm_private","metadata":{"kind":"mcp-elicitation","server":%q,"message":"private"}}}}`, name)
		}
		p.frames <- fmt.Sprintf(`{"id":"after","type":"session.execution.started","data":{"sessionID":%q}}`, id)
		p.frames <- fmt.Sprintf(`{"id":"ready","type":"session.execution.started","data":{"sessionID":%q}}`, barrier.ID())
		if _, err := ready.Next(ctx); err != nil {
			t.Errorf("waiting for SSE barrier: %v", err)
		}
	}
	p.mu.Unlock()
	s, err := core.Open(ctx, options("A"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close(ctx) })
	reader, err := s.Events()
	require.NoError(t, err)
	for _, kind := range []agent.EventType{agent.EventSessionNativeEvent, agent.EventAgentMessageChunk, agent.EventSessionError, agent.EventSessionStateUpdate} {
		event, err := reader.Next(ctx)
		require.NoError(t, err)
		require.Equal(t, kind, event.Type())
		if kind == agent.EventSessionError {
			require.Equal(t, "mcp_elicitation_unattributed", event.Payload.(agent.SessionErrorPayload).Reason)
			require.EqualValues(t, 1234, event.Time.UnixMilli())
			require.Nil(t, event.Native)
			require.Empty(t, event.Meta)
			raw, err := json.Marshal(event)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "private")
		}
	}
}
