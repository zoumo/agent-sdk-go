package agentopencode_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zoumo/agent-sdk-go/agent"
)

func TestChildRouting(t *testing.T) {
	ctx, p, core := start(t)
	opts := agent.OpenOptions{Cwd: "/remote", DisableNativeEvents: true}
	open := func() (agent.Session, func() agent.Event) {
		t.Helper()
		s, err := core.Open(ctx, opts)
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close(ctx) })
		stream, err := s.Events()
		require.NoError(t, err)
		return s, func() agent.Event {
			t.Helper()
			e, err := stream.Next(ctx)
			require.NoError(t, err)
			require.Equal(t, s.ID(), e.SessionID)
			return e
		}
	}
	a, nextA := open()
	b, nextB := open()
	create := func(id, parent string) {
		p.frames <- fmt.Sprintf(`{"id":"create_%s","type":"session.created","durable":{"aggregateID":%q},"data":{"sessionID":%q,"parentID":%q,"location":{"directory":"/remote"}}}`, id, id, id, parent)
	}
	text := func(id string) {
		p.frames <- fmt.Sprintf(`{"id":"text_%s","type":"session.text.ended","created":1700000000123,"data":{"sessionID":%q,"assistantMessageID":"same","ordinal":1,"text":%q}}`, id, id, id)
	}
	p.frames <- fmt.Sprintf(`{"id":"fork","type":"session.forked","data":{"sessionID":"fork","parentID":%q}}`, a.ID())
	text("fork")
	p.frames <- fmt.Sprintf(`{"id":"wrong","type":"session.created","data":{"sessionID":"wrong","parentID":%q,"location":{"directory":"/other"}}}`, a.ID())
	text("wrong")
	create("foreign", "unknown")
	text("foreign")
	create("one", a.ID())
	create("two", b.ID())
	create("nested", "one")
	create("one", b.ID())
	p.frames <- fmt.Sprintf(`{"id":"start","type":"session.execution.started","data":{"sessionID":%q}}`, a.ID())
	require.Equal(t, agent.StateRunning, nextA().Payload.(agent.StateUpdatePayload).State)
	p.frames <- `{"id":"child","type":"session.execution.started","data":{"sessionID":"one"}}`
	p.frames <- `{"id":"end","type":"session.execution.failed","data":{"sessionID":"one"}}`
	text("two")
	text("nested")
	text("one")
	text(a.ID())
	check := func(e agent.Event, id, parent string) {
		t.Helper()
		require.Equal(t, id, e.Payload.(agent.AgentMessage).Content[0].Text.Text)
		require.Equal(t, time.UnixMilli(1700000000123).UTC(), e.Time)
		require.Equal(t, map[string]any{"opencode": map[string]any{"sessionID": id, "parentID": parent}}, e.Meta)
	}
	check(nextB(), "two", b.ID())
	check(nextA(), "nested", "one")
	child := nextA()
	check(child, "one", a.ID())
	root := nextA()
	require.Nil(t, root.Meta)
	require.NotEqual(t, root.ItemID, child.ItemID)
	require.Equal(t, agent.StateRunning, a.Status().State)
	require.Equal(t, agent.StateIdle, b.Status().State)

	const permission = `{"sessionID":"one","id":"shared","action":"probe","resources":["demo"]}`
	p.frames <- `{"id":"ask","type":"permission.asked","data":` + permission + `}`
	request := nextA().Payload.(agent.InteractionRequestedPayload)
	require.Equal(t, agent.StateRunning, a.Status().State)
	p.frames <- fmt.Sprintf(`{"id":"askroot","type":"permission.asked","data":{"sessionID":%q,"id":"shared","action":"probe","resources":["demo"]}}`, a.ID())
	rootRequest := nextA().Payload.(agent.InteractionRequestedPayload)
	require.NotEqual(t, request.Interaction, rootRequest.Interaction)
	p.frames <- fmt.Sprintf(`{"id":"done","type":"session.execution.succeeded","data":{"sessionID":%q}}`, a.ID())
	require.Equal(t, rootRequest.Interaction, nextA().Payload.(agent.InteractionClosedPayload).Interaction)
	require.Equal(t, agent.StateIdle, nextA().Payload.(agent.StateUpdatePayload).State)
	answer := agent.PermissionAnswer{Outcome: agent.PermissionSelected, OptionID: "once"}
	_, err := b.Answer(ctx, request.Interaction, answer)
	require.Error(t, err)
	p.serveControl(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			assert.Equal(t, "/api/session/one/permission", r.URL.Path)
			fmt.Fprint(w, `{"data":[`+permission+`]}`)
			return
		}
		assert.Equal(t, "/api/session/one/permission/shared/reply", r.URL.Path)
		p.frames <- `{"id":"answered","type":"permission.replied","data":{"sessionID":"one","requestID":"shared"}}`
		w.WriteHeader(http.StatusNoContent)
	})
	_, err = a.Answer(ctx, request.Interaction, answer)
	require.NoError(t, err)
	require.Equal(t, request.Interaction, nextA().Payload.(agent.InteractionClosedPayload).Interaction)
}
